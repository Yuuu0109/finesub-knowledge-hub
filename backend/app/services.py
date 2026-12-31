import json
import re
from collections import Counter

from fastapi import HTTPException
from sqlalchemy import select, update

from . import compat, native, node_markdown
from .db import (Asset, Audit, Batch, DEFAULT_TEAM_ID, Decision, Entry, ImportItem, Job, Notice, Release,
                 Review, Revision, Team, TeamAdmin, User, Workspace)


def require(db, model, key):
    obj = db.get(model, key)
    if not obj:
        raise HTTPException(404, '记录不存在')
    return obj


def require_in_team(db, model, key, team_id=DEFAULT_TEAM_ID):
    obj = require(db, model, key)
    if getattr(obj, 'team_id', DEFAULT_TEAM_ID) != team_id:
        raise HTTPException(404, '记录不存在')
    return obj


def get_team(db, team_id=DEFAULT_TEAM_ID):
    team = db.get(Team, team_id)
    if not team:
        if team_id == DEFAULT_TEAM_ID:
            ws = db.get(Workspace, 1)
            team = Team(id=DEFAULT_TEAM_ID, slug=DEFAULT_TEAM_ID,
                        name=ws.name if ws else 'FineSub 知识库',
                        serial=ws.serial if ws else 0,
                        profile=ws.profile if ws else 'legacy-preserve',
                        latest_release=ws.latest_release if ws else None)
            db.add(team)
            db.flush()
        else:
            raise HTTPException(404, '团队不存在')
    if team.id == DEFAULT_TEAM_ID:
        ws = db.get(Workspace, 1)
        if ws and (ws.profile != team.profile or ws.name != team.name or ws.latest_release != team.latest_release):
            # Sync if a legacy test or script updated Workspace(1) directly.
            team.name, team.profile, team.latest_release = ws.name, ws.profile, ws.latest_release
    return team


def sync_default_workspace(db, team: Team):
    if team.id != DEFAULT_TEAM_ID:
        return
    ws = db.get(Workspace, 1)
    if not ws:
        ws = Workspace(id=1)
        db.add(ws)
    ws.name = team.name
    ws.profile = team.profile
    ws.latest_release = team.latest_release
    ws.serial = team.serial


def workspace_lock(db, team_id=DEFAULT_TEAM_ID):
    # A database write lock serializes content changes per team on both supported engines.
    get_team(db, team_id)
    db.execute(update(Team).where(Team.id == team_id).values(serial=Team.serial + 1))
    if team_id == DEFAULT_TEAM_ID:
        db.execute(update(Workspace).where(Workspace.id == 1).values(serial=Workspace.serial + 1))
    db.flush()
    team = db.get(Team, team_id)
    db.refresh(team)
    return team


def has_native_history(has_bundle, report):
    # A missing but declared bundle must never be mistaken for a Markdown-only release.
    return has_bundle or any(key.startswith('nonoka_') for key in report)


def check_profile_change(db, team, profile):
    if profile == team.profile or profile not in node_markdown.MODERN or not team.latest_release:
        return
    # Check the actual parent under the team lock, without fetching its ZIP.
    parent = db.execute(select(
        Release.profile, Release.report, Release.nonoka_bundle.is_not(None).label('has_bundle')
    ).where(Release.team_id == team.id, Release.id == team.latest_release)).one_or_none()
    if parent and parent.profile != profile and has_native_history(parent.has_bundle, parent.report):
        raise HTTPException(409, f'切换导出规则后无法继承当前发布包的原生历史，请保留 {parent.profile}')


def audit(db, user, action, target='', team_id=DEFAULT_TEAM_ID, **detail):
    db.add(Audit(team_id=team_id, actor_id=user.id if user else None, action=action, target_id=target, detail=detail))


def notify(db, recipients, text, entry_id=None, exclude=None, team_id=DEFAULT_TEAM_ID):
    for user_id in set(recipients) - {exclude, None}:
        db.add(Notice(team_id=team_id, user_id=user_id, text=text, entry_id=entry_id))


def admins(db, team_id=DEFAULT_TEAM_ID):
    super_ids = set(db.scalars(select(User.id).where(User.active.is_(True), User.role == 'admin', User.is_super_admin.is_(True))).all())
    explicit = set(db.scalars(select(TeamAdmin.user_id).join(User, User.id == TeamAdmin.user_id).where(
        TeamAdmin.team_id == team_id, User.active.is_(True), User.role == 'admin')).all())
    return list(super_ids | explicit)


def snapshot(db, team_id=DEFAULT_TEAM_ID):
    ws = get_team(db, team_id)
    released = db.get(Release, ws.latest_release) if ws.latest_release else None
    return dict(released.snapshot) if released else {}


def current_revisions(db, team_id=DEFAULT_TEAM_ID):
    return db.scalars(select(Revision).join(Entry, Entry.current_revision == Revision.id).where(Entry.team_id == team_id)).all()


def published_revision_ids(db, team_id=DEFAULT_TEAM_ID):
    # Published deletions are absent from snapshots but still satisfy their group.
    return set(db.scalars(select(Entry.published_revision).where(
        Entry.team_id == team_id, Entry.published_revision.is_not(None))).all())


def revision_view(revision):
    return {key: getattr(revision, key) for key in ('id', 'entry_id', 'parent_id', 'base_published', 'batch_id', 'number', 'path', 'group_id', 'title', 'category', 'kind', 'aliases', 'summary', 'source', 'operation', 'status', 'author_id', 'created_at', 'digest')}


def compatibility_baseline(db, revision):
    """An already stored revision is the trust boundary, never upload metadata."""
    if revision is None or revision.operation == 'delete':
        return None
    previous = db.get(Revision, revision.parent_id) if revision.parent_id else revision
    return previous.content if previous and previous.path == revision.path and previous.operation != 'delete' else None


def export_baseline(db, revision, parent_release):
    """Native delta is based on the prior release, or the initial stored source."""
    if parent_release and revision.entry_id in parent_release.snapshot:
        base = db.get(Revision, parent_release.snapshot[revision.entry_id])
    else:
        base = db.scalar(select(Revision).where(Revision.entry_id == revision.entry_id).order_by(Revision.number).limit(1))
    return base.content if base and base.path == revision.path and base.operation != 'delete' else None


def new_revision(db, entry, content, author, source='', batch_id=None, operation='upsert', path=None, group_id=None, kind_hint=''):
    team_id = entry.team_id or DEFAULT_TEAM_ID
    previous = db.get(Revision, entry.current_revision) if entry.current_revision else None
    path = path or entry.path
    meta = compat.metadata(path, content)
    if not meta['kind']:
        meta['kind'] = kind_hint or (previous.kind if previous and compat.is_node_markdown(content) else '')
    revision = Revision(team_id=team_id, entry_id=entry.id, parent_id=previous.id if previous else None,
                        base_published=snapshot(db, team_id).get(entry.id), number=previous.number + 1 if previous else 1,
                        content=content, digest=compat.digest(content), author_id=author.id, source=source,
                        path=path, batch_id=batch_id, operation=operation, group_id=group_id,
                        **meta)
    db.add(revision)
    db.flush()
    entry.current_revision, entry.path = revision.id, path
    reviewers = db.scalars(select(Review.author_id).join(Revision, Revision.id == Review.revision_id).where(Revision.entry_id == entry.id)).all()
    notify(db, [*reviewers, entry.assignee_id], f'「{revision.title}」已更新至 v{revision.number}，可提交新的审核记录', entry.id, author.id, team_id=team_id)
    return revision


def confirm_batch(db, batch_id, item_ids, user, team_id=None, auto_approve=False):
    batch = require(db, Batch, batch_id)
    target_team = team_id or batch.team_id or DEFAULT_TEAM_ID
    if batch.team_id != target_team:
        raise HTTPException(404, '记录不存在')
    ws = workspace_lock(db, target_team)
    if batch.status == 'confirmed':
        return {'status': 'confirmed', 'created': 0, 'approved': 0}
    if batch.status != 'preview':
        raise HTTPException(409, '导入预检尚未完成')
    items = db.scalars(select(ImportItem).where(ImportItem.batch_id == batch.id)).all()
    chosen = [item for item in items if item.id in set(item_ids)]
    if not chosen or len(chosen) != len(set(item_ids)):
        raise HTTPException(422, '请选择有效的导入项')
    grouped = {item.id for item in items if item.grouped and not item.error and item.classification != 'duplicate'}
    if any(item.grouped for item in chosen) and not grouped.issubset(set(item_ids)):
        raise HTTPException(409, 'JSONL 关联变更必须一起导入')
    if any(item.grouped and item.error for item in items) and any(item.grouped for item in chosen):
        raise HTTPException(409, 'JSONL 变更组存在错误，请修正后重新上传')
    assets = db.scalars(select(Asset).where(Asset.batch_id == batch.id)).all()
    raw = [file for asset in assets for file in compat.unpack(asset.filename, asset.data)]
    try:
        compat.check_profile(raw, ws.profile)
    except ValueError as exc:
        raise HTTPException(422, str(exc)) from exc
    files, _ = compat.select_sources(raw)
    kind_hints = compat.index_types(files)
    count = 0
    approvals = []
    for item in chosen:
        if item.error or item.classification in ('invalid', 'duplicate'):
            raise HTTPException(422, '不能导入错误或重复项')
        if item.operation != 'delete':
            base = db.get(Revision, item.base_revision) if item.base_revision else None
            _, errors = compat.validate(item.path, item.content, ws.profile,
                                         baseline=base.content if base and base.path == item.path and base.operation != 'delete' else None)
            if errors:
                raise HTTPException(422, '当前兼容规则校验失败：' + '；'.join(errors))
        entry = db.scalar(select(Entry).where(Entry.team_id == target_team, Entry.path == (item.origin_path or item.path)))
        if (entry.current_revision if entry else None) != item.base_revision:
            raise HTTPException(409, f'{item.path} 在预检后发生变化，请重新上传预检')
        collision = db.scalar(select(Entry).where(Entry.team_id == target_team, Entry.path == item.path))
        if collision and (not entry or collision.id != entry.id):
            raise HTTPException(409, f'目标文件名已被占用：{item.path}')
        if not entry:
            entry = Entry(team_id=target_team, path=item.path)
            db.add(entry)
            db.flush()
        rev = new_revision(db, entry, item.content, user, batch.source, batch.id, item.operation, item.path,
                           batch.id if item.grouped else None, kind_hint=kind_hints.get(item.path, ''))
        count += 1
        if auto_approve:
            approvals.append((rev, f'管理员导入「{batch.name}」直通通过'))
    if approvals:
        approve_together(db, ws, approvals, user, require_native=ws.profile in node_markdown.MODERN)
    batch.status = 'confirmed'
    audit(db, user, 'import.confirm', batch.id, team_id=target_team, items=count, auto_approve=auto_approve)
    return {'status': batch.status, 'created': count, 'approved': len(approvals)}


def verify_target(db, ws, revisions, *, require_native=False):
    """Preflight the whole post-change library once, including grouped retirements.

    Called while holding the workspace write lock. Checking one half of an
    absorption by itself would wrongly collide with the name being retired.
    """
    if not require_native and not native.configured(ws.profile):
        return {'verification': 'compat-only', 'profile': ws.profile}
    groups = {r.group_id for r in revisions if r.group_id}
    if groups:
        db.flush()
        related = db.scalars(select(Revision).join(Entry, Entry.current_revision == Revision.id).where(
            Entry.team_id == ws.id, Revision.team_id == ws.id, Revision.group_id.in_(groups)))
        revisions = [*revisions, *related]
    target = snapshot(db, ws.id)
    for r in revisions:
        if r.team_id != ws.id:
            raise HTTPException(404, '记录不存在')
        if r.operation == 'delete':
            target.pop(r.entry_id, None)
        else:
            target[r.entry_id] = r.id
    docs = {r.path: {'content': r.content, 'kind': r.kind}
            for r in db.scalars(select(Revision).where(Revision.team_id == ws.id,
                                                       Revision.id.in_(list(target.values()))))}
    if len(docs) != len(target):
        raise HTTPException(409, '目标知识库包含重复路径或缺失的修订')
    try:
        return native.verify(ws.profile, docs)
    except ValueError as exc:
        raise HTTPException(422, str(exc)) from exc


def approve_together(db, ws, approvals, user, *, require_native=False):
    report = verify_target(db, ws, [r for r, _ in approvals], require_native=require_native)
    for revision, reason in approvals:
        decide(db, revision.entry_id, revision.id, 'approved', reason, user, team_id=ws.id, prechecked=True)
    return report


def decide(db, entry_id, revision_id, status, reason, user, team_id=None, *, prechecked=False):
    entry = require(db, Entry, entry_id)
    target_team = team_id or entry.team_id or DEFAULT_TEAM_ID
    if entry.team_id != target_team:
        raise HTTPException(404, '记录不存在')
    ws = workspace_lock(db, target_team)
    if entry.current_revision != revision_id:
        raise HTTPException(409, '内容版本已经变化，请刷新后重新裁决')
    revision = require(db, Revision, revision_id)
    if entry.published_revision == revision.id:
        raise HTTPException(409, '该版本已经发布；需要调整时请创建新修订')
    if status == 'approved' and revision.operation != 'delete':
        _, errors = compat.validate(revision.path, revision.content, ws.profile,
                                     baseline=compatibility_baseline(db, revision))
        if errors:
            raise HTTPException(422, '内容校验失败：' + '；'.join(errors))
    if status == 'approved' and not prechecked:
        verify_target(db, ws, [revision])
    labels = {'approved': '通过', 'rejected': '驳回', 'needs_changes': '退回修改', 'pending': '重新审核'}
    final_reason = (reason or '').strip() or f'管理员{labels[status]}'
    revision.status = status
    db.add(Decision(revision_id=revision.id, author_id=user.id, status=status, reason=final_reason))
    recipients = db.scalars(select(Review.author_id).where(Review.revision_id == revision.id)).all()
    notify(db, [*recipients, entry.assignee_id, revision.author_id], f'管理员将「{revision.title}」决定为：{labels[status]}', entry.id, user.id, team_id=target_team)
    audit(db, user, 'review.decide', revision.id, team_id=target_team, status=status, reason=final_reason[:500])
    return revision_view(revision)


def publication_candidates(db, team_id=DEFAULT_TEAM_ID):
    """Explain existing publication constraints before the user starts a job."""
    from .structured_push import profile_blockers, review_summaries

    revisions = current_revisions(db, team_id)
    entries = {e.id: e for e in db.scalars(select(Entry).where(Entry.team_id == team_id)).all()}
    base = snapshot(db, team_id)
    published = published_revision_ids(db, team_id)
    profile = get_team(db, team_id).profile
    candidates = [r for r in revisions if r.status == 'approved' and entries[r.entry_id].published_revision != r.id]
    # Editing a contribution copies its origin, but only the original revision
    # still corresponds to a graph the contributor submitted for publication.
    structured = review_summaries(db, team_id, [r.id for r in candidates])
    incompatible = profile_blockers(db, team_id, profile, list(structured))
    blockers = {}
    for rev in candidates:
        reasons = []
        if rev.id in incompatible:
            reasons.append(incompatible[rev.id])
        if base.get(rev.entry_id) != rev.base_published:
            reasons.append('正式版本已变化，需重新修订和审核')
        if rev.operation != 'delete':
            _, errors = compat.validate(rev.path, rev.content, profile, baseline=compatibility_baseline(db, rev))
            reasons.extend(errors)
        blockers[rev.id] = reasons
    result = []
    for rev in candidates:
        reasons = list(blockers[rev.id])
        related = [r for r in revisions if rev.group_id and r.group_id == rev.group_id and r.id not in published]
        for other in related:
            if other.status != 'approved':
                reasons.append(f'关联词条「{other.title}」尚未通过')
            elif other.id != rev.id and blockers.get(other.id):
                reasons.append(f'关联词条「{other.title}」需先解决发布问题')
        result.append({**revision_view(rev), 'blockers': reasons, 'published': False, 'structured_push': rev.id in structured,
                       **({'push_summary': structured[rev.id]} if rev.id in structured else {}),
                       'related': [revision_view(r) for r in related if r.id != rev.id]})
    return result


def rollback_plan(db, ws, old, *, show_content=False):
    """Compare immutable releases. Never replace pending work to restore a package."""
    team_id = ws.id
    if old.team_id != team_id or old.status != 'ready' or old.profile != ws.profile or old.id == ws.latest_release:
        raise HTTPException(409, '请选择同一引擎的历史成功版本')
    current = require_in_team(db, Release, ws.latest_release, team_id) if ws.latest_release else None
    base = current.snapshot if current else {}
    # A contribution can update only misheard terms or links. These live in
    # the released store, and identical re-submissions need no compensation.
    # Revision origins alone cannot tell the two cases apart.
    before_extras, after_extras = {}, {}
    if current and ws.profile in node_markdown.MODERN:
        before_extras = (current.report.get('native') or {}).get('extra_digests', {})
        after_extras = (old.report.get('native') or {}).get('extra_digests', {})
    changed_paths = {path for path in before_extras.keys() | after_extras.keys()
                     if before_extras.get(path) != after_extras.get(path)}
    changed_ids = set()
    if changed_paths:
        changed_ids = set(db.scalars(select(Revision.id).where(
            Revision.team_id == team_id, Revision.path.in_(changed_paths), Revision.id.in_(base.values()))))
    items = []
    for eid in sorted(base.keys() | old.snapshot.keys()):
        prior, desired = base.get(eid), old.snapshot.get(eid)
        if prior == desired and prior not in changed_ids:
            continue
        before = db.get(Revision, prior) if prior else None
        after = db.get(Revision, desired) if desired else None
        if (prior and not before) or (desired and not after) or any(
                rev and (rev.team_id != team_id or rev.entry_id != eid) for rev in (before, after)):
            raise HTTPException(409, '历史版本记录不全，无法安全撤销')
        extras_changed = any(r and r.path in changed_paths for r in (before, after))
        if (not extras_changed and before and after
                and (before.path, before.digest, before.kind) == (after.path, after.digest, after.kind)):
            continue
        entry = require_in_team(db, Entry, eid, team_id)
        if ws.profile in node_markdown.MODERN:
            if (entry.current_revision != entry.published_revision or
                    prior and prior != entry.published_revision or after and after.path != entry.path):
                raise HTTPException(409, f'「{entry.path}」存在未合并修订或改名，请先人工处理')
        items.append({'entry_id': eid, 'path': (after or before).path, 'prior': prior, 'desired': desired,
                      'operation': 'deleted' if not desired else 'changed' if prior else 'new'})
        if extras_changed:
            items[-1]['native_extras_changed'] = True
        if show_content:
            items[-1].update(before=before.content if before else '', after=after.content if after else '')
    if not items:
        raise HTTPException(409, '与当前版本没有内容差异')
    return {'parent_id': ws.latest_release, 'compensating': ws.profile in node_markdown.MODERN, 'items': items}


def compensate(db, ws, release):
    """Create new *review* revisions in the worker transaction. Native history stays native."""
    team_id = ws.id
    old = require_in_team(db, Release, release.rollback_of, team_id)
    changes = rollback_plan(db, ws, old)['items']
    target, ids = snapshot(db, team_id), []
    actor = require(db, User, release.author_id)
    if not actor.active or actor.role != 'admin':
        raise ValueError('发起撤销的管理员已停用')
    for item in changes:
        eid = item['entry_id']
        previous = require(db, Revision, item['desired'] or item['prior'])
        deleted = item['operation'] == 'deleted'
        rev = new_revision(db, require_in_team(db, Entry, eid, team_id), '' if deleted else previous.content, actor,
                           previous.source, kind_hint=previous.kind,
                           operation='delete' if deleted else 'upsert')
        rev.status = 'approved'
        rev.origin = {**previous.origin, 'matched': False, 'rollback_of': old.id,
                      'restored_from': item['desired'], 'base': release.parent_id}
        db.add(Decision(revision_id=rev.id, author_id=actor.id, status='approved',
                        reason=release.notes.strip() or '管理员确认历史版本差异并发布补偿修订'))
        audit(db, actor, 'release.compensate', rev.id, team_id=team_id, **item, release=release.id)
        ids.append(rev.id)
        if deleted:
            target.pop(eid)
        else:
            target[eid] = rev.id
    release.snapshot, release.changes = target, ids
    db.flush()


def prepare_release(db, user, name, notes, revision_ids=None, rollback_id=None, expected_parent=None, team_id=DEFAULT_TEAM_ID):
    from .structured_push import profile_blockers

    ws = workspace_lock(db, team_id)
    if db.scalar(select(Release.id).where(Release.team_id == team_id, Release.status.in_(['queued', 'processing']))):
        raise HTTPException(409, '已有发布任务正在执行，请稍后再试')
    base = snapshot(db, team_id)
    if rollback_id:
        if revision_ids:
            raise HTTPException(422, '回退不能同时指定新修订')
        old = require_in_team(db, Release, rollback_id, team_id)
        if old.profile != ws.profile:
            raise HTTPException(409, '历史版本规则不同，请先核对引擎，不能跨版本回退')
        if old.status != 'ready':
            raise HTTPException(409, '只能回退到成功的历史发布版本')
        if ws.profile in node_markdown.MODERN:
            if not expected_parent or expected_parent != ws.latest_release:
                raise HTTPException(409, '请核对当前发布基准及撤销差异后确认')
            rollback_plan(db, ws, old)
        target = dict(old.snapshot)
    else:
        selected = set(revision_ids or [])
        if not selected:
            raise HTTPException(422, '请选择通过裁决且未发布的版本')
        target = dict(base)
        published = published_revision_ids(db, team_id)
        revisions = db.scalars(select(Revision).where(Revision.team_id == team_id, Revision.id.in_(selected))).all()
        if len(revisions) != len(selected):
            raise HTTPException(422, '包含无效版本')
        incompatible = profile_blockers(db, team_id, ws.profile, selected)
        for rev in revisions:
            entry = db.get(Entry, rev.entry_id)
            if not entry or entry.team_id != team_id:
                raise HTTPException(422, '包含无效版本')
            if rev.status != 'approved' or entry.current_revision != rev.id:
                raise HTTPException(409, f'「{rev.title}」不是最新的已通过版本')
            if entry.published_revision == rev.id:
                raise HTTPException(409, f'「{rev.title}」已经发布')
            if rev.id in incompatible:
                raise HTTPException(409, f'「{rev.title}」{incompatible[rev.id]}')
            if base.get(entry.id) != rev.base_published:
                raise HTTPException(409, f'「{rev.title}」的发布基线已变化，请重新修订和审核')
            if rev.group_id:
                related = db.scalars(select(Revision.id).join(Entry, Entry.current_revision == Revision.id).where(
                    Entry.team_id == team_id, Revision.group_id == rev.group_id)).all()
                if not set(related).issubset(selected | published):
                    raise HTTPException(409, '关联变更组必须全部通过并一起发布')
            if rev.operation == 'delete':
                target.pop(entry.id, None)
            else:
                target[entry.id] = rev.id
    paths = [db.get(Revision, rid).path.casefold() for rid in target.values()]
    if len(paths) != len(set(paths)):
        raise HTTPException(409, '发布版本存在文件名冲突，请先解决重命名冲突')
    release = Release(team_id=team_id, name=name, notes=notes, author_id=user.id, parent_id=ws.latest_release,
                      rollback_of=rollback_id, profile=ws.profile, snapshot=target, changes=list(revision_ids or []))
    db.add(release)
    db.flush()
    db.add(Job(team_id=team_id, kind='release', target_id=release.id))
    audit(db, user, 'release.request', release.id, team_id=team_id, count=len(target), rollback_of=rollback_id)
    return release
