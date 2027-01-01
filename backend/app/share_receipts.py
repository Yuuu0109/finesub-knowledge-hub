"""Persist official assignments and the private FineSub corpus with the Hub release."""
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile

from sqlalchemy import JSON, ForeignKey, Integer, LargeBinary, String, select
from sqlalchemy.orm import Mapped, mapped_column, undefer

from . import compat, native
from .db import Audit, Base, Release
from .services import admins


class ShareCorpus(Base):
    """One private ShareService store per team, never part of the downloadable ZIP."""
    __tablename__ = 'share_corpora'
    team_id: Mapped[str] = mapped_column(ForeignKey('teams.id'), primary_key=True)
    corpus_id: Mapped[str] = mapped_column(String(32), unique=True)
    server_rev: Mapped[int] = mapped_column(Integer)
    chain_hash: Mapped[str] = mapped_column(String(64))
    state_digest: Mapped[str] = mapped_column(String(64))
    store: Mapped[bytes] = mapped_column(LargeBinary, deferred=True)
    anchors: Mapped[dict] = mapped_column(JSON)


def _state_digest(state):
    return compat.digest(json.dumps([state.team_id, state.corpus_id, state.server_rev, state.chain_hash,
                                     state.anchors, compat.digest(state.store)], sort_keys=True))


def _override(notes):
    reasons = [line.strip().removeprefix('共享例外：').strip() for line in notes.splitlines()
               if line.strip().startswith('共享例外：')]
    if not reasons:
        return ''
    if len(reasons) != 1 or not 1 <= len(reasons[0]) <= 200 or reasons[0] == '具体理由':
        raise ValueError('请在发布说明中单独填写一行共享例外理由，最长 200 字')
    return reasons[0]


def _process_stage(stage, indexes, native_report, paths, *, state=None, entries=(), override='', target=None):
    from .push_native import engine_source

    payload = {'entries': entries, 'override': override, 'anchors': state.anchors if state else {},
               'paths': sorted(paths), 'target': None,
               'indexes': indexes, 'subjects': native_report['subjects'], 'rev': native_report['native_rev'],
               'prior': [state.corpus_id, state.server_rev, state.chain_hash] if state else None}
    with tempfile.TemporaryDirectory(prefix='hub-share-') as directory:
        folder = Path(directory)
        private = folder / 'share-server.sqlite'
        if target:
            metadata = target.report.get('native') or {}
            payload['target'] = {'digests': metadata.get('extra_digests', {}), 'rev': None}
            if target.nonoka_bundle is not None or any(k.startswith('nonoka_') for k in target.report):
                data = native._published_store(target, target.profile, target.team_id, target.id)
                (folder / 'target.sqlite').write_bytes(data)
                payload['target']['rev'] = metadata['native_rev']
        if state:
            if _state_digest(state) != state.state_digest:
                raise ValueError('团队共享库校验不一致，无法签发回执')
            private.write_bytes(state.store)
        env = {k: v for k, v in os.environ.items() if k.upper() in ('PATH', 'SYSTEMROOT', 'WINDIR', 'LANG')}
        env.update({k: directory for k in ('HOME', 'USERPROFILE', 'APPDATA', 'LOCALAPPDATA', 'TMP', 'TEMP')})
        try:
            proc = subprocess.run(
                [sys.executable, '-B', '-I', '-X', 'utf8', '-X', f'pycache_prefix={folder / "cache"}',
                 str(Path(__file__).with_name('share_receipt_probe.py')),
                 str(engine_source()), str(stage.resolve())], cwd=folder, env=env, capture_output=True, timeout=120,
                input=json.dumps(payload, ensure_ascii=False).encode(),
                creationflags=getattr(subprocess, 'CREATE_NO_WINDOW', 0))
        except subprocess.TimeoutExpired as exc:
            raise ValueError('FineSub 共享回执处理超时，未发布') from exc
        if proc.returncode:
            raise ValueError('FineSub 共享库处理失败，未发布')
        result = json.loads(proc.stdout)
        if result.get('error'):
            raise ValueError(result['error'])
        native_report.update(native_rev=result['rev'], structured_changes=result['changes'])
        if result['extra_digests']:
            native_report['extra_digests'] = result['extra_digests']
        if not entries:
            return
        if not private.is_file() or not private.stat().st_size:
            raise ValueError('缺少正式共享库，未发布')
        return result, private.read_bytes()


def record_published_pushes(db, release, revisions, indexes, stage, native_report):
    """Called under the same team lock and transaction as release activation."""
    from .structured_push import FORMAT, StructuredPush

    changes = set(release.changes)
    selected = {r.id: r for r in revisions if r.id in changes and r.origin.get('format') == FORMAT
                and not r.origin.get('edited_from') and not release.rollback_of}
    team_id = release.team_id
    paths = set()
    if release.parent_id:
        parent = db.get(Release, release.parent_id)
        paths.update((parent.report.get('native') or {}).get('extra_digests', {}))
    target = None
    if release.rollback_of:
        target = db.get(Release, release.rollback_of)
        if not target or target.team_id != team_id or target.status != 'ready' or target.profile != release.profile:
            raise ValueError('无法核验回退目标团队及原生版本')
        paths.update((target.report.get('native') or {}).get('extra_digests', {}))
    if not selected:
        if paths:
            _process_stage(stage, indexes, native_report, paths, target=target)
        return
    if release.author_id not in admins(db, team_id):
        raise ValueError('当前发布人没有本团队的共享审批权限')
    pushes = db.scalars(select(StructuredPush).options(undefer(StructuredPush.bundle)).where(
        StructuredPush.team_id == team_id, StructuredPush.revision_id.in_(list(selected))
    ).order_by(StructuredPush.path)).all()
    if len(pushes) != len(selected):
        raise ValueError('找不到对应的原始结构化投稿')

    from .push_native import project_bundles
    # Scope the key before batch validation as well. Two members may have
    # independently chosen the same key for different entries.
    scoped = [dict(p.bundle, idempotency_key=compat.digest(json.dumps([team_id, p.author_id, p.idempotency_key])))
              for p in pushes]
    projections = project_bundles(scoped)
    entries = []
    for push in pushes:
        rev = selected[push.revision_id]
        projected = projections.get(push.path)
        if (rev.origin.get('push_id') != push.id or rev.author_id != push.author_id or rev.team_id != team_id
                or rev.status != 'approved' or release.snapshot.get(rev.entry_id) != rev.id
                or push.release_id or push.receipt or rev.path != push.path or release.profile != push.profile
                or not projected or projected['digest'] != push.digest
                or push.bundle['idempotency_key'] != push.idempotency_key
                or projected['content'] != rev.content or projected['kind'] != rev.kind):
            raise ValueError('已审批的词条与原始结构化投稿不一致，无法签发回执')
        # Hub keys are scoped to an author in a team. FineSub keys are global
        # within a corpus, so namespace them before using the relay interface.
        contributor = compat.digest(json.dumps([team_id, push.author_id]))
        entries.append({'id': push.id, 'path': push.path, 'author': contributor, 'bundle': projected['bundle']})

    state = db.get(ShareCorpus, team_id)
    if not state and db.scalar(select(StructuredPush.id).where(
            StructuredPush.team_id == team_id, StructuredPush.release_id.is_not(None)).limit(1)):
        raise ValueError('团队已有共享回执但缺少原共享库，请先恢复')
    paths.update(push.path for push in pushes)
    override = _override(release.notes)
    result, store = _process_stage(stage, indexes, native_report, paths, state=state, entries=entries,
                                   override=override)
    if not state:
        state = ShareCorpus(team_id=team_id)
        db.add(state)
    state.corpus_id, state.server_rev, state.chain_hash = result['head']
    state.anchors, state.store = result['anchors'], store
    state.state_digest = _state_digest(state)
    for push in pushes:
        receipt = result['receipts'][push.id]
        push.release_id = release.id
        push.receipt = {**receipt, 'corpus_id': state.corpus_id, 'team_id': team_id, 'status': 'published',
                        'release_id': release.id, 'revision_id': push.revision_id, 'digest': push.digest,
                        'idempotency_key': push.idempotency_key, 'base_rev': push.bundle['base_rev']}
        db.add(Audit(team_id=team_id, actor_id=release.author_id, action='share.approve', target_id=push.id,
                     detail={'release_id': release.id, 'revision_id': push.revision_id, 'override': override,
                             'queue_id': receipt['queue_id'], 'server_rev': receipt['server_rev']}))
