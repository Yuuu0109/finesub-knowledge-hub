"""Short, advisory review sessions on immutable revisions."""
from collections import Counter, defaultdict
import json
import re
from typing import Literal

from fastapi import APIRouter, Depends, HTTPException, Query
from pydantic import BaseModel, ConfigDict, Field
from sqlalchemy import select

from . import compat, delta, native, node_markdown
from .db import Entry, QuickVote, Review, Revision, User, Workspace
from .security import admin, current_user, db_session
from .services import (audit, compatibility_baseline, current_revisions, decide, new_revision, require,
                       revision_view, snapshot, workspace_lock)

router = APIRouter(prefix='/api/quick')
member = Depends(current_user, scope='function')
manager = Depends(admin, scope='function')
session = Depends(db_session, scope='function')


class Payload(BaseModel):
    model_config = ConfigDict(extra='forbid')


class Answer(Payload):
    revision_id: str
    part: str
    choice: Literal['ok', 'issue', 'unsure']
    reason: str = Field(default='', max_length=200)


class Undo(Payload):
    id: str


class Target(Payload):
    id: str
    stamp: str


class Final(Target):
    action: Literal['approved', 'needs_changes', 'rejected']
    reason: str = Field(default='', max_length=500)
    content: str | None = Field(default=None, max_length=1_000_000)


class Bulk(Payload):
    items: list[Target] = Field(min_length=1, max_length=50)


def pending(db, rid):
    r = require(db, Revision, rid)
    entry = require(db, Entry, r.entry_id)
    if entry.current_revision != rid or r.status != 'pending' or entry.published_revision == rid:
        raise HTTPException(409, '此题已更新或已裁决，请刷新')
    return r


def parts(db, r):
    old = db.get(Revision, r.base_published) if r.base_published else None
    if r.operation == 'delete':
        rows = [{'section': '删除整个条目', 'kind': 'document', 'before': old.content if old else r.content, 'after': ''}]
    else:
        try:
            rows = delta.changes(old.content if old else '', r.content)
        except ValueError:
            rows = []
        # Native create_entry needs an intro. A generated heading is context, not a second fact.
        if not old and r.origin.get('external') and not r.origin.get('edited_from'):
            rows = [row for row in rows if row['section'] != '简介' or row['after'] != f'{r.title} · 公开资料']
        if old and old.kind != r.kind:
            rows.append({'section': '索引类型', 'kind': 'document', 'before': old.kind, 'after': r.kind})
        if old and old.path != r.path:
            rows.insert(0, {'section': '路径', 'kind': 'document', 'before': old.path, 'after': r.path})
        if not rows:
            rows = [{'section': '全文复核', 'kind': 'document', 'before': old.content if old else '', 'after': r.content}]
    for index, row in enumerate(rows):
        row['part'] = compat.digest(json.dumps([index, row], sort_keys=True, ensure_ascii=False))
    return rows


def votes_for(db, ids):
    grouped = defaultdict(list)
    for vote in db.scalars(select(QuickVote).where(QuickVote.revision_id.in_(ids))):
        grouped[vote.revision_id].append(vote)
    return grouped


def identities(db):
    return dict(db.execute(select(User.id, User.review_as_id).where(User.review_as_id.is_not(None))).all())


def linked_ids(db, user):
    key = user.review_as_id or user.id
    return {key, user.id, *db.scalars(select(User.id).where(User.review_as_id == key))}


def independent_counts(db, revisions):
    if not revisions:
        return {}
    links = identities(db)
    authors = {r.id: links.get(r.author_id, r.author_id) for r in revisions}
    written = select(Review.revision_id, Review.author_id).where(
        Review.revision_id.in_(authors.keys()), Review.verdict != 'reply')
    short = select(QuickVote.revision_id, QuickVote.author_id).where(QuickVote.revision_id.in_(authors.keys()))
    people = {(rid, links.get(uid, uid)) for rid, uid in db.execute(written.union(short))}
    return Counter(rid for rid, uid in people if authors[rid] != uid)


@router.get('/cards')
def cards(user=member, db=session):
    same = linked_ids(db, user)
    pending_revs = db.scalars(select(Revision).join(Entry, Entry.current_revision == Revision.id)
                              .where(Revision.status == 'pending', Revision.author_id.not_in(same))
                              .order_by(Revision.created_at, Revision.id)).all()
    ids = [r.id for r in pending_revs]
    completed = set(db.scalars(select(Review.revision_id).where(
        Review.revision_id.in_(ids), Review.author_id.in_(same), Review.verdict != 'reply')))
    voted = db.scalars(select(QuickVote).where(QuickVote.revision_id.in_(ids), QuickVote.author_id.in_(same))
                       .order_by(QuickVote.created_at.desc(), QuickVote.id.desc())).all()
    last = next((v for v in voted if v.author_id == user.id and v.revision_id not in completed), None)
    answered = {(v.revision_id, v.part) for v in voted}
    items, total, done, previous = [], 0, 0, None
    for r in pending_revs:
        for row in parts(db, r):
            total += 1
            if r.id in completed or (r.id, row['part']) in answered:
                done += 1
                if last and last.revision_id == r.id and last.part == row['part']:
                    previous = {'id': last.id, 'card': card_view(r, row)}
            elif len(items) < 12:
                items.append(card_view(r, row))
    return {'items': items, 'total': total, 'done': done, 'previous': previous}


def card_view(r, row):
    card = {**revision_view(r), **row, 'context': r.summary if row['section'] != '简介' else ''}
    if row['kind'] == 'term':
        card['topic'] = '术语'
    elif r.category == 'common' and re.match(r'^\[(角色名|本名|别名|读音|关系|配音)\]', row['after'] or row['before']):
        card['topic'] = '人物资料'
    if r.origin.get('external') and not r.origin.get('edited_from'):
        for fact in r.origin.get('facts', []):
            if row['after'] == f"[{fact['label']}] {fact['value']}":
                table = f"表 {fact['table']} · " if fact.get('table') else ''
                card['citation'] = (r.source.partition('\n')[0] + '\n' + table +
                                    f"第 {fact['position']} 行 · {fact['evidence']}")
                break
    return card


@router.post('/vote')
def vote(body: Answer, user=member, db=session):
    workspace_lock(db)
    r = pending(db, body.revision_id)
    same = linked_ids(db, user)
    if r.author_id in same:
        raise HTTPException(403, '提交人不能为自己的修订投票')
    if not any(p['part'] == body.part for p in parts(db, r)):
        raise HTTPException(409, '题目已变化')
    existing = db.scalar(select(QuickVote).where(QuickVote.revision_id == r.id,
                         QuickVote.part == body.part, QuickVote.author_id.in_(same)))
    if existing or db.scalar(select(Review.id).where(Review.revision_id == r.id,
                              Review.author_id.in_(same), Review.verdict != 'reply')):
        raise HTTPException(409, '已经回答过，请先撤回')
    v = QuickVote(author_id=user.id, **body.model_dump())
    db.add(v)
    db.flush()
    audit(db, user, 'quick.vote', v.id, **body.model_dump())
    return {'id': v.id}


@router.post('/undo')
def undo(body: Undo, user=member, db=session):
    workspace_lock(db)
    v = require(db, QuickVote, body.id)
    if v.author_id != user.id:
        raise HTTPException(403, '只能撤回自己的回答')
    pending(db, v.revision_id)
    audit(db, user, 'quick.undo', v.id, revision_id=v.revision_id, part=v.part)
    db.delete(v)
    return {'ok': True}


def names(r):
    if r.category not in ('common', 'streamer') or r.operation == 'delete':
        return set()
    try:
        native_names = node_markdown.native_names(r.content, r.title)
    except ValueError:
        native_names = []
    return {node_markdown.match_key(n) for n in [r.title, *re.split(r'[,、，/／]', r.aliases),
            *native_names] if n.strip()}


def assess(db, requested=None):
    ws = db.get(Workspace, 1)
    base = snapshot(db)
    current = current_revisions(db)
    selected = [r for r in current if r.status == 'pending' and (requested is None or r.id in requested)]
    ids = [r.id for r in selected]
    if not ids:
        return []
    links = identities(db)
    votes = votes_for(db, ids)
    records = defaultdict(list)
    for review in db.scalars(select(Review).where(Review.revision_id.in_(ids), Review.verdict != 'reply')):
        records[review.revision_id].append(review)
    owners = defaultdict(set)
    for other in [*current, *db.scalars(select(Revision).where(Revision.id.in_(list(base.values()))))]:
        for name in names(other):
            owners[name].add(other.entry_id)
    items = []
    for r in selected:
        risks, errors = [], []
        rows = parts(db, r)
        if r.operation == 'delete' or any(not row['after'] for row in rows):
            risks.append('删除')
        if r.origin.get('edited_from'):
            risks.append('手工修订')
        if r.origin.get('format') == 'FineSub JSONL':
            risks.append('原生提案')
        if r.group_id or len(rows) > (1 if r.base_published else 5):
            risks.append('关联或多处变更')
        if r.category == 'style':
            risks.append('翻译风格')
        if any(row['kind'] == 'document' or '|' in row['before'] + row['after'] or
               re.match(r'^\[(本名|别名|读音|类型|官方译名)\]', row['after']) for row in rows):
            risks.append('结构、身份或术语')
        if base.get(r.entry_id) != r.base_published:
            risks.append('发布基线冲突')
        if any(len(owners[n]) > 1 for n in names(r)):
            risks.append('名称或别名冲突')
        if r.operation != 'delete':
            warnings, errors = compat.validate(r.path, r.content, ws.profile, baseline=compatibility_baseline(db, r))
            if warnings:
                risks.append('兼容提示')
            if errors:
                risks.append('校验未通过')
        if not native.configured(ws.profile) or r.origin.get('profile') != ws.profile:
            risks.append('原生版本待核对')
        if not r.source.strip():
            risks.append('缺少来源')
        if r.origin.get('external'):
            if r.base_published or r.origin.get('level') not in ('official', 'cited') or not r.origin.get('matched'):
                risks.append('外部资料待核对')
        # One person contributes at most one independent signal for a revision.
        # The most cautious answer wins. A single objection always blocks bulk.
        signals, comments, fingerprint = {}, [], []
        owner = links.get(r.author_id, r.author_id)
        for v in votes[r.id]:
            actor = links.get(v.author_id, v.author_id)
            if actor != owner:
                weight = {'ok': 1, 'unsure': 2, 'issue': 3}[v.choice]
                signals[actor] = max(signals.get(actor, 0), weight)
                if v.choice != 'ok' or v.reason:
                    comments.append({'choice': v.choice, 'part': v.part, 'reason': v.reason})
            fingerprint.append(v.id)
        for record in records[r.id]:
            actor = links.get(record.author_id, record.author_id)
            if actor != owner:
                weight = {'approve': 1, 'evidence': 2}.get(record.verdict, 3)
                signals[actor] = max(signals.get(actor, 0), weight)
            fingerprint.append(record.id)
        counts = Counter(signals.values())
        if counts[2] or counts[3]:
            risks.append('有问题或不确定')
        stamp = compat.digest(json.dumps([ws.profile, ws.latest_release, r.id, sorted(fingerprint), sorted(signals.items()), risks, errors]))
        items.append({**revision_view(r), 'stamp': stamp, 'risks': risks, 'errors': errors,
                      'ok': counts[1], 'unsure': counts[2], 'issue': counts[3], 'comments': comments,
                      'rows': rows, 'origin': r.origin})
    return sorted(items, key=lambda i: (-bool(i['risks']), -bool(i['issue'] or i['unsure']), i['created_at'], i['id']))


@router.get('/queue')
def queue(scope: Literal['all', 'risk', 'normal'] = 'all', page: int = Query(1, ge=1), user=manager, db=session):
    items = assess(db)
    risk = sum(bool(i['risks']) for i in items)
    selected = [i for i in items if scope == 'all' or bool(i['risks']) == (scope == 'risk')]
    return {'total': len(items), 'risk': risk, 'count': len(selected), 'items': selected[(page - 1) * 20:page * 20]}


def checked(db, targets):
    ids = {t.id: t.stamp for t in targets}
    items = assess(db, ids)
    if len(items) != len(targets) or any(ids[item['id']] != item['stamp'] for item in items):
        raise HTTPException(409, '内容、投票或校验状态已变化，请刷新后确认')
    return items


@router.post('/bulk')
def bulk(body: Bulk, user=manager, db=session):
    ws = workspace_lock(db)
    items = checked(db, body.items)
    if any(i['risks'] for i in items):
        raise HTTPException(409, '风险项必须逐条处理')
    target = snapshot(db)
    target.update({i['entry_id']: i['id'] for i in items})
    docs = {r.path: {'content': r.content, 'kind': r.kind}
            for r in db.scalars(select(Revision).where(Revision.id.in_(list(target.values()))))}
    try:
        report = native.verify(ws.profile, docs)
    except ValueError as exc:
        raise HTTPException(422, str(exc)) from exc
    for item in items:
        decide(db, item['entry_id'], item['id'], 'approved', '管理员核对摘要并批量确认', user)
    audit(db, user, 'quick.bulk', detail=report, ids=[i['id'] for i in items])
    return {'approved': len(items), 'native': report}


@router.post('/final')
def final(body: Final, user=manager, db=session):
    ws = workspace_lock(db)
    checked(db, [body])
    r = pending(db, body.id)
    if body.action == 'approved' and snapshot(db).get(r.entry_id) != r.base_published:
        raise HTTPException(409, '发布基线已变化，请先在详情页合并修订')
    if body.content is not None:
        if body.action != 'approved' or r.operation == 'delete' or r.group_id:
            raise HTTPException(422, '该项需在详情页单独修订')
        if body.content != r.content:
            _, errors = compat.validate(r.path, body.content, ws.profile, baseline=r.content)
            if errors:
                raise HTTPException(422, '；'.join(errors))
            origin = {**r.origin, 'edited_from': r.id, 'matched': False}
            r = new_revision(db, db.get(Entry, r.entry_id), body.content, user, r.source, r.batch_id, kind_hint=r.kind)
            r.origin = origin
            audit(db, user, 'quick.edit', r.id, previous=body.id)
    reason = body.reason.strip() or ('管理员逐条确认' if body.action == 'approved' else '请核对后重新提交')
    return decide(db, r.entry_id, r.id, body.action, reason, user)
