"""Run with -I in a fresh temporary directory. No HTTP or team database."""
from contextlib import closing
import json
from pathlib import Path
import re
import secrets
import sys


PAYLOAD_FIELDS = {
    'subject': {'surface', 'intro', 'category', 'entry_type', 'updated_date', 'section_order',
                'native_names', 'reading'},
    'term': {'surface', 'zh', 'desc', 'label'},
    'note': {'text', 'label'},
}
ROW_FIELDS = {
    'nodes': {'handle', 'canonical_id', 'kind', 'payload'},
    'items': {'handle', 'node', 'field', 'value', 'canonical_item_id'},
    'memberships': {'parent', 'child', 'section', 'order_key', 'canonical_membership_id'},
    'links': {'source', 'target', 'rel'},
    'claim_summaries': {'node', 'field_path', 'value_hash', 'evidence_kinds', 'source_refs',
                        'confirmed_count', 'refuted_count', 'exposed_count', 'landed_count'},
}
LOCAL_PATH = re.compile(r'(?i)(?:file:/{2}|(?<![a-z])[a-z]:[\\/]|\\\\|(?:^|\s)/(?:home|Users|etc|tmp|var|root)/)')


class InvalidPush(ValueError):
    """Only these controlled messages cross the process boundary."""


def _text(value):
    if (not isinstance(value, str) or len(value.splitlines()) > 1 or '\n' in value or '\r' in value
            or '<!--' in value or '-->' in value or LOCAL_PATH.search(value)):
        raise InvalidPush('投稿内容中不能包含本机路径、注释或多行字段')


def _check_wire(bundle):
    from finesub.llm.knowledge.share import exchange

    if not isinstance(bundle, dict) or bundle.keys() - ROW_FIELDS.keys() - {'schema', 'base_rev', 'idempotency_key'}:
        raise InvalidPush('请仅提交官方结构化投稿包，不能携带本机映射、身份或附加正文')
    if (type(bundle.get('schema')) is not int or type(bundle.get('base_rev')) is not int
            or not 0 <= bundle['base_rev'] < 2**63 or not isinstance(bundle.get('idempotency_key'), str)
            or not re.fullmatch(r'[A-Za-z0-9_.-]{1,100}', bundle['idempotency_key'])):
        raise InvalidPush('投稿格式、基准修订号或提交标识无效')
    if exchange.validate_bundle(bundle):
        raise InvalidPush('投稿结构或引用不符合 FineSub 共享规范')
    for group, fields in ROW_FIELDS.items():
        for row in bundle.get(group, []):
            if row.keys() - fields:
                raise InvalidPush('投稿不能携带未声明字段')
            if any(k.startswith('canonical_') and v is not None for k, v in row.items()):
                raise InvalidPush('投稿不接受外部知识库标识')
            for key in ('parent', 'child', 'node', 'source', 'target'):
                if key in row and str(row[key]).startswith('c:'):
                    raise InvalidPush('投稿不能引用外部知识库节点')
            if group == 'nodes':
                payload = row['payload']
                if payload.keys() - PAYLOAD_FIELDS[row['kind']]:
                    raise InvalidPush('节点包含不能共享的字段')
                for key, value in payload.items():
                    if key in ('section_order', 'native_names'):
                        for text in value:
                            _text(text)
                    else:
                        _text(value)
                if row['kind'] == 'term' and any('|' in payload.get(k, '') for k in ('surface', 'zh')):
                    raise InvalidPush('术语原文和译名不能包含分隔符')
            elif group == 'items':
                _text(row.get('value'))
                if not row['value'].strip():
                    raise InvalidPush('投稿中的匹配词不能为空')
            elif group == 'memberships':
                _text(row.get('section'))
                if (not row['section'].strip() or type(row.get('order_key', 0)) is not int
                        or not -(2**63) <= row.get('order_key', 0) < 2**63):
                    raise InvalidPush('投稿的章节或排序无效')
            elif group == 'claim_summaries':
                if row.get('source_refs', []) != [] or row.get('evidence_kinds', []) != []:
                    raise InvalidPush('投稿只接受自述统计，不接收证据、个人记录或来源路径')


def _check_claims(bundle):
    from finesub.llm.knowledge.share import exchange

    # These counts are informational only. They are never converted to
    # evidence, endorsements or votes in the service or the team library.
    current = {(c['node'], c['field_path'], c['value_hash']) for c in exchange.bundle_claims(bundle)}
    for node in bundle['nodes']:
        for key, value in node['payload'].items():
            if isinstance(value, str) and value:
                current.add((node['handle'], 'payload.' + key, exchange.digest(value)))
    for claim in bundle['claim_summaries']:
        key = claim['node'], claim['field_path'], claim['value_hash']
        if key not in current:
            raise InvalidPush('投稿统计没有对应的当前字段，或统计重复')
        current.remove(key)


def _check_items_and_links(bundle, category):
    from finesub.llm.knowledge.base import _match_normalize
    from finesub.llm.knowledge.node.presets import preset_for_category

    kinds = {node['handle']: node['kind'] for node in bundle['nodes']}
    can_alias = preset_for_category(category).label_by_role('aliases') is not None
    items = set()
    for item in bundle['items']:
        owner, field = item['node'], item['field']
        # Misheard variants can belong to any node. An alias must also
        # survive the editable subject slot or a term's alias column.
        if field == 'aliases' and not (kinds[owner] == 'term' or kinds[owner] == 'subject' and can_alias):
            raise InvalidPush('投稿的别名只能属于支持别名的主体或术语')
        key = owner, field, _match_normalize(item['value'])
        if key in items or item['value'] != item['value'].strip():
            raise InvalidPush('投稿的匹配词重复或首尾含空格，无法唯一对应')
        items.add(key)
    links = set()
    for link in bundle['links']:
        source, rel, target = link['source'], link['rel'], link['target']
        # part_of requires two subjects. This protocol carries only one.
        if source == target or rel not in ('see_also', 'supersedes') or (source, rel, target) in links:
            raise InvalidPush('投稿中存在重复、自引用或不支持的节点关系')
        links.add((source, rel, target))


def _admit(raw):
    from finesub.llm.knowledge.node.proposals import COMMON_ENTRY_TYPES
    from finesub.llm.knowledge.share import exchange

    _check_wire(raw)
    bundle = exchange.sanitize_bundle(exchange.strip_local_maps(raw))
    # A removed control character can join two fragments into a local path.
    _check_wire(bundle)
    subjects = [n for n in bundle['nodes'] if n['kind'] == 'subject']
    if len(subjects) != 1:
        raise InvalidPush('每个投稿包必须且只能包含一个主体')
    subject = subjects[0]
    head = subject['payload']
    title, category = head['surface'], head['category']
    if (category not in ('common', 'streamer', 'style') or title.casefold() == 'index'
            or title.startswith('.') or '/' in title or '\\' in title or not head['intro'].strip()):
        raise InvalidPush('投稿主体的名称、分类或简介无效')
    kind = head.get('entry_type', '')
    if kind and (category != 'common' or kind not in COMMON_ENTRY_TYPES):
        raise InvalidPush('投稿的通用知识类型无效')
    # FineSub's renderer projects direct children only. Do not admit a graph
    # that could hide nodes below a line or cycle back to the subject.
    children = set()
    for edge in bundle['memberships']:
        if (edge['parent'] != subject['handle'] or edge['child'] == subject['handle']
                or edge['child'] in children):
            raise InvalidPush('投稿的正文节点必须直接且唯一地属于该主体')
        children.add(edge['child'])
    _check_items_and_links(bundle, category)
    _check_claims(bundle)
    return bundle, subject


def _check_projection(bundle, head, content, aliases):
    from finesub.llm.knowledge.node.edit import _derived_reading
    from finesub.llm.knowledge.node.importer import classify_line, storable_term_payload
    from finesub.llm.knowledge.node.presets import preset_for_category
    from native_probe import project_entry
    from share_receipt_probe import _signature

    view = project_entry(head['category'], content)
    if (view.get('error') or view['title'] != head['surface'] or view['intro'] != head['intro'].strip()
            or view['aliases'] != aliases or view['names'] != head.get('native_names', [])
            or _derived_reading(content) != head.get('reading', '')):
        raise InvalidPush('结构化投稿通过原生引擎回读后，主体、别名或读音不一致')
    # Publication matches each handle by its section and semantic payload.
    # Reject ambiguous rows even if their item handles or order keys differ.
    nodes = {n['handle']: n for n in bundle['nodes']}
    expected = {}
    values = {handle: [] for handle in nodes}
    for item in bundle['items']:
        if item['field'] == 'aliases':
            values[item['node']].append(item['value'])
    for edge in bundle['memberships']:
        child = nodes[edge['child']]
        key = edge['section'], _signature(child['kind'], child['payload'])
        if key in expected:
            raise InvalidPush('投稿中同一章节有重复的正文节点，无法唯一对应')
        expected[key] = values[edge['child']]
    preset = preset_for_category(head['category'])
    for row in view['rows']:
        if aliases and row['section'] == '档案' and row['label'] == '别名':
            continue
        kind, payload = classify_line(row['body'], preset.section(row['section']), preset=preset)
        terms = []
        if kind == 'term':
            payload, terms = storable_term_payload(payload)
        key = row['section'], _signature(kind, payload)
        if expected.pop(key, None) != terms:
            raise InvalidPush('投稿的正文或别名在原生回读后发生变化')
    if expected:
        raise InvalidPush('投稿中存在无法回读的节点')
    return view['match_keys']


def _project(store, txn, raw):
    from finesub.llm.knowledge.base import join_names
    from finesub.llm.knowledge.node.render import render_subject, subject_aliases
    from finesub.llm.knowledge.share.exchange import bundle_content_digest
    from finesub.llm.knowledge.share.server import _apply_bundle

    bundle, subject = _admit(raw)
    head, handle = subject['payload'], subject['handle']
    category = head['category']
    # The pinned server's own graph importer. No queue approval, external
    # evidence, maintainer override or persistent canonical IDs are created.
    assigned = _apply_bundle(store, txn, bundle)
    if len(set(assigned.values())) != len(bundle['nodes']) + len(bundle['items']):
        raise InvalidPush('原生导入未能定位全部投稿节点和匹配词')
    ident = assigned[handle]
    content = render_subject(store, ident, rev=txn.rev, mode='human', preview='partial')
    # A partial human projection omits the alias slot. Recover it from the
    # native items with FineSub's quoting rules, without empty guidance slots.
    aliases = subject_aliases(store, ident, txn.rev)
    if aliases:
        lines = content.splitlines()
        if '## 档案' not in lines:
            position = lines.index('## 元数据')
            lines[position:position] = ['## 档案', '']
        alias_line = '[别名] ' + join_names(aliases)
        lines.insert(lines.index('## 档案') + 1, '- ' + alias_line)
        content = '\n'.join(lines) + '\n'
    names = _check_projection(bundle, head, content, aliases)
    path = f'{category}/{head["surface"]}.md'
    matches = {(category == 'style', name) for name in names if name}
    return path, matches, {
        'content': content, 'kind': head.get('entry_type') or ('其他' if category == 'common' else ''),
        'bundle': bundle, 'subject_handle': handle, 'digest': bundle_content_digest(bundle),
    }


def project(bundles):
    from finesub.llm.knowledge.share.server import ShareService
    from finesub.text import t2s_converter

    if t2s_converter() is None:
        raise InvalidPush('服务端缺少 FineSub 所需的原生解析依赖')
    documents, paths, keys, names = {}, set(), set(), set()
    with closing(ShareService(Path.cwd() / 'preview', maintainer_token=secrets.token_urlsafe(32))) as service:
        with service.store.begin('import', note='结构化投稿隔离预演') as txn:
            for raw in bundles:
                path, matches, item = _project(service.store, txn, raw)
                key = item['bundle']['idempotency_key']
                if path.casefold() in paths or key in keys:
                    raise InvalidPush('同一批投稿不能重复使用词条名称或提交标识')
                if names.intersection(matches):
                    raise InvalidPush('同一批投稿中的主体名称、原名或别名重叠，请核对后再提交')
                names.update(matches)
                paths.add(path.casefold())
                keys.add(key)
                documents[path] = item
    return documents


if __name__ == '__main__':
    sys.path[:0] = [str(Path(__file__).resolve().parent), sys.argv[1]]
    try:
        report = {'documents': project(json.load(sys.stdin))}
    except InvalidPush as exc:
        report = {'error': str(exc)}
    except (ValueError, KeyError, TypeError, AttributeError, OverflowError, RecursionError):
        report = {'error': '结构化投稿的字段或原生节点格式不正确'}
    print(json.dumps(report, ensure_ascii=False, separators=(',', ':')))
