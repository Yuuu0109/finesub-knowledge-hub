"""Short, advisory review sessions on immutable revisions."""
from collections import Counter, OrderedDict, defaultdict
import copy
import json
import re
import threading
from typing import Literal, NamedTuple

from datetime import datetime, timezone

from fastapi import APIRouter, Depends, HTTPException, Query, Request
from pydantic import BaseModel, ConfigDict, Field
from sqlalchemy import select

from . import compat, delta, native, node_markdown, structured_push
from .db import DEFAULT_TEAM_ID, Entry, QuickVote, Release, Review, Revision
from .security import admin, current_team_id, current_user, db_session
from .services import (approve_together, audit, current_revisions, decide, get_team, new_revision,
                       prepare_release, require, require_in_team, revision_view, snapshot,
                       workspace_lock)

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
    items: list[Target] = Field(min_length=1, max_length=200)
    allow_risks: bool = False
    publish: bool = False
    release_name: str = Field(default='', max_length=120)
    release_notes: str = Field(default='', max_length=10000)


def pending(db, rid, team_id=DEFAULT_TEAM_ID):
    r = require_in_team(db, Revision, rid, team_id)
    entry = require_in_team(db, Entry, r.entry_id, team_id)
    if entry.current_revision != rid or r.status != 'pending' or entry.published_revision == rid:
        raise HTTPException(409, '此题已更新或已裁决，请刷新')
    return r


def _projections(db, profile, revisions):
    if not native.configured(profile):
        return {}
    prior = {r.base_published for r in revisions if r.base_published}
    old = db.scalars(select(Revision).where(Revision.id.in_(prior))).all() if prior else []
    try:
        return native.project(profile, ((r.category, r.content) for r in [*revisions, *old]))
    except ValueError as exc:
        raise HTTPException(422, str(exc)) from exc


class _Assessment(NamedTuple):
    generation: tuple[str, int]
    signature: str
    items: list[dict]


_ASSESS_CACHE_LOCK = threading.Lock()
_ASSESS_CACHE: OrderedDict[tuple, _Assessment] = OrderedDict()
_ASSESS_CACHE_MAX = 32


def _remember_assessment(key, snapshot):
    with _ASSESS_CACHE_LOCK:
        # A slower request may finish after a newer vote or even an empty queue.
        current = _ASSESS_CACHE.get(key)
        if current is not None and current.generation > snapshot.generation:
            return
        _ASSESS_CACHE[key] = snapshot
        _ASSESS_CACHE.move_to_end(key)
        while len(_ASSESS_CACHE) > _ASSESS_CACHE_MAX:
            _ASSESS_CACHE.popitem(last=False)


def parts(db, r, projections, rev_map=None):
    old = (rev_map.get(r.base_published) if rev_map is not None else db.get(Revision, r.base_published)) if r.base_published else None
    if r.operation == 'delete':
        rows = [{'section': '删除整个条目', 'kind': 'document', 'before': old.content if old else r.content, 'after': ''}]
    else:
        try:
            rows = delta.changes(old.content if old else '', r.content, r.category, projections)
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


def independent_counts(db, revisions):
    if not revisions:
        return {}
    authors = {r.id: r.author_id for r in revisions}
    written = select(Review.revision_id, Review.author_id).where(
        Review.revision_id.in_(authors.keys()), Review.verdict.notin_(('reply', 'note')))
    short = select(QuickVote.revision_id, QuickVote.author_id).where(QuickVote.revision_id.in_(authors.keys()))
    # UNION counts the same account only once across reviews and quick votes.
    return Counter(rid for rid, uid in db.execute(written.union(short)) if authors[rid] != uid)


@router.get('/cards')
def cards(request: Request, user=member, db=session):
    team_id = current_team_id(request)
    pending_revs = db.scalars(select(Revision).join(Entry, Entry.current_revision == Revision.id)
                              .where(Entry.team_id == team_id, Revision.status == 'pending', Revision.author_id != user.id)
                              .order_by(Revision.created_at, Revision.id)).all()
    ids = [r.id for r in pending_revs]
    completed = set(db.scalars(select(Review.revision_id).where(
        Review.revision_id.in_(ids), Review.author_id == user.id, Review.verdict.notin_(('reply', 'note')))))
    voted = db.scalars(select(QuickVote).where(QuickVote.revision_id.in_(ids), QuickVote.author_id == user.id)
                       .order_by(QuickVote.created_at.desc(), QuickVote.id.desc())).all()
    last = next((v for v in voted if v.revision_id not in completed), None)
    answered = {(v.revision_id, v.part) for v in voted}
    items, total, done, previous = [], 0, 0, None
    projections = _projections(db, get_team(db, team_id).profile, pending_revs)
    for r in pending_revs:
        for row in parts(db, r, projections):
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
    elif r.origin.get('format') == 'team-merge' and not r.origin.get('edited_from'):
        for lp in r.origin.get('line_provenance', []):
            if lp.get('section') == row['section'] and lp.get('body') == row['after']:
                ev_lines = [f"{e.get('source', '')} ({e.get('path', '')}:{e.get('line', 0)}) · {e.get('quote', '')}"
                            for e in lp.get('evidence', [])[:4]]
                prefix = 'AI 综合建议' if lp.get('synthesis') == 'ai_merged' else '多源汇总依据'
                note = f"\n备注 · {lp['conflict_note']}" if lp.get('conflict_note') else ''
                card['citation'] = prefix + '\n' + '\n'.join(ev_lines) + note
                break
    return card


@router.post('/vote')
def vote(body: Answer, request: Request, user=member, db=session):
    team_id = current_team_id(request)
    r = pending(db, body.revision_id, team_id)
    if r.author_id == user.id:
        raise HTTPException(403, '提交人不能为自己的修订投票')
    profile = get_team(db, team_id).profile
    views = _projections(db, profile, [r])
    if not any(p['part'] == body.part for p in parts(db, r, views)):
        raise HTTPException(409, '题目已变化')
    ws = workspace_lock(db, team_id)
    db.expire_all()
    r = pending(db, body.revision_id, team_id)
    if r.author_id == user.id:
        raise HTTPException(403, '提交人不能为自己的修订投票')
    if ws.profile != profile:
        views = _projections(db, ws.profile, [r])
        if not any(p['part'] == body.part for p in parts(db, r, views)):
            raise HTTPException(409, '题目已变化')
    existing = db.scalar(select(QuickVote).where(QuickVote.revision_id == r.id,
                         QuickVote.part == body.part, QuickVote.author_id == user.id))
    if existing or db.scalar(select(Review.id).where(Review.revision_id == r.id,
                              Review.author_id == user.id, Review.verdict.notin_(('reply', 'note')))):
        raise HTTPException(409, '已经回答过，请先撤回')
    v = QuickVote(author_id=user.id, **body.model_dump())
    db.add(v)
    db.flush()
    audit(db, user, 'quick.vote', v.id, team_id=team_id, **body.model_dump())
    return {'id': v.id}


@router.post('/undo')
def undo(body: Undo, request: Request, user=member, db=session):
    team_id = current_team_id(request)
    workspace_lock(db, team_id)
    v = require(db, QuickVote, body.id)
    if v.author_id != user.id:
        raise HTTPException(403, '只能撤回自己的回答')
    pending(db, v.revision_id, team_id)
    audit(db, user, 'quick.undo', v.id, team_id=team_id, revision_id=v.revision_id, part=v.part)
    db.delete(v)
    return {'ok': True}


def names(r, projections):
    if r.category not in ('common', 'streamer') or r.operation == 'delete':
        return set()
    view = projections.get((r.category, r.content))
    if view and 'match_keys' in view:
        return set(view['match_keys'])
    try:
        native_names = node_markdown.native_names(r.content, r.title)
    except ValueError:
        native_names = []
    return {node_markdown.match_key(n) for n in [r.title, *re.split(r'[,、，/／]', r.aliases),
            *native_names] if n.strip()}


def assess(db, requested=None, team_id=DEFAULT_TEAM_ID):
    items = _assessment_snapshot(db, requested, team_id)
    return copy.deepcopy(items) if requested is None else items


def _assessment_snapshot(db, requested, team_id):
    """Shared queue items are read-only. Targeted decisions always assess afresh."""
    ws = get_team(db, team_id)
    cache_key = None
    if requested is None:
        cache_key = (db.get_bind().engine, team_id)
        generation = (ws.created_at, ws.serial)
    base = snapshot(db, team_id)
    current = current_revisions(db, team_id)
    selected = [r for r in current if r.status == 'pending' and (requested is None or r.id in requested)]
    ids = [r.id for r in selected]
    if not ids:
        if cache_key is not None:
            _remember_assessment(cache_key, _Assessment(generation, '', []))
        return []
    votes = votes_for(db, ids)
    records = defaultdict(list)
    for review in db.scalars(select(Review).where(Review.revision_id.in_(ids), Review.verdict.notin_(('reply', 'note')))):
        records[review.revision_id].append(review)
    if cache_key is not None:
        try:
            engine = native.projection_scope(ws.profile) if native.configured(ws.profile) else None
        except ValueError as exc:
            raise HTTPException(422, str(exc)) from exc
        rev_sig = tuple(sorted((r.id, r.entry_id, r.status, r.digest, r.path, r.group_id, r.base_published, r.source,
                                compat.digest(json.dumps(r.origin, sort_keys=True, ensure_ascii=False))) for r in current))
        vote_sig = tuple(sorted((v.revision_id, v.id, v.author_id, v.part, v.choice, v.reason)
                                for group in votes.values() for v in group))
        review_sig = tuple(sorted((rv.revision_id, rv.id, rv.author_id, rv.verdict)
                                  for group in records.values() for rv in group))
        signature = compat.digest(json.dumps([ws.profile, ws.latest_release, engine, base,
                                              rev_sig, vote_sig, review_sig], sort_keys=True, ensure_ascii=False))
        with _ASSESS_CACHE_LOCK:
            cached = _ASSESS_CACHE.get(cache_key)
            if cached is not None and cached.generation == generation and cached.signature == signature:
                _ASSESS_CACHE.move_to_end(cache_key)
                return cached.items
    owners = defaultdict(set)
    extra_ids = ({*base.values()} | {r.base_published for r in selected if r.base_published}
                 | {r.parent_id for r in selected if r.parent_id})
    rev_map = {r.id: r for r in current}
    missing_ids = extra_ids - rev_map.keys()
    if missing_ids:
        for rev in db.scalars(select(Revision).where(Revision.id.in_(list(missing_ids)))):
            rev_map[rev.id] = rev
    all_revisions = [*current, *(rev_map[rid] for rid in base.values() if rid in rev_map)]
    projections = _projections(db, ws.profile, all_revisions)
    for other in all_revisions:
        for name in names(other, projections):
            owners[name].add(other.entry_id)
    items = []
    for r in selected:
        risks, errors = [], []
        rows = parts(db, r, projections, rev_map=rev_map)
        if r.operation == 'delete' or any(not row['after'] for row in rows):
            risks.append('删除')
        if r.origin.get('edited_from'):
            risks.append('手工修订')
        if r.origin.get('format') == 'FineSub JSONL':
            risks.append('原生提案')
        if r.origin.get('format') == structured_push.FORMAT and not r.origin.get('edited_from'):
            summary = r.origin.get('summary', {})
            if summary.get('misheard_count') or summary.get('links_count'):
                risks.append('误听词或内部关系待核对')
        if r.group_id or len(rows) > (1 if r.base_published else 5):
            risks.append('关联或多处变更')
        if r.category == 'style':
            risks.append('翻译风格')
        if any(row['kind'] == 'document' or '|' in row['before'] + row['after'] or
               re.match(r'^\[(本名|别名|读音|类型|官方译名)\]', row['after']) for row in rows):
            risks.append('结构、身份或术语')
        if base.get(r.entry_id) != r.base_published:
            risks.append('发布基线冲突')
        if any(len(owners[n]) > 1 for n in names(r, projections)):
            risks.append('名称或别名冲突')
        if r.operation != 'delete':
            previous = rev_map.get(r.parent_id) if r.parent_id else r
            baseline = previous.content if previous and previous.path == r.path and previous.operation != 'delete' else None
            warnings, errors = compat.validate(r.path, r.content, ws.profile, baseline=baseline)
            issue = projections.get((r.category, r.content), {}).get('error')
            if issue and not errors:
                errors.append(issue)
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
        if r.origin.get('format') == 'team-merge':
            if r.origin.get('ai_assisted'):
                risks.append('AI 汇总待核对')
            if r.origin.get('bucket') in ('field_conflict', 'entity_ambiguity', 'unstructured_note'):
                risks.append('合并冲突或消歧')
            if any(s.get('trust_tier') == 'untrusted_external' for s in r.origin.get('sources', [])):
                risks.append('外部资料待核对')
        # One person contributes at most one independent signal for a revision.
        # The most cautious answer wins. A single objection always blocks bulk.
        signals, comments, fingerprint = {}, [], []
        for v in votes[r.id]:
            if v.author_id != r.author_id:
                weight = {'ok': 1, 'unsure': 2, 'issue': 3}[v.choice]
                signals[v.author_id] = max(signals.get(v.author_id, 0), weight)
                if v.choice != 'ok' or v.reason:
                    comments.append({'choice': v.choice, 'part': v.part, 'reason': v.reason})
            fingerprint.append(v.id)
        for record in records[r.id]:
            if record.author_id != r.author_id:
                weight = {'approve': 1, 'evidence': 2}.get(record.verdict, 3)
                signals[record.author_id] = max(signals.get(record.author_id, 0), weight)
            fingerprint.append(record.id)
        counts = Counter(signals.values())
        if counts[2] or counts[3]:
            risks.append('有问题或不确定')
        stamp = compat.digest(json.dumps([ws.profile, ws.latest_release, r.id, sorted(fingerprint), sorted(signals.items()), risks, errors]))
        items.append({**revision_view(r), 'stamp': stamp, 'risks': risks, 'errors': errors,
                      'ok': counts[1], 'unsure': counts[2], 'issue': counts[3], 'comments': comments,
                      'rows': rows, 'origin': copy.deepcopy(r.origin) if cache_key is not None else r.origin})
    ordered = sorted(items, key=lambda i: (-bool(i['risks']), -bool(i['issue'] or i['unsure']), i['created_at'], i['id']))
    if cache_key is not None:
        _remember_assessment(cache_key, _Assessment(generation, signature, ordered))
    return ordered


@router.get('/queue')
def queue(request: Request, scope: Literal['all', 'risk', 'normal'] = 'all', page: int = Query(1, ge=1), user=manager, db=session):
    team_id = current_team_id(request)
    items = _assessment_snapshot(db, None, team_id)
    risk = sum(bool(i['risks']) for i in items)
    # Assessments sort risky items first. Copy only this page before adding request-specific data.
    start = risk if scope == 'normal' else 0
    end = risk if scope == 'risk' else len(items)
    offset = start + (page - 1) * 20
    visible = copy.deepcopy(items[offset:min(offset + 20, end)])
    summaries = structured_push.review_summaries(db, team_id, [i['id'] for i in visible])
    for item in visible:
        if item['id'] in summaries:
            item['push_summary'] = summaries[item['id']]
    return {'total': len(items), 'risk': risk, 'count': end - start, 'items': visible}


def checked(db, targets, team_id=DEFAULT_TEAM_ID):
    ids = {t.id: t.stamp for t in targets}
    items = assess(db, ids, team_id=team_id)
    if len(items) != len(targets) or any(ids[item['id']] != item['stamp'] for item in items):
        raise HTTPException(409, '内容、投票或校验状态已变化，请刷新后确认')
    return items


@router.post('/bulk')
def bulk(body: Bulk, request: Request, user=manager, db=session):
    team_id = current_team_id(request)
    ws = workspace_lock(db, team_id)
    if body.publish and db.scalar(select(Release.id).where(
            Release.team_id == team_id, Release.status.in_(['queued', 'processing']))):
        raise HTTPException(409, '已有发布任务正在执行，请稍后再试')
    items = checked(db, body.items, team_id=team_id)
    if body.allow_risks:
        for item in items:
            if item['errors']:
                raise HTTPException(422, f'「{item["title"]}」校验未通过：' + '；'.join(item['errors']))
            if '发布基线冲突' in item['risks']:
                raise HTTPException(409, f'「{item["title"]}」发布基线已变化，请先在详情页处理')
    elif any(i['risks'] for i in items):
        raise HTTPException(409, '风险项必须逐条处理')
    report = approve_together(db, ws, [(require(db, Revision, i['id']), '管理员批量通过') for i in items],
                              user, require_native=not body.allow_risks)
    release_id = None
    if body.publish:
        # Keep the publication bound to the exact selection checked above.
        # prepare_release rejects incomplete groups in the same transaction.
        default_name = f"知识库 · {datetime.now(timezone.utc).strftime('%Y-%m-%d %H:%M')}"
        release = prepare_release(db, user, body.release_name.strip() or default_name, body.release_notes,
                                  revision_ids=[i['id'] for i in items], team_id=team_id)
        release_id = release.id
    audit(db, user, 'quick.bulk', team_id=team_id, detail=report, ids=[i['id'] for i in items],
          allow_risks=body.allow_risks, release_id=release_id)
    return {'approved': len(items), 'native': report, 'release_id': release_id}


@router.post('/final')
def final(body: Final, request: Request, user=manager, db=session):
    team_id = current_team_id(request)
    ws = workspace_lock(db, team_id)
    checked(db, [body], team_id=team_id)
    r = pending(db, body.id, team_id)
    if body.action == 'approved' and snapshot(db, team_id).get(r.entry_id) != r.base_published:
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
            audit(db, user, 'quick.edit', r.id, team_id=team_id, previous=body.id)
    reason = body.reason.strip() or ('管理员逐条确认' if body.action == 'approved' else '请核对后重新提交')
    return decide(db, r.entry_id, r.id, body.action, reason, user, team_id=team_id)
