"""Durable jobs. Processing and result writes are one database transaction."""
import json
import logging
import time
from datetime import datetime, timedelta, timezone
from functools import partial

from sqlalchemy import delete, select, update

from . import compat, delta, native, node_markdown
from .db import (Asset, Audit, Batch, DEFAULT_TEAM_ID, Decision, Entry, ImportItem, Job, QuickVote, Release,
                 Review, Revision, Session, init_db, now)
from .services import (admins, compensate, current_revisions, export_baseline, get_team, has_native_history, notify,
                       published_revision_ids, sync_default_workspace, workspace_lock)
from .share_receipts import record_published_pushes

log = logging.getLogger('finesub-review.worker')


def import_batch(db, batch):
    team_id = batch.team_id or DEFAULT_TEAM_ID
    db.execute(delete(ImportItem).where(ImportItem.batch_id == batch.id))
    existing = {r.path: r for r in current_revisions(db, team_id)}
    documents = {p: r.content for p, r in existing.items() if r.operation != 'delete'}
    warnings, candidates, seen = [], [], set()
    assets = db.scalars(select(Asset).where(Asset.batch_id == batch.id)).all()
    unpacked = [file for asset in assets for file in compat.unpack(asset.filename, asset.data)]
    if sum(len(data) for _, data in unpacked if data is not None) > compat.MAX_TOTAL:
        raise ValueError('批次解压后总量超过 30 MB')
    profile = get_team(db, team_id).profile
    compat.check_profile(unpacked, profile)
    source_files, notices = compat.select_sources(unpacked)
    warnings.extend(notices)
    total = 0
    for filename, data in source_files:
        if data is None:
            warnings.append(f'未识别文件，原件已保留：{filename}')
            continue
        total += len(data)
        if total > compat.MAX_TOTAL:
            raise ValueError('批次解压后总量超过 30 MB')
        try:
            text = compat.text_decode(data)
            if filename.lower().endswith('.jsonl'):
                candidates.extend(compat.proposals(text, documents, reserved_paths=existing, profile=profile))
            else:
                path = compat.knowledge_path(filename)
                parts, notices = compat.split_markdown(path, text)
                warnings.extend(f'{filename}：{note}' for note in notices)
                candidates.extend({'path': p, 'content': c, 'operation': 'upsert'} for p, c in parts)
        except ValueError as exc:
            candidates.append({'path': filename, 'content': '', 'operation': 'upsert', 'error': str(exc), 'grouped': filename.lower().endswith('.jsonl')})
    if len(candidates) > compat.MAX_FILES:
        raise ValueError('解析后超过 2000 个审核项')
    projections = native.project(profile, (
        (item['path'].split('/')[0], text) for item in candidates if not item.get('error')
        for text in (item['content'], documents.get(item['path']))))
    for item in candidates:
        path, content = item['path'], item['content']
        origin = item.get('origin_path', path)
        base = existing.get(origin)
        errors = [item['error']] if item.get('error') else []
        item_warnings = []
        if path.casefold() in seen:
            errors.append('同一批次出现重复目标路径，请拆分批次或合并内容')
        seen.add(path.casefold())
        if not errors and item['operation'] != 'delete':
            item_warnings, errors = compat.validate(path, content, profile,
                                                   baseline=base.content if base and base.path == path and base.operation != 'delete' else None)
        category = path.split('/')[0]
        projected = projections.get((category, content), {})
        if not errors and projected.get('error'):
            errors.append(projected['error'])
        duplicate = (not errors and base and base.operation == item['operation'] and origin == path and (
            base.digest == compat.digest(content) or
            (projected and not delta.changes(base.content, content, category, projections))))
        classification = 'invalid' if errors else 'new' if not base else 'duplicate' if duplicate else 'changed'
        if not errors and origin != path:
            classification = 'renamed'
        if not errors and item['operation'] == 'delete':
            classification = 'deleted'
        if base and base.status == 'pending' and classification not in ('duplicate', 'invalid'):
            item_warnings.append('将生成新的待审版本，旧审核记录仍然保留')
        db.add(ImportItem(batch_id=batch.id, path=path, origin_path=origin, content=content,
                          base_revision=base.id if base else None, operation=item['operation'],
                          grouped=item.get('grouped', False), classification=classification,
                          warnings=item_warnings, error='；'.join(errors)))
    batch.status, batch.warnings = 'preview', warnings
    notify(db, [batch.author_id], f'「{batch.name}」预检完成，共 {len(candidates)} 个审核项', team_id=team_id)


def _snapshot_revisions(db, snapshot, team_id):
    rows = db.scalars(select(Revision).where(Revision.team_id == team_id,
                                             Revision.id.in_(snapshot.values()))).all()
    if (len(rows) != len(snapshot)
            or len({r.path.casefold() for r in rows}) != len(rows)
            or any(snapshot.get(r.entry_id) != r.id or r.operation != 'upsert'
                   or r.digest != compat.digest(r.content) for r in rows)):
        raise ValueError('发布快照中存在无效版本')
    return rows


def _documents(revisions):
    return {r.path: {'content': r.content, 'kind': r.kind} for r in revisions}


def publish(db, release):
    team_id = release.team_id or DEFAULT_TEAM_ID
    ws = workspace_lock(db, team_id)
    if not ws.active or release.author_id not in admins(db, team_id):
        raise ValueError('团队已停用或发起人已没有该团队的发布权限')
    if ws.profile != release.profile:
        raise ValueError('校验规则在排队期间发生变化，请重新创建发布')
    if ws.latest_release != release.parent_id:
        raise ValueError('发布基线已经变化，请重新创建发布')
    parent_release = db.get(Release, release.parent_id) if release.parent_id else None
    if release.parent_id and (not parent_release or parent_release.status != 'ready'
                              or parent_release.team_id != team_id):
        raise ValueError('未找到本团队已发布的上一版知识库')
    before = parent_release.snapshot if parent_release else {}
    if release.rollback_of and release.profile in node_markdown.MODERN:
        compensate(db, ws, release)
    if not release.rollback_of:
        satisfied = set(release.changes) | published_revision_ids(db, team_id)
        expected = dict(before)
        for rid in release.changes:
            rev = db.get(Revision, rid)
            if not rev or rev.team_id != team_id or rev.status != 'approved' or db.get(Entry, rev.entry_id).current_revision != rid:
                raise ValueError('选中的内容已修订或裁决已变化，请重新创建发布任务')
            if rev.base_published != before.get(rev.entry_id):
                raise ValueError('选中的内容与当前发布基线不符，请重新修订和审核')
            if rev.operation == 'delete':
                expected.pop(rev.entry_id, None)
            else:
                expected[rev.entry_id] = rev.id
            if rev.group_id:
                related = db.scalars(select(Revision.id).join(Entry, Entry.current_revision == Revision.id).where(
                    Entry.team_id == team_id, Revision.group_id == rev.group_id)).all()
                if not set(related).issubset(satisfied):
                    raise ValueError('关联变更组在排队期间已变化，请重新审核并创建发布任务')
        if release.snapshot != expected:
            raise ValueError('发布快照与已选修订不一致')
    revisions = _snapshot_revisions(db, release.snapshot, team_id)
    baselines = {r.path: export_baseline(db, r, parent_release) for r in revisions}
    files, report = compat.build_files({r.path: r.content for r in revisions}, release.profile,
                                       kind_hints={r.path: r.kind for r in revisions}, baselines=baselines)
    release.report = report
    if report['errors']:
        raise ValueError('；'.join(report['errors'][:20]))
    if release.profile in node_markdown.MODERN:
        history = {}
        if parent_release:
            prior_rows = _snapshot_revisions(db, before, team_id)
            # Releases predating Nonoka bundles have no SQLite history to inherit.
            if not has_native_history(parent_release.nonoka_bundle is not None, parent_release.report):
                # The earliest reports only had per-revision digests. Never
                # import an old ZIP as a replacement for the server snapshot.
                if 'sha256' in parent_release.report and (
                        not parent_release.artifact
                        or compat.digest(parent_release.artifact) != parent_release.report['sha256']):
                    raise ValueError('上一版 Markdown 发布包缺失或校验失败，请先恢复原包')
                report['warnings'].append('上一版只有 Markdown 发布包，本次开始记录原生修订历史')
            else:
                history = {'parent': parent_release, 'previous': _documents(prior_rows)}
        indexes = {cat: files[f'{cat}/index.md'] for cat in ('common', 'streamer')}
        nonoka_zip, native_report = native.build_nonoka_bundle(
            release.profile,
            _documents(revisions),
            package_indexes=indexes,
            before_pack=partial(record_published_pushes, db, release, revisions, indexes),
            team_meta={'id': ws.id, 'slug': ws.slug, 'name': ws.name},
            release_meta={'id': release.id, 'name': release.name, 'parent_id': release.parent_id},
            **history,
        )
        release.nonoka_bundle = nonoka_zip
        report['native'] = native_report
        report['verification'] = native_report['verification']
        report['nonoka_ready'] = True
        report['nonoka_bundle_sha256'] = compat.digest(nonoka_zip)
        report['nonoka_bundle_size'] = len(nonoka_zip)
    differences = []
    removed = dict(db.execute(select(Revision.entry_id, Revision.id).where(
        Revision.id.in_(release.changes), Revision.operation == 'delete')).all())
    for entry_id in sorted(before.keys() | release.snapshot.keys()):
        old, new = before.get(entry_id), release.snapshot.get(entry_id)
        if old != new:
            revision = db.get(Revision, new or old)
            differences.append({'path': revision.path, 'operation': 'deleted' if not new else 'changed' if old else 'new',
                                'revision_id': new or removed.get(entry_id, old)})
    release.artifact = compat.make_zip(files)
    if report.get('native'):
        compat.package_records(release.artifact, release.profile)
    report = {**report, 'sha256': compat.digest(release.artifact), 'delta': differences,
              'distribution': 'independent-package' if report.get('native') else 'admin-export'}
    release.report = report
    manifest = {'id': release.id, 'name': release.name, 'parent_id': release.parent_id,
                'rollback_of': release.rollback_of, 'profile': release.profile,
                'created_at': release.created_at, 'notes': release.notes,
                'files': {p: compat.digest(c) for p, c in files.items()}, 'snapshot': release.snapshot, 'changes': release.changes, 'validation': report}
    revision_ids = list(set(release.snapshot.values()) | set(release.changes))
    records = db.scalars(select(Review).where(Review.revision_id.in_(revision_ids))).all() if revision_ids else []
    decisions = db.scalars(select(Decision).where(Decision.revision_id.in_(revision_ids))).all() if revision_ids else []
    record_data = [{k: getattr(r, k) for k in ('id', 'revision_id', 'author_id', 'verdict', 'body', 'quote', 'suggestion', 'evidence', 'resolution', 'resolution_note', 'created_at')} for r in records]
    decision_data = [{k: getattr(d, k) for k in ('revision_id', 'author_id', 'status', 'reason', 'created_at')} for d in decisions]
    votes = db.scalars(select(QuickVote).where(QuickVote.revision_id.in_(revision_ids))).all()
    vote_data = [{k: getattr(v, k) for k in ('revision_id', 'part', 'author_id', 'choice', 'reason', 'created_at')}
                 for v in votes]
    release.archive = compat.make_zip({**{f'knowledge/{p}': c for p, c in files.items()},
                                      'manifest.json': json.dumps(manifest, ensure_ascii=False, indent=2),
                                      'sources.json': json.dumps({r.id: {'source': r.source, 'origin': r.origin}
                                                for r in db.scalars(select(Revision).where(Revision.id.in_(revision_ids)))},
                                                ensure_ascii=False, indent=2),
                                      'quick_votes.json': json.dumps(vote_data, ensure_ascii=False, indent=2),
                                      'reviews.json': json.dumps(record_data, ensure_ascii=False, indent=2),
                                      'decisions.json': json.dumps(decision_data, ensure_ascii=False, indent=2)})
    release.status = 'ready'
    ws.latest_release = release.id
    sync_default_workspace(db, ws)
    for entry in db.scalars(select(Entry).where(Entry.team_id == team_id)).all():
        if entry.id in release.snapshot or (release.rollback_of and release.profile not in node_markdown.MODERN):
            entry.published_revision = release.snapshot.get(entry.id)
    for rid in release.changes:
        revision = db.get(Revision, rid)
        db.get(Entry, revision.entry_id).published_revision = rid
    db.add(Audit(team_id=team_id, actor_id=release.author_id, action='release.complete', target_id=release.id,
                 detail={'files': len(files), 'sha256': compat.digest(release.artifact)}))
    notify(db, admins(db, team_id), f'「{release.name}」已发布，可下载知识库包', team_id=team_id)


def run_once(job_id=None):
    cutoff = (datetime.now(timezone.utc) - timedelta(minutes=10)).isoformat()
    with Session.begin() as db:
        db.execute(update(Job).where(Job.status == 'processing', Job.touched_at < cutoff).values(status='queued'))
        if job_id:
            job_id = db.scalar(select(Job.id).where(Job.id == job_id, Job.status == 'queued'))
        else:
            job_id = db.scalar(select(Job.id).where(Job.status == 'queued').order_by(Job.created_at).limit(1))
        if not job_id:
            return False
        claimed = db.execute(update(Job).where(Job.id == job_id, Job.status == 'queued').values(status='processing', touched_at=now(), attempts=Job.attempts + 1)).rowcount
        if not claimed:
            # Another worker won the claim; this call did no work. Callers that
            # name a job must poll its status instead of assuming it ran.
            return False
        claimed_job = db.get(Job, job_id)
        target = db.get(Batch if claimed_job.kind == 'import' else Release, claimed_job.target_id)
        if target:
            target.status = 'processing'
    try:
        with Session.begin() as db:
            job = db.get(Job, job_id)
            # Hold a row write lock so another worker cannot reclaim active work.
            db.execute(update(Job).where(Job.id == job.id).values(touched_at=now()))
            if job.kind == 'import':
                import_batch(db, db.get(Batch, job.target_id))
            elif job.kind == 'release':
                publish(db, db.get(Release, job.target_id))
            else:
                raise ValueError('未知后台任务')
            job.status, job.error, job.touched_at = 'done', '', now()
    except Exception as exc:
        log.exception('Job %s failed', job_id)
        with Session.begin() as db:
            job = db.get(Job, job_id)
            job.status, job.error, job.touched_at = 'failed', str(exc)[:5000], now()
            model = Batch if job.kind == 'import' else Release
            target = db.get(model, job.target_id)
            if target:
                target.status = 'failed'
                if isinstance(target, Release):
                    target.report = {'errors': [str(exc)], 'warnings': []}
                notify(db, [target.author_id], f'后台任务失败：{str(exc)[:250]}', team_id=target.team_id or DEFAULT_TEAM_ID)
    return True


if __name__ == '__main__':
    logging.basicConfig(level=logging.INFO)
    init_db()
    while True:
        if not run_once():
            time.sleep(2)
