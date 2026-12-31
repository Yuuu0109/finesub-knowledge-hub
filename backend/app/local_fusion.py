"""Desktop adapter for the cloud merge engine. No service, database or model access."""
from pathlib import PurePosixPath

from . import compat, merge_engine as engine, native, node_markdown


PROFILE = 'finesub-0.9.0'
CHECK_IDENTITY = '请核对是否为同一词条'
DIFFERENT_NAME = '词条名称或类型不同'


def bind_local_engine():
    """Only called in the isolated Nonoka worker after loading its trusted FineSub."""
    from .native_probe import project_entry

    def project_only(profile, payload, *, src=None, target=None, parent_store=None):
        if (profile != PROFILE or src is not None or target is not None or parent_store is not None
                or set(payload) != {'entries'}):
            raise ValueError('本地合并只允许解析当前引擎的词条')
        return {'projections': [project_entry(*entry) for entry in payload['entries']]}

    # Keep native.project's deduplication and source-line correction. This
    # process already runs in the isolated runtime, with no second Python CLI.
    native.configured = lambda profile: profile == PROFILE
    native._invoke = project_only


def _index(documents):
    indexed = {}
    for doc in documents:
        path = doc['path']
        category, _, name = path.partition('/')
        body = doc['body'].replace('\r\n', '\n')
        if (compat.safe_path(path) != path or category not in node_markdown.CATEGORIES or '/' in name
                or name.startswith('.') or not name.endswith('.md') or name.casefold() == 'index.md'
                or '\0' in body or body.partition('\n')[0].strip() != '# ' + name[:-3]):
            raise ValueError(f'词条标题与文件名不一致或内容无效：{path}')
        key = path.casefold()
        if key in indexed:
            raise ValueError(f'同一知识库内出现重名词条：{path}')
        indexed[key] = {'path': path, 'body': body, 'kind': doc.get('kind') or ''}
    return indexed


def _source(doc):
    path, body = doc['path'], doc['body']
    category = path.split('/')[0]
    intro, rows = engine._extract_rows_with_lines(body, category=category)
    return {
        'source_id': 'incoming', 'source_code': 'S1', 'label': '导入库',
        'raw_path': path, 'title': PurePosixPath(path).stem, 'category': category,
        'content': body, 'kind': doc['kind'], 'aliases': compat.metadata(path, body)['aliases'],
        'intro': intro, 'parsed_rows': rows,
    }


def _supported(doc, projections):
    path, body = doc['path'], doc['body']
    category = path.split('/')[0]
    if compat.validate(path, body, PROFILE)[1]:
        return False
    if projections:
        return not projections[category, body].get('error')
    if '重分类理由' in body and any(s['name'] == '元数据' for s in node_markdown.sections(body)):
        return False
    # The fallback scanner does not understand native homonyms or quoting.
    # Re-rendering a repeated source term can otherwise drop the second meaning.
    seen = set()
    for row in engine._extract_rows_with_lines(body, category=category)[1]:
        if row['kind'] != 'term':
            continue
        key = engine._row_key(row)
        aliases = engine._term_parts(row['body'])[2]
        if key in seen or any(char in aliases for char in '/／,，;；「」'):
            return False
        seen.add(key)
    return True


def _entries(documents):
    return ((doc['path'].split('/')[0], doc['body']) for doc in documents)


def _name_owners(documents, projections):
    """Mirror FineSub's shared common/streamer namespace and separate styles."""
    owners = {}
    for doc in documents:
        path, body = doc['path'], doc['body']
        category = path.split('/')[0]
        title = PurePosixPath(path).stem
        view = projections.get((category, body), {})
        tokens = [view.get('title_key') or engine.exact_key(title)]
        if category != 'style':
            if view:
                tokens.extend(view.get('match_keys', []))
            else:
                aliases = compat.metadata(path, body)['aliases']
                if not any(char in aliases for char in '「」'):
                    tokens.extend(engine.exact_key(alias) for alias in aliases.split('、'))
        for token in tokens:
            if token:
                owners.setdefault((category == 'style', token), set()).add(path)
    return owners


def _warnings(original, documents, projections, conflicts):
    # A ZIP can preserve separate entries even when a native write would fail.
    # Report only newly introduced collisions, never pre-existing homonyms.
    if projections:
        projections.update(native.project(PROFILE, (e for e in _entries(documents) if e not in projections)))
    before = _name_owners(original, projections)
    warnings = []
    for token, paths in _name_owners(documents, projections).items():
        new = paths - before.get(token, set())
        if len(paths) < 2 or not new:
            continue
        path = min(new)
        other = min(paths - {path})
        message = f'{path} 与 {other} 名称或别名重复，写入 Nonoka X 前请先改名或调整别名。'
        if message not in warnings:
            warnings.append(message)
        if len(warnings) == 3:
            return warnings
    for path, item in conflicts.items():
        if item['reason'] in (CHECK_IDENTITY, DIFFERENT_NAME):
            warnings.append(f'{path} 可能对应不同词条。如需同时保留，请先在来源库改名。')
        if len(warnings) == 3:
            break
    return warnings


def _by_path(baseline, sources):
    # Distinct paths can share a fuzzy name, alias or even a normalized title.
    # A desktop choice can replace one path only. Rebuild those clusters from
    # their original sources so their evidence and drafts remain independent.
    keys = {engine.exact_key(path) for path in baseline}
    units = engine.build_merge_units(baseline, sources, PROFILE, exact_only=len(keys) != len(baseline))
    for unit in units:
        if any(s['raw_path'] != unit['target_path'] for c in unit['candidates'] for s in c['sources']):
            yield from engine.split_distinct(unit, baseline, sources, PROFILE)
        else:
            yield unit


def _task(unit):
    return {
        'unit_id': unit['cluster_key'], 'profile': PROFILE,
        'category_rules': node_markdown.rules_for(PROFILE)['categories'][unit['category']],
        **{k: unit[k] for k in ('unit_stamp', 'bucket', 'category', 'target_path', 'deterministic_draft',
                                'evidence_pool', 'conflicts', 'candidates')},
    }


def _resolve(unit, conflict, proposal, baseline, kind):
    path = unit['target_path']
    if unit['bucket'] != 'field_conflict' or any(
            c['section'] == '档案' and c['key'] in ('本名', '类型') for c in unit['conflicts']):
        conflict['reason'] = CHECK_IDENTITY
        return None

    conflict['task'] = _task(unit)
    conflict['reason'] = '请核对有分歧的内容'
    draft = unit['deterministic_draft']
    if not any(c['kind'] == 'validation' for c in unit['conflicts']):
        conflict['suggested'] = {'path': path, 'body': draft, 'kind': kind}
    if proposal is None:
        return None
    try:
        applied = engine.apply_ai_proposal(unit, proposal, PROFILE, baseline[path]['content'],
                                           baseline_docs=baseline)
    except (TypeError, ValueError):
        conflict['reason'] = '模型建议未通过校验'
        return None
    if applied.get('entity_verdict') in ('distinct', 'uncertain'):
        conflict.pop('suggested', None)
        conflict['reason'] = CHECK_IDENTITY
    elif applied['validation_errors'] or applied['target_path'] != path or applied['absorb_paths']:
        conflict['reason'] = '模型建议未通过校验或涉及改名、合并其他词条'
    else:
        result = {'path': path, 'body': applied['rendered'], 'kind': kind}
        if not applied['unresolved_choices']:
            return result
        conflict['suggested'] = result
        conflict['reason'] = '模型建议仍有待核对的内容'
    return None


def plan(base, incoming, proposals=None):
    """Plan two local projections, retaining each unresolved baseline in place.

    Model responses are proposals keyed by the original path. Rebuild the same
    evidence from the original inputs on every pass, never trust a client draft.
    """
    documents = _index(base)
    incoming = _index(incoming)
    original = list(documents.values())
    baseline, sources, conflicts = {}, [], {}
    added = merged = model_resolved = 0
    # Preflight old entries that may fail native parsing before passing an
    # entire batch to the shared index. An unrelated legacy item stays usable.
    projections = native.project(PROFILE, _entries([*original, *incoming.values()]))
    for key, doc in incoming.items():
        old = documents.get(key)
        path = doc['path']
        if not old:
            documents[key] = doc
            added += 1
            sources.append(doc)
            continue
        if old['path'] != path or len({old['kind'], doc['kind']} - {'', '其他'}) > 1:
            conflicts[old['path']] = {'base': old, 'incoming': doc, 'reason': DIFFERENT_NAME}
            continue
        if old['body'].strip() == doc['body'].strip() and old['kind'] == doc['kind']:
            continue

        # Keep new and legacy documents verbatim. Never re-render an unsupported
        # historical representation as modern notes or silently omit its rows.
        if not _supported(doc, projections) or not _supported(old, projections):
            conflicts[path] = {'base': old, 'incoming': doc, 'reason': '原文格式需要人工核对'}
            continue
        baseline[path] = {'content': old['body'], 'kind': old['kind']}
        sources.append(doc)

    built = _by_path(baseline, [_source(doc) for doc in sources]) if baseline else ()
    units = {unit['target_path']: unit for unit in built}
    for path in baseline:
        unit = units.get(path)
        key = path.casefold()
        old, doc = documents[key], incoming[key]
        kind = old['kind'] if old['kind'] not in ('', '其他') else doc['kind'] or old['kind']
        if not unit or unit['status'] == 'ready':
            # Unchanged bodies are omitted by build_merge_units. A more
            # specific type from the category index still carries information.
            if not unit and kind == old['kind']:
                continue
            documents[key] = {'path': path, 'body': unit['final_content'] if unit else old['body'], 'kind': kind}
            merged += 1
        else:
            conflict = {'base': old, 'incoming': doc}
            resolved = _resolve(unit, conflict, (proposals or {}).get(path), baseline, kind)
            if resolved:
                documents[key] = resolved
                model_resolved += 1
            else:
                conflicts[path] = conflict

    return {
        'documents': list(documents.values()), 'conflicts': conflicts, 'added': added,
        'warnings': _warnings(original, documents.values(), projections, conflicts),
        'identical': len(incoming) - added - merged - model_resolved - len(conflicts),
        'merged': merged, 'modelResolved': model_resolved,
    }
