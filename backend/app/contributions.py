"""Stateless preview. Submit replays the same input against a locked workspace."""
from collections import Counter
import json
from typing import Literal

from fastapi import APIRouter, Depends, File, Form, HTTPException, Query, Request, UploadFile
from sqlalchemy import select

from . import compat, delta, materials, native, node_markdown, structured_push
from .db import DEFAULT_TEAM_ID, Decision, Entry, Release, Revision, uid
from .security import can_manage_team, current_team_id, current_user, db_session
from .services import audit, current_revisions, get_team, new_revision, require, require_in_team, workspace_lock

router = APIRouter(prefix='/api/contributions')


def published(db, release_id, team_id=DEFAULT_TEAM_ID):
    if not release_id:
        return {}
    release = require_in_team(db, Release, release_id, team_id)
    if release.status != 'ready':
        raise HTTPException(409, '只能选择已发布的版本')
    return {r.path: r for r in db.scalars(select(Revision).where(Revision.id.in_(list(release.snapshot.values()))))}


def read_files(upload, category, profile, baseline):
    name = compat.safe_path(upload.filename or '')
    raw = upload.file.read(compat.MAX_TOTAL + 1)
    if not name.lower().endswith(('.zip', '.md', '.jsonl')):
        raise ValueError('请选择 Markdown、rendered 导出 ZIP 或 JSONL 提案')
    if '/' not in name and name.lower().endswith('.md'):
        name = category + '/' + name
    files = compat.unpack(name, raw, contribution=True)
    return parse_sources(files, profile, baseline)


def read_rendered(uploads, paths_json):
    paths = json.loads(paths_json)
    if not isinstance(paths, list) or len(paths) != len(uploads) or len(uploads) > 900:
        raise ValueError('请重新选择 rendered 文件夹，超过 900 个文件请使用 ZIP')
    result, seen, total = [], set(), 0
    for path, upload in zip(paths, uploads):
        if not isinstance(path, str):
            raise ValueError('无效的导出文件名')
        path = compat.safe_path(path)
        parts = path.split('/')
        if (len(parts) != 3 or parts[0] != 'rendered' or parts[1] not in node_markdown.CATEGORIES
                or parts[2] != compat.safe_path(upload.filename or '') or parts[2].startswith('.')
                or not parts[2].endswith('.md') or path.casefold() in seen):
            raise ValueError('仅接受 rendered 分类目录内不重名的 Markdown 文件')
        seen.add(path.casefold())
        data = upload.file.read(compat.MAX_FILE + 1)
        total += len(data)
        if len(data) > compat.MAX_FILE or total > compat.MAX_TOTAL:
            raise ValueError('单个文件上限 2 MB，合计上限 30 MB')
        result.append((path, data))
    return result


def parse_sources(files, profile, baseline):
    declared = compat.check_profile(files, profile)
    files, notices = compat.select_sources(files)
    origin = {'format': 'rendered' if any('rendered' in p.split('/') for p, _ in files) else 'Markdown',
              'profile': declared}
    documents, kinds = {}, compat.index_types(files)
    for path, data in files:
        if data is None or not path.lower().endswith(('.md', '.jsonl')):
            continue
        text = compat.text_decode(data).replace('\r\n', '\n')
        if path.lower().endswith('.jsonl'):
            if len(files) != 1 or profile not in native.SOURCES:
                raise ValueError('请单独上传新版 JSONL 提案。旧提案仍可由管理员在导入批次中处理')
            report = native.verify(profile, {p: {'content': r.content, 'kind': r.kind}
                                            for p, r in baseline.items()}, proposals=text)
            documents = {p: '\n'.join(line for _, line in node_markdown.clean_lines(c)).strip() + '\n'
                         if c is not None else None for p, c in report['preview'].items()}
            kinds.update({p: value for p, value in report['kinds'].items() if p not in baseline})
            origin.update(format='FineSub JSONL', profile=profile, engine=report['engine'])
            break
        target = compat.knowledge_path(path)
        if target.startswith('translation/'):
            raise ValueError('历史纠错文件需由管理员通过导入批次处理')
        if target.endswith('/index.md'):
            continue
        if target in documents:
            raise ValueError('存在重复目标，请合并后再提交')
        if profile in node_markdown.NODE_PROFILES:
            # Human marks and guidance are private renderer metadata.
            text = '\n'.join(line for _, line in node_markdown.clean_lines(text)).strip() + '\n'
        documents[target] = text
    if not origin['profile']:
        notices.append('未发现版本声明。按团队规则预检，由管理员逐项核对，不能直接批量确认。')
    if not documents and origin['format'] != 'FineSub JSONL':
        raise ValueError('未发现可导入的正文。请使用 rendered 导出，不要上传数据库')
    return documents, kinds, origin, notices


def digest(*values):
    return compat.digest(json.dumps(values, ensure_ascii=False, sort_keys=True))


def plan(db, user, ws, base_id, baseline, documents, kinds, origin, source):
    team_id = ws.id
    current = {r.path: r for r in current_revisions(db, team_id)}
    active = baseline if ws.latest_release == base_id else published(db, ws.latest_release, team_id)
    reserved = {p.casefold(): p for p in {*active, *current}}
    items, duplicates = [], 0
    if len(documents) > compat.MAX_FILES:
        raise ValueError('一次最多提交 2000 个条目')
    # Both preview and submit parse uncommitted uploads. Keep their projections
    # request-local, including when the submission is rejected later.
    entries = (
        (path.split('/')[0], text) for path, content in documents.items() if content is not None
        for text in (content, getattr(baseline.get(path), 'content', ''), getattr(current.get(path), 'content', '')))
    projections = native.project(ws.profile, entries, use_cache=False)
    for path, content in documents.items():
        path = compat.safe_path(path)
        category = path.split('/')[0]
        old, head, live = baseline.get(path), current.get(path), active.get(path)
        deleted = content is None
        kind = kinds.get(path) or (old.kind if old else '')
        errors, warnings = [], []
        if deleted:
            if not old:
                raise ValueError('不能删除不存在的条目')
            rows = [{'section': '删除整个条目', 'before': old.content, 'after': '', 'kind': 'document'}]
        else:
            warnings, errors = compat.validate(path, content, ws.profile,
                                               baseline=old.content if old else None)
            declared = compat.metadata(path, content)['kind']
            if origin['format'] == structured_push.FORMAT:
                kind = kinds[path]
                if declared and declared != kind:
                    errors.append('正文类型与结构化投稿的类型不一致')
            else:
                kind = declared or kind
            if len(kind) > 80:
                errors.append('类型过长')
            if ws.profile in native.SOURCES and kind and kind not in ('动画', '其他', '社区', '游戏') and path.startswith('common/'):
                errors.append('新版通用类型仅支持动画、游戏、社区或其他')
            issue = projections.get((category, content), {}).get('error')
            if issue and not errors:
                errors.append(issue)
            rows = delta.changes(old.content if old else '', content, category, projections)
            if old and old.kind != kind:
                rows.append({'section': '索引类型', 'before': old.kind, 'after': kind, 'kind': 'document'})
            if old and not rows and not errors:
                if origin['format'] == structured_push.FORMAT:
                    # A matching title and text alone cannot establish ownership
                    # of the published graph. Have this source reviewed as well.
                    warnings.append('正文与已发布版本一致，仍需核对本次投稿来源后才能关联本机词条')
                    rows.append({'section': '核对投稿来源', 'before': old.content, 'after': content, 'kind': 'document'})
                else:
                    duplicates += 1
                    continue
            if not rows and not errors:
                errors.append('无有效正文')
        same_source = (head and origin.get('external') and head.origin.get('external')
                       and materials.source_identity(head.origin.get('url')) == materials.source_identity(origin.get('url'))
                       and all(head.origin.get(k) == origin.get(k) for k in ('level', 'attribution', 'note')))
        if head and (head.status in ('pending', 'approved') or same_source) and not errors:
            same = (head.operation == 'delete') if deleted else (
                head.operation != 'delete' and head.kind == kind and not delta.changes(head.content, content, category, projections))
            if (same and origin['format'] != structured_push.FORMAT
                    and head.id != getattr(live, 'id', None) and getattr(old, 'id', None) == getattr(live, 'id', None)):
                duplicates += 1
                continue
        if getattr(old, 'id', None) != getattr(live, 'id', None):
            errors.append('基准版本已过期，该条目有其他发布变更，请合并最新版本')
        if head and head.id != getattr(live, 'id', None):
            published_delete = head.operation == 'delete' and db.get(Entry, head.entry_id).published_revision == head.id
            if not published_delete and (head.group_id or head.status == 'approved' or head.author_id != user.id):
                errors.append('存在未合并的修订或关联提案，请联系管理员处理')
            elif not published_delete:
                warnings.append('将替换你的上一份提案，旧票保留在历史修订中')
        if live and (not head or head.entry_id != live.entry_id):
            errors.append('条目已改名或回退，需管理员核对')
        if reserved.get(path.casefold(), path) != path:
            errors.append('目标路径大小写冲突')
        reserved[path.casefold()] = path
        stamp = digest(user.id, ws.profile, ws.latest_release, base_id, path, getattr(head, 'id', None),
                       content, kind, origin, source)
        items.append({'path': path, 'stamp': stamp, 'action': 'deleted' if deleted else 'changed' if old else 'new',
                      'rows': rows, 'warnings': warnings, 'errors': errors, 'kind': kind, 'head': head})
    return items, duplicates


def commit(db, user, items, selected, documents, origin, source, base_id, team_id=DEFAULT_TEAM_ID, *, pushes=None):
    chosen = [i for i in items if i['stamp'] in selected]
    if not chosen or len(chosen) != len(selected) or any(i['errors'] for i in chosen):
        raise HTTPException(409, '预览已变化或选择无效，请重新预览')
    group = None
    if origin['format'] == 'FineSub JSONL' and len(items) > 1:
        if len(chosen) != len(items):
            raise HTTPException(409, '跨条目提案须整组提交并逐项审核')
        group = uid()
    ids, records = [], []
    for item in chosen:
        path, head = item['path'], item['head']
        if head:
            entry = require_in_team(db, Entry, head.entry_id, team_id)
        else:
            entry = Entry(team_id=team_id, path=path)
            db.add(entry)
            db.flush()
        revision = new_revision(db, entry, documents[path] or '', user, source, operation=(
            'delete' if item['action'] == 'deleted' else 'upsert'), group_id=group, kind_hint=item['kind'])
        revision.origin = {**origin, 'base': base_id}
        if pushes is not None:
            row = structured_push.save(db, revision, item, pushes[path])
            records.append(structured_push.descriptor(row))
        ids.append(revision.id)
    audit(db, user, 'contribution.submit', ids[0], team_id=team_id, revisions=ids, base=base_id, format=origin['format'])
    return {'created': len(ids), 'ids': ids, **({'pushes': records} if records else {})}


def can_seed(db, user, ws, file, origin, items):
    """A baseline is a complete, previously published team package, never a raw import."""
    return bool(can_manage_team(db, user, ws.id) and not ws.latest_release and file and
                (file.filename or '').lower().endswith('.zip') and native.configured(ws.profile) and
                origin.get('profile') == ws.profile and origin['format'] == 'Markdown' and items and
                not any(i['warnings'] or i['errors'] or i['action'] != 'new' for i in items) and
                not db.scalar(select(Entry.id).where(Entry.team_id == ws.id).limit(1)) and
                not db.scalar(select(Release.id).where(Release.team_id == ws.id).limit(1)))


def seed(db, user, ws, file, origin, items, selected, source, expected):
    if not source.strip():
        raise HTTPException(422, '请填写历史版本的出处')
    if not can_seed(db, user, ws, file, origin, items) or {i['stamp'] for i in items} != set(selected):
        raise HTTPException(409, '只能在空库一次接入核对过的完整正式版本，请重新预览')
    file.file.seek(0)
    raw = file.file.read(compat.MAX_TOTAL + 1)
    checksum = compat.digest(raw)
    if checksum != expected.lower():
        raise HTTPException(422, '与历史发布记录的 SHA-256 不同，未接入')
    try:
        records = compat.package_records(raw, ws.profile)
        if set(records) != {i['path'] for i in items}:
            raise ValueError('并非完整的团队包')
        # Only a zero-warning round-trip may skip the normal pending queue.
        verified = native.verify(ws.profile, records)
        if verified['style_migrations']:
            raise ValueError('有待处理的风格迁移，请先在原生引擎中处理')
    except ValueError as exc:
        raise HTTPException(422, str(exc)) from exc
    origin = {**origin, 'baseline_sha256': checksum}
    documents = {p: record['content'] for p, record in records.items()}
    result = commit(db, user, items, selected, documents, origin, source, None, team_id=ws.id)
    for rid in result['ids']:
        revision = require_in_team(db, Revision, rid, ws.id)
        revision.status = 'approved'
        db.add(Decision(revision_id=rid, author_id=user.id, status='approved',
                        reason='管理员已核对完整历史正式包及其独立校验值'))
    audit(db, user, 'contribution.baseline', result['ids'][0], team_id=ws.id, sha256=checksum,
          verification=verified, count=result['created'])
    return {**result, 'baseline': True}


@router.get('/receipts')
def receipts(request: Request, page: int = Query(1, ge=1, le=1_000_000),
             user=Depends(current_user, scope='function'), db=Depends(db_session, scope='function')):
    return structured_push.list_receipts(db, current_team_id(request), user.id, page)


@router.get('/receipts/{push_id}')
def receipt(push_id: str, request: Request, user=Depends(current_user, scope='function'),
            db=Depends(db_session, scope='function')):
    return structured_push.get_receipt(db, current_team_id(request), user.id, push_id)


@router.post('/{action}')
def contribute(action: Literal['preview', 'submit', 'baseline'], request: Request, base: str = Form('', max_length=32),
               category: Literal['common', 'streamer', 'style'] = Form('common'),
               trusted_sha256: str = Form('', max_length=64),
               selection_json: str = Form('', max_length=160000),
               folder: list[UploadFile] = File(default=[]), relative_json: str = Form('', max_length=500000),
               file: UploadFile | None = File(None), source: str = Form('', max_length=500),
               material: str = Form('', max_length=32), facts: list[int] = Form(default=[]),
               title: str = Form('', max_length=100),
               selected: list[str] = Form(default=[]), delete_path: str = Form('', max_length=450),
               user=Depends(current_user, scope='function'), db=Depends(db_session, scope='function')):
    team_id = current_team_id(request)
    if action == 'baseline' and not can_manage_team(db, user, team_id):
        raise HTTPException(403, '只有管理员可以接入历史版本')
    ws = workspace_lock(db, team_id) if action != 'preview' else get_team(db, team_id)
    base_id = base or None
    is_push = file is not None and (file.filename or '').lower().endswith('.finesub.json')
    if ws.latest_release and not base_id and not is_push:
        raise HTTPException(409, '请选择已发布的基准版本后重新预览')
    baseline = published(db, base_id, team_id)
    pushes = None
    previous = {}
    try:
        if selection_json:
            # One field also works above Starlette's 1000-part form limit.
            values = json.loads(selection_json)
            if (selected or not isinstance(values, list) or len(values) > compat.MAX_FILES or
                    not all(isinstance(v, str) and len(v) == 64 for v in values)):
                raise ValueError('无效的预览选择')
            selected = values
        if sum(map(bool, (file, folder, material, delete_path))) != 1:
            raise ValueError('请选择一种提交方式')
        if is_push:
            if action == 'baseline':
                raise HTTPException(409, '结构化投稿须经审核，不能用作历史正式包')
            pushes = structured_push.read(file, ws.profile)
            previous = structured_push.existing(db, ws, user, pushes)
            if action == 'submit' and selected:
                retried = [r for r in previous.values() if r.stamp in selected and r.source == source
                           and r.base_release_id == base_id]
                if len(retried) == len(selected):
                    return {'created': 0, 'ids': [r.revision_id for r in retried],
                            'pushes': [structured_push.descriptor(r) for r in retried], 'replayed': True}
            if base_id != ws.latest_release:
                raise HTTPException(409, '团队知识库已更新，请基于最新发布版本重新预览')
            documents = {p: v['content'] for p, v in pushes.items() if p not in previous}
            kinds = {p: v['kind'] for p, v in pushes.items()}
            origin, notices = {'format': structured_push.FORMAT, 'profile': ws.profile}, []
            if previous:
                notices.append(f'已跳过 {len(previous)} 项提交过的记录，可在「发布回执」中查看')
        elif material:
            documents, kinds, origin, notices, evidence = materials.material_documents(
                db, user, material, facts, title, baseline, ws.profile, team_id=team_id)
            origin['note'] = source
            source = evidence + ('\n说明 · ' + source if source else '')
        elif folder:
            documents, kinds, origin, notices = parse_sources(read_rendered(folder, relative_json), ws.profile, baseline)
        elif delete_path:
            documents, kinds, origin, notices = {delete_path: None}, {}, {'format': '删除提案'}, []
        else:
            documents, kinds, origin, notices = read_files(file, category, ws.profile, baseline)
        items, duplicates = plan(db, user, ws, base_id, baseline, documents, kinds, origin, source)
        if pushes is not None:
            duplicates += len(previous)
            for item in items:
                push = pushes[item['path']]
                if action == 'preview':
                    item['push_summary'] = structured_push.review_summary(push['summary'], push['bundle'])
                item['stamp'] = digest(item['stamp'], team_id, push['bundle']['idempotency_key'], push['digest'])
    except (ValueError, TypeError, RecursionError) as exc:
        raise HTTPException(422, str(exc)[:500]) from exc
    if action == 'baseline':
        return seed(db, user, ws, file, origin, items, selected, source, trusted_sha256)
    if action == 'preview':
        return {'can_seed': can_seed(db, user, ws, file, origin, items),
                'items': [{k: v for k, v in i.items() if k != 'head'} for i in items],
                'duplicates': duplicates, 'notices': notices[:10], 'origin': origin,
                'evidence': source if material else '',
                'profile': ws.profile, 'base': base_id, 'summary': Counter(i['action'] for i in items)}
    return commit(db, user, items, set(selected), documents, origin, source, base_id, team_id=team_id, pushes=pushes)
