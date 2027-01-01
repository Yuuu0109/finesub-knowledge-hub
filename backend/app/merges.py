"""Multi-source knowledge merge session API and zero-trust local Runner lease/proposal protocol."""
from collections import Counter
import json
import time
from typing import Literal

from fastapi import APIRouter, Depends, File, Form, HTTPException, Query, Request, UploadFile
from pydantic import BaseModel, ConfigDict, Field
from sqlalchemy import delete, select

from . import compat, delta, merge_engine, native, node_markdown
from .db import (DEFAULT_TEAM_ID, Entry, Material, MergeSession, MergeSource, MergeSourceDoc,
                 MergeUnit, Release, Revision, now, uid)
from .security import admin, current_team_id, current_user, db_session
from .services import approve_together, audit, new_revision, require_in_team, workspace_lock

router = APIRouter(prefix='/api/merge-sessions')
member = Depends(current_user, scope='function')
manager = Depends(admin, scope='function')
session_dep = Depends(db_session, scope='function')


class Payload(BaseModel):
    model_config = ConfigDict(extra='forbid', str_strip_whitespace=True)


class CreateSessionPayload(Payload):
    name: str = Field(min_length=1, max_length=160)


class LeaseRequest(Payload):
    runner_id: str = Field(min_length=1, max_length=64)
    limit: int = Field(default=5, ge=1, le=20)
    exclude_unit_ids: set[str] = Field(default_factory=set)
    ttl_seconds: int = Field(default=300, ge=60, le=900)
    buckets: list[Literal['entity_ambiguity', 'field_conflict', 'unstructured_note']] = Field(
        default_factory=lambda: ['entity_ambiguity', 'field_conflict', 'unstructured_note'])


class ProposalPayload(Payload):
    unit_stamp: str = Field(min_length=64, max_length=64)
    runner_id: str = Field(default='', max_length=64)
    proposal: dict
    provider_meta: dict = Field(default_factory=dict)


class ResolveUnitPayload(Payload):
    action: Literal['ready', 'skip', 'edit', 'split']
    content: str | None = Field(default=None, max_length=1_000_000)
    split_titles: dict[str, str] = Field(default_factory=dict, max_length=2000)
    model_config = ConfigDict(extra='forbid', str_strip_whitespace=False)


class CommitSessionPayload(Payload):
    unit_ids: list[str] = Field(default_factory=list, max_length=2000)
    auto_approve: bool = False


def _session_view(db, ms: MergeSession) -> dict:
    sources = db.scalars(select(MergeSource).where(MergeSource.session_id == ms.id).order_by(MergeSource.created_at)).all()
    units = db.scalars(select(MergeUnit).where(MergeUnit.session_id == ms.id)).all()
    buckets = Counter(u.bucket for u in units)
    ai_counts = Counter(u.ai_status for u in units)
    status_counts = Counter(u.status for u in units)
    return {
        'id': ms.id, 'team_id': ms.team_id, 'name': ms.name, 'author_id': ms.author_id,
        'base_release_id': ms.base_release_id, 'profile': ms.profile, 'status': ms.status,
        'stats': {'total_units': len(units), 'buckets': dict(buckets),
                  'ai_status': dict(ai_counts), 'unit_status': dict(status_counts)},
        'sources': [{
            'id': s.id, 'code': s.code, 'label': s.label, 'contributor_name': s.contributor_name,
            'source_kind': s.source_kind, 'trust_tier': s.trust_tier, 'source_profile': s.source_profile,
            'digest': s.digest, 'created_at': s.created_at,
        } for s in sources],
        'created_at': ms.created_at, 'updated_at': ms.updated_at,
    }


def _needs_manual_review(unit: MergeUnit) -> bool:
    if unit.ai_status not in ('not_needed', 'completed'):
        return True
    if any(c.get('kind') in ('entity', 'absorption') for c in unit.conflicts_json):
        return True
    proposal = unit.ai_proposal_json
    if proposal.get('reviewed_by'):
        return False
    if proposal.get('unresolved_choices'):
        return True
    # Legacy models could leave a default field in place without covering
    # its alternatives. Only the server can record that check or a human edit.
    if unit.conflicts_json and not proposal.get('conflicts_checked'):
        return True
    decision = proposal.get('entity_decision') or {}
    return unit.bucket == 'entity_ambiguity' and decision.get('verdict') != 'same_entity'


def _has_current_projection(unit: MergeUnit, profile: str) -> bool:
    if profile not in node_markdown.MODERN:
        return True
    return (native.configured(profile) and bool(unit.candidates_json) and
            all(c.get('parser_commit') == node_markdown.MODERN[profile] for c in unit.candidates_json))


def _unit_view(u: MergeUnit, profile: str, include_draft: bool = True) -> dict:
    needs_review = _needs_manual_review(u)
    data = {
        'id': u.id, 'session_id': u.session_id, 'cluster_key': u.cluster_key,
        'category': u.category, 'target_entry_id': u.target_entry_id, 'target_path': u.target_path,
        'kind_hint': u.kind_hint, 'bucket': u.bucket, 'unit_stamp': u.unit_stamp,
        'conflicts': u.conflicts_json, 'candidates': u.candidates_json,
        'line_provenance': u.line_provenance_json, 'ai_status': u.ai_status,
        'ai_proposal': u.ai_proposal_json, 'ai_provider_meta': u.ai_provider_meta_json,
        'absorb_paths': u.absorb_paths_json, 'status': u.status,
        'needs_manual_review': needs_review,
        'can_auto_approve': u.status == 'ready' and not needs_review and _has_current_projection(u, profile),
        'committed_revision_id': u.committed_revision_id,
    }
    if include_draft:
        data['evidence_pool'] = u.evidence_pool_json
        data['deterministic_draft'] = u.deterministic_draft
        data['final_content'] = u.final_content
    return data


def _baseline_docs(db, team_id: str, release_id: str | None) -> dict[str, dict]:
    if not release_id:
        return {}
    rel = db.get(Release, release_id)
    if not rel or rel.team_id != team_id or rel.status != 'ready':
        return {}
    revs = db.scalars(select(Revision).where(Revision.id.in_(list(rel.snapshot.values())))).all() if rel.snapshot else []
    return {r.path: {'entry_id': r.entry_id, 'revision_id': r.id, 'content': r.content, 'kind': r.kind} for r in revs}


@router.post('')
def create_session(body: CreateSessionPayload, request: Request, user=manager, db=session_dep):
    team_id = current_team_id(request)
    ws = workspace_lock(db, team_id)
    ms = MergeSession(team_id=team_id, name=body.name, author_id=user.id,
                      base_release_id=ws.latest_release, profile=ws.profile, status='collecting')
    db.add(ms)
    db.flush()
    audit(db, user, 'merge.create', ms.id, team_id=team_id, name=ms.name, base_release=ws.latest_release)
    return _session_view(db, ms)


@router.get('')
def list_sessions(request: Request, user=manager, db=session_dep):
    team_id = current_team_id(request)
    rows = db.scalars(select(MergeSession).where(MergeSession.team_id == team_id)
                      .order_by(MergeSession.created_at.desc()).limit(50)).all()
    return [_session_view(db, ms) for ms in rows]


@router.get('/{session_id}')
def get_session(session_id: str, request: Request, user=manager, db=session_dep):
    ms = require_in_team(db, MergeSession, session_id, current_team_id(request))
    return _session_view(db, ms)


@router.post('/{session_id}/sources')
async def add_source(
    session_id: str, request: Request,
    label: str = Form(..., max_length=160),
    contributor_name: str = Form('', max_length=80),
    category: Literal['common', 'streamer', 'style'] = Form('common'),
    trust_tier: Literal['team_package', 'member_library', 'untrusted_external'] = Form('member_library'),
    file: UploadFile | None = File(None),
    material_id: str = Form('', max_length=32),
    user=manager, db=session_dep,
):
    team_id = current_team_id(request)
    ms = require_in_team(db, MergeSession, session_id, team_id)
    if ms.status == 'committed':
        raise HTTPException(409, '该合并会话已提交入审，请新建会话')
    if bool(file) == bool(material_id):
        raise HTTPException(422, '请上传文件或提供公开资料票据二选一')

    existing_count = len(db.scalars(select(MergeSource.id).where(MergeSource.session_id == ms.id)).all())
    code = f'S{existing_count + 1}'
    try:
        if material_id:
            ticket = db.get(Material, material_id)
            if not ticket or ticket.team_id != team_id or ticket.expires <= time.time():
                raise ValueError('公开资料预览已过期或不属于当前团队')
            docs = merge_engine.documents_from_material(ticket.info, default_category=category)
            meta = {'source_kind': 'public_wiki', 'source_profile': ms.profile, 'manifest': ticket.info, 'notices': []}
            source_digest = compat.digest(json.dumps(ticket.info, sort_keys=True, ensure_ascii=False))
        else:
            raw = await file.read(compat.MAX_TOTAL + 1)
            docs, meta = merge_engine.parse_source_upload(file.filename or 'upload.md', raw,
                                                          default_category=category, profile=ms.profile)
            source_digest = compat.digest(raw)
    except ValueError as exc:
        raise HTTPException(422, str(exc)) from exc

    src = MergeSource(
        session_id=ms.id, team_id=team_id, code=code, label=label.strip(),
        contributor_name=contributor_name.strip(), source_kind=meta['source_kind'],
        trust_tier=trust_tier, source_profile=meta.get('source_profile', ''),
        digest=source_digest, manifest_json=meta.get('manifest', {}),
    )
    db.add(src)
    db.flush()
    for d in docs:
        db.add(MergeSourceDoc(
            source_id=src.id, session_id=ms.id, category=d['category'], raw_path=d['raw_path'],
            title=d['title'], kind=d['kind'], aliases=d['aliases'], raw_content=d['raw_content'],
            parsed_rows_json=d['parsed_rows'], unstructured=d['unstructured'],
            validation_errors=d['validation_errors'],
        ))
    ms.updated_at = now()
    audit(db, user, 'merge.source.add', src.id, team_id=team_id, session_id=ms.id,
          code=code, kind=src.source_kind, docs=len(docs))
    return {'id': src.id, 'code': code, 'docs': len(docs), 'source_kind': src.source_kind, 'notices': meta.get('notices', [])}


def _source_docs(db, ms, paths=None):
    sources = {s.id: s for s in db.scalars(select(MergeSource).where(MergeSource.session_id == ms.id)).all()}
    if not sources:
        raise HTTPException(422, '请先添加至少一份知识库来源')
    query = select(MergeSourceDoc).where(MergeSourceDoc.session_id == ms.id)
    if paths is not None:
        query = query.where(MergeSourceDoc.raw_path.in_(paths))
    return [{
        'source_id': d.source_id, 'source_code': sources[d.source_id].code,
        'label': sources[d.source_id].label, 'trust_tier': sources[d.source_id].trust_tier,
        'category': d.category, 'raw_path': d.raw_path, 'title': d.title, 'kind': d.kind,
        'aliases': d.aliases, 'content': d.raw_content, 'parsed_rows': d.parsed_rows_json,
        'intro': merge_engine._extract_rows_with_lines(d.raw_content)[0],
        'unstructured': d.unstructured,
    } for d in db.scalars(query)]


def _new_unit(ms, item):
    return MergeUnit(
        session_id=ms.id, team_id=ms.team_id, cluster_key=item['cluster_key'],
        category=item['category'], target_entry_id=item['target_entry_id'],
        target_path=item['target_path'], kind_hint=item['kind_hint'],
        bucket=item['bucket'], unit_stamp=item['unit_stamp'],
        evidence_pool_json=item['evidence_pool'], conflicts_json=item['conflicts'],
        candidates_json=item['candidates'], line_provenance_json=item['line_provenance'],
        deterministic_draft=item['deterministic_draft'], final_content=item['final_content'],
        ai_status=item['ai_status'], status=item['status'],
    )


@router.post('/{session_id}/index')
def run_index(session_id: str, request: Request, user=manager, db=session_dep):
    """Run Stage-1 deterministic clustering, union-only merge, conflict detection & 4-bucket classification."""
    team_id = current_team_id(request)
    ws = workspace_lock(db, team_id)
    ms = require_in_team(db, MergeSession, session_id, team_id)
    if ms.status == 'committed':
        raise HTTPException(409, '该会话已提交入审')
    ms.base_release_id = ws.latest_release
    ms.profile = ws.profile
    source_docs = _source_docs(db, ms)

    baseline = _baseline_docs(db, team_id, ms.base_release_id)
    try:
        built = merge_engine.build_merge_units(baseline, source_docs, ms.profile)
    except ValueError as exc:
        raise HTTPException(422, str(exc)) from exc

    db.execute(delete(MergeUnit).where(MergeUnit.session_id == ms.id))
    db.add_all(_new_unit(ms, item) for item in built)
    needs_ai = any(item['ai_status'] == 'pending' for item in built)
    ms.status = 'analyzing' if needs_ai else 'ready'
    ms.stats_json = {'total_units': len(built), 'buckets': dict(Counter(u['bucket'] for u in built))}
    ms.updated_at = now()
    audit(db, user, 'merge.index', ms.id, team_id=team_id, total_units=len(built), buckets=ms.stats_json['buckets'])
    return _session_view(db, ms)


@router.get('/{session_id}/units')
def list_units(
    session_id: str, request: Request,
    bucket: str = '', status: str = '', ai_status: str = '',
    user=manager, db=session_dep,
):
    team_id = current_team_id(request)
    ms = require_in_team(db, MergeSession, session_id, team_id)
    q = select(MergeUnit).where(MergeUnit.session_id == ms.id)
    if bucket:
        q = q.where(MergeUnit.bucket == bucket)
    if status:
        q = q.where(MergeUnit.status == status)
    if ai_status:
        q = q.where(MergeUnit.ai_status == ai_status)
    rows = db.scalars(q.order_by(MergeUnit.bucket, MergeUnit.target_path)).all()
    return {'session': _session_view(db, ms), 'items': [_unit_view(u, ms.profile) for u in rows]}


@router.post('/{session_id}/tasks/lease')
def lease_tasks(session_id: str, body: LeaseRequest, request: Request, user=manager, db=session_dep):
    """Lease pending AI merge units to an authenticated local Runner (agy / codex CLI or local API key)."""
    team_id = current_team_id(request)
    workspace_lock(db, team_id)
    ms = require_in_team(db, MergeSession, session_id, team_id)
    now_ts = int(time.time())
    candidates = db.scalars(select(MergeUnit).where(
        MergeUnit.session_id == ms.id,
        MergeUnit.bucket.in_(body.buckets),
        MergeUnit.status == 'open',
    ).order_by(MergeUnit.bucket, MergeUnit.target_path)).all()

    leased = []
    schema_rules = node_markdown.rules_for(ms.profile) if ms.profile in node_markdown.NODE_PROFILES else {}
    for unit in candidates:
        if len(leased) >= body.limit:
            break
        if unit.id in body.exclude_unit_ids or unit.ai_status == 'completed':
            continue
        if unit.ai_status == 'leased' and unit.ai_lease_expires > now_ts and unit.ai_lease_owner != body.runner_id:
            continue
        unit.ai_status = 'leased'
        unit.ai_lease_owner = body.runner_id
        unit.ai_lease_expires = now_ts + body.ttl_seconds
        leased.append({
            'unit_id': unit.id,
            'unit_stamp': unit.unit_stamp,
            'bucket': unit.bucket,
            'category': unit.category,
            'target_path': unit.target_path,
            'profile': ms.profile,
            'deterministic_draft': unit.deterministic_draft,
            'evidence_pool': unit.evidence_pool_json,
            'conflicts': unit.conflicts_json,
            'candidates': unit.candidates_json,
            'category_rules': (schema_rules.get('categories') or {}).get(unit.category, {}),
            'lease_expires': unit.ai_lease_expires,
        })
    return {'session_id': ms.id, 'profile': ms.profile, 'leased': leased}


@router.post('/{session_id}/units/{unit_id}/proposal')
def submit_proposal(session_id: str, unit_id: str, body: ProposalPayload, request: Request, user=manager, db=session_dep):
    """Zero-trust validation of Runner AI proposal before saving to the merge unit."""
    team_id = current_team_id(request)
    workspace_lock(db, team_id)
    ms = require_in_team(db, MergeSession, session_id, team_id)
    unit = require_in_team(db, MergeUnit, unit_id, team_id)
    if unit.session_id != ms.id:
        raise HTTPException(404, '合并单元不存在')
    if unit.unit_stamp != body.unit_stamp:
        raise HTTPException(409, '合并单元输入已变化，请重新拉取任务')
    if (unit.status in ('committed', 'skipped') or unit.ai_status == 'completed'
            or unit.ai_status == 'not_needed' and unit.ai_proposal_json.get('reviewed_by')):
        raise HTTPException(409, '该词条已处理，请刷新后查看')

    baseline_map = _baseline_docs(db, team_id, ms.base_release_id)
    base_content = baseline_map.get(unit.target_path, {}).get('content')
    view = _unit_view(unit, ms.profile)
    try:
        applied = merge_engine.apply_ai_proposal(view, body.proposal, ms.profile, baseline_content=base_content,
                                                  baseline_docs=baseline_map)
        if applied.get('entity_verdict') == 'distinct':
            paths = {s['raw_path'] for c in unit.candidates_json for s in c['sources']}
            parts = merge_engine.split_distinct(view, baseline_map, _source_docs(db, ms, paths), ms.profile)
            if parts:
                # The mixed draft must no longer be addressable or confirmable.
                db.delete(unit)
                db.flush()
                separated = [_new_unit(ms, part) for part in parts]
                for part in separated:
                    part.ai_status = 'completed'
                    part.ai_proposal_json = {'entity_decision': {'verdict': 'distinct'}, 'split_from': unit.id}
                    part.ai_provider_meta_json = body.provider_meta
                db.add_all(separated)
                db.flush()
                ms.updated_at = now()
                audit(db, user, 'merge.proposal', unit.id, team_id=team_id, session_id=ms.id,
                      split_into=[part.id for part in separated])
                return {'accepted': True, 'repairable_errors': [], 'unit': _unit_view(separated[0], ms.profile)}
    except ValueError as exc:
        raise HTTPException(422, str(exc)) from exc

    if applied['validation_errors']:
        unit.ai_status = 'failed'
        unit.status = 'open'
        unit.ai_proposal_json = {**body.proposal, 'reviewed_by': None, 'conflicts_checked': False,
                                 'unresolved_choices': []}
        unit.ai_provider_meta_json = body.provider_meta
        return {'accepted': False, 'repairable_errors': applied['validation_errors'],
                'unit': _unit_view(unit, ms.profile)}

    unit.target_path = applied['target_path']
    target = baseline_map.get(unit.target_path, {})
    unit.target_entry_id = target.get('entry_id')
    unit.kind_hint = target.get('kind') or unit.kind_hint
    unit.evidence_pool_json = applied.get('evidence_pool', unit.evidence_pool_json)
    unit.final_content = applied['rendered']
    unit.line_provenance_json = applied['line_provenance']
    unit.absorb_paths_json = applied['absorb_paths']
    unit.ai_proposal_json = {**body.proposal, 'unresolved_choices': applied['unresolved_choices'],
                             'reviewed_by': None, 'conflicts_checked': True}
    unit.ai_provider_meta_json = body.provider_meta
    unit.ai_status = 'completed'
    unit.status = 'open' if applied['unresolved_choices'] else 'ready'
    unit.conflicts_json = [*unit.conflicts_json, *(c for c in applied['unresolved_choices']
                                                   if c.get('kind') in ('entity', 'absorption'))]
    ms.updated_at = now()
    audit(db, user, 'merge.proposal', unit.id, team_id=team_id, session_id=ms.id,
          provider=body.provider_meta.get('engine', ''), unresolved=len(applied['unresolved_choices']))
    return {'accepted': True, 'repairable_errors': [], 'unit': _unit_view(unit, ms.profile)}


@router.patch('/{session_id}/units/{unit_id}/resolve')
def resolve_unit(session_id: str, unit_id: str, body: ResolveUnitPayload, request: Request, user=manager, db=session_dep):
    team_id = current_team_id(request)
    ws = workspace_lock(db, team_id)
    ms = require_in_team(db, MergeSession, session_id, team_id)
    unit = require_in_team(db, MergeUnit, unit_id, team_id)
    if unit.session_id != ms.id:
        raise HTTPException(404, '合并单元不存在')
    if unit.status == 'committed':
        raise HTTPException(409, '该合并单元已提交至审核队列')
    if body.action == 'split':
        if ms.base_release_id != ws.latest_release or ms.profile != ws.profile:
            raise HTTPException(409, '总库版本已变化，请重新索引后拆分')
        baseline = _baseline_docs(db, team_id, ms.base_release_id)
        paths = {s['raw_path'] for c in unit.candidates_json for s in c['sources']}
        try:
            parts = merge_engine.split_distinct(_unit_view(unit, ms.profile), baseline, _source_docs(db, ms, paths),
                                                ms.profile, split_titles=body.split_titles)
        except ValueError as exc:
            raise HTTPException(422, str(exc)) from exc
        separated = [_new_unit(ms, part) for part in parts]
        _check_merge_heads(db, team_id, separated, baseline)
        taken = {p.casefold() for p in db.scalars(select(MergeUnit.target_path).where(
            MergeUnit.session_id == ms.id, MergeUnit.id != unit.id))}
        if not separated or any(part.target_path.casefold() in taken for part in separated):
            raise HTTPException(409, '拆分标题与会话内其他条目重复或没有可提交的变化')
        db.delete(unit)
        db.flush()
        db.add_all(separated)
        db.flush()
        ms.updated_at = now()
        audit(db, user, 'merge.split', unit_id, team_id=team_id, session_id=ms.id,
              split_into=[part.id for part in separated], titles=body.split_titles)
        return {'units': [_unit_view(part, ms.profile) for part in separated]}
    if body.action == 'skip':
        unit.status = 'skipped'
    elif body.action == 'edit':
        if body.content is None or not body.content.strip():
            raise HTTPException(422, '正文不能为空')
        baseline_map = _baseline_docs(db, team_id, ms.base_release_id)
        _, errors = compat.validate(unit.target_path, body.content, ms.profile,
                                    baseline=baseline_map.get(unit.target_path, {}).get('content'))
        if errors:
            raise HTTPException(422, '；'.join(errors))
        unit.final_content = body.content
        if unit.ai_status == 'completed':
            unit.ai_proposal_json = {**unit.ai_proposal_json, 'reviewed_by': user.id}
        else:
            # An explicit edit supersedes a pending, in-flight or failed attempt.
            unit.ai_status = 'not_needed'
            unit.ai_lease_owner, unit.ai_lease_expires = '', 0
            unit.ai_proposal_json = {'reviewed_by': user.id}
        choices = unit.ai_proposal_json.get('unresolved_choices', [])
        if not unit.ai_proposal_json.get('conflicts_checked'):
            # Manual edits before model completion and older drafts have no
            # server-validated choice list. Retain their original sources.
            choices = [*choices, *unit.conflicts_json]
        try:
            unit.line_provenance_json = merge_engine.reviewed_provenance(
                body.content, unit.line_provenance_json, choices, category=unit.category, profile=ms.profile)
        except ValueError as exc:
            raise HTTPException(422, str(exc)) from exc
        unit.conflicts_json = [c for c in unit.conflicts_json if c.get('kind') not in ('entity', 'absorption')]
        unit.status = 'ready'
    else:
        if _needs_manual_review(unit):
            raise HTTPException(409, '请先查看并编辑词条，核对后再保存')
        baseline_map = _baseline_docs(db, team_id, ms.base_release_id)
        _, errors = compat.validate(unit.target_path, unit.final_content, ms.profile,
                                    baseline=baseline_map.get(unit.target_path, {}).get('content'))
        if errors:
            raise HTTPException(422, '内容尚未通过当前规则校验：' + '；'.join(errors))
        unit.status = 'ready'
    ms.updated_at = now()
    return _unit_view(unit, ms.profile)


def _check_merge_heads(db, team_id, units, baseline):
    """Under the workspace lock, check the entire batch before replacing any head."""
    entries = {e.path: e for e in db.scalars(select(Entry).where(Entry.team_id == team_id))}
    reserved = {p.casefold(): p for p in (*baseline, *entries)}
    touched = set()
    for unit in units:
        for path in dict.fromkeys([unit.target_path, *(unit.absorb_paths_json or [])]):
            key = path.casefold()
            if key in touched or reserved.get(key, path) != path:
                raise HTTPException(409, f'「{path}」与其他词条的路径冲突，请先核对')
            touched.add(key)
            entry, base = entries.get(path), baseline.get(path)
            if entry and entry.current_revision != entry.published_revision:
                raise HTTPException(409, f'「{path}」有未发布的修订，请先处理')
            if base and (not entry or entry.id != base['entry_id'] or entry.current_revision != base['revision_id']):
                raise HTTPException(409, f'「{path}」已改名或版本已变化，请先核对')
    return entries


@router.post('/{session_id}/commit')
def commit_session(session_id: str, body: CommitSessionPayload, request: Request, user=manager, db=session_dep):
    """Push ready merge units into the standard review queue as pending Revisions with full multi-source provenance."""
    team_id = current_team_id(request)
    ws = workspace_lock(db, team_id)
    ms = require_in_team(db, MergeSession, session_id, team_id)
    if ms.base_release_id != ws.latest_release or ms.profile != ws.profile:
        raise HTTPException(409, '总库正式版本已变化，请先重新执行一次确定性索引后再提交')
    q = select(MergeUnit).where(MergeUnit.session_id == ms.id, MergeUnit.status == 'ready')
    if body.unit_ids:
        q = q.where(MergeUnit.id.in_(body.unit_ids))
    units = db.scalars(q.order_by(MergeUnit.target_path)).all()
    if body.unit_ids and len(units) != len(body.unit_ids):
        raise HTTPException(409, '所选词条已变化或仍需确认，请刷新后重新选择')
    if not units:
        raise HTTPException(422, '没有可提交的已就绪合并单元')

    sources = {s.id: s for s in db.scalars(select(MergeSource).where(MergeSource.session_id == ms.id)).all()}
    baseline_map = _baseline_docs(db, team_id, ms.base_release_id)
    entries = _check_merge_heads(db, team_id, units, baseline_map)
    created_ids: list[str] = []
    approvals = []

    for unit in units:
        if _needs_manual_review(unit):
            raise HTTPException(409, f'请先查看并编辑「{unit.target_path}」，核对后再保存')
        if body.auto_approve and not _has_current_projection(unit, ws.profile):
            raise HTTPException(409, '旧草稿或离线预览不能自动通过，请先配置对应版本的原生引擎并重新索引')
        content = unit.final_content or unit.deterministic_draft
        _, errors = compat.validate(unit.target_path, content, ws.profile,
                                    baseline=baseline_map.get(unit.target_path, {}).get('content'))
        if errors:
            raise HTTPException(422, f'{unit.target_path} 校验未通过：' + '；'.join(errors))

        # Build human-readable source note & structured origin with full line provenance
        used_source_codes = sorted({
            unit.evidence_pool_json[eid]['source_code']
            for row in unit.line_provenance_json
            for eid in row.get('evidence_ids', [])
            if eid in unit.evidence_pool_json and unit.evidence_pool_json[eid]['source_code'] != 'B'
        })
        source_labels = [s.label for s in sources.values() if s.code in used_source_codes]
        source_text = f'多源汇总「{ms.name}」 · 来源：' + ('、'.join(source_labels) if source_labels else '汇总会话')

        # Hydrate line provenance with concrete source label + line + quote for QuickReview cards
        hydrated_prov = []
        for lp in unit.line_provenance_json:
            ev_details = [unit.evidence_pool_json[eid] for eid in lp.get('evidence_ids', []) if eid in unit.evidence_pool_json]
            hydrated_prov.append({
                'section': lp['section'],
                'body': lp['body'],
                'synthesis': lp.get('synthesis', 'direct'),
                'conflict_note': lp.get('conflict_note', ''),
                'evidence': [{
                    'source': e.get('label', e.get('source_code', '')),
                    'path': e.get('raw_path', ''),
                    'line': e.get('line', 0),
                    'quote': e.get('text', '')[:120],
                } for e in ev_details],
            })

        # Cross-entry absorption gets an atomic group_id so target update and absorbed deletions publish together
        absorbed_existing = [p for p in dict.fromkeys(unit.absorb_paths_json or []) if p in baseline_map and p != unit.target_path]
        if absorbed_existing:
            # Recheck edited drafts and proposals saved before absorption reconciliation existed.
            try:
                checked, choices = merge_engine.reconcile_absorptions(
                    unit.target_path, content, unit.absorb_paths_json, baseline_map, {}, [], profile=ws.profile)
            except ValueError as exc:
                raise HTTPException(422, str(exc)) from exc
            reviewed = {(c['section'], c['key']) for c in unit.ai_proposal_json.get('unresolved_choices', [])
                        if c.get('kind') == 'absorption'}
            if delta.changes(content, checked) or any((c['section'], c['key']) not in reviewed for c in choices):
                raise HTTPException(409, f'「{unit.target_path}」尚未保留旧词条的全部内容，请重新核对')
        group_id = uid() if absorbed_existing else None

        entry = entries.get(unit.target_path)
        if not entry:
            entry = Entry(team_id=team_id, path=unit.target_path)
            db.add(entry)
            db.flush()

        rev = new_revision(db, entry, content, user, source_text, operation='upsert',
                           group_id=group_id, kind_hint=unit.kind_hint)
        rev.origin = {
            'format': 'team-merge',
            'profile': ws.profile,
            'base': ms.base_release_id,
            'merge_session_id': ms.id,
            'merge_unit_id': unit.id,
            'bucket': unit.bucket,
            'ai_assisted': unit.ai_status == 'completed',
            'provider': unit.ai_provider_meta_json,
            'sources': [{'code': s.code, 'label': s.label, 'trust_tier': s.trust_tier}
                        for s in sources.values() if s.code in used_source_codes],
            'line_provenance': hydrated_prov,
        }
        unit.status = 'committed'
        unit.committed_revision_id = rev.id
        created_ids.append(rev.id)
        if body.auto_approve:
            approvals.append((rev, f'多源汇总「{ms.name}」直通通过'))

        for absorbed_path in absorbed_existing:
            old_entry = entries.get(absorbed_path)
            if old_entry:
                del_rev = new_revision(db, old_entry, '', user,
                                       f'已由多源汇总并入「{unit.target_path}」', operation='delete', group_id=group_id)
                del_rev.origin = {
                    'format': 'team-merge', 'profile': ws.profile, 'base': ms.base_release_id,
                    'merge_session_id': ms.id, 'merge_unit_id': unit.id,
                    'bucket': unit.bucket, 'ai_assisted': unit.ai_status == 'completed',
                    'merged_into': unit.target_path,
                }
                created_ids.append(del_rev.id)
                if body.auto_approve:
                    approvals.append((del_rev, f'多源汇总「{ms.name}」并入去重直通通过'))

    if approvals:
        approve_together(db, ws, approvals, user, require_native=ws.profile in node_markdown.MODERN)
    remaining = db.scalar(select(MergeUnit.id).where(
        MergeUnit.session_id == ms.id, MergeUnit.status.in_(['open', 'ready'])).limit(1))
    ms.status = 'partially_committed' if remaining else 'committed'
    ms.updated_at = now()
    audit(db, user, 'merge.commit', ms.id, team_id=team_id, revisions=created_ids, count=len(created_ids),
          auto_approve=body.auto_approve)
    return {'created': len(created_ids), 'approved': len(approvals), 'revision_ids': created_ids,
            'session_status': ms.status}
