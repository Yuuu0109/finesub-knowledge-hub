"""Run the pinned FineSub service on two server-owned, isolated database copies."""
from contextlib import closing
import hashlib
import json
from pathlib import Path
import secrets
import sqlite3
import sys
import uuid

INTERNAL_LINKS = {'see_also', 'supersedes'}


class ReceiptError(ValueError):
    """Only controlled errors may appear on the publication status page."""


def _payload(kind, data):
    from finesub.llm.knowledge.node.model import NON_SEMANTIC_PAYLOAD_KEYS

    # Same empty fields and formatting-only fields that FineSub excludes
    # from its claims. Common entries default to 其他 in the native editor.
    result = {k: v for k, v in data.items() if k not in NON_SEMANTIC_PAYLOAD_KEYS and v not in ('', [], None)}
    if kind == 'subject' and result.get('category') == 'common':
        result.setdefault('entry_type', '其他')
    return result


def _signature(kind, payload):
    return kind, json.dumps(_payload(kind, payload), ensure_ascii=False, sort_keys=True)


def _published_nodes(store, subject, bundle):
    """Use the exact approved graph, never a contributor ID or fuzzy name."""
    nodes = {n['handle']: n for n in bundle['nodes']}
    head, = [n for n in nodes.values() if n['kind'] == 'subject']
    if not subject or _signature(subject.kind, subject.payload) != _signature('subject', head['payload']):
        raise ReceiptError('正式知识库中的主体与原始投稿不一致，未签发共享回执')
    matched = {head['handle']: subject.local_id}
    children = {}
    for edge in store.children(subject.local_id):
        child = store.node(edge.child_id)
        if child:
            key = edge.section, _signature(child.kind, child.payload)
            children[key] = child.local_id if key not in children and len(store.parents(child.local_id)) == 1 else None
    for edge in bundle['memberships']:
        node = nodes[edge['child']]
        key = edge['section'], _signature(node['kind'], node['payload'])
        # A second occurrence in either graph is ambiguous even if a
        # renderer happened to put the two identical lines in the same order.
        ident = children.pop(key, None)
        if edge['parent'] != head['handle'] or not ident:
            raise ReceiptError('投稿中的正文节点在正式知识库中已变化或无法唯一匹配，未签发共享回执')
        matched[edge['child']] = ident
    if matched.keys() != nodes.keys():
        raise ReceiptError('投稿中的节点没有全部进入发布版本')
    return matched


def _supplement(published, bundle, local, changes):
    """Add the approved graph details that FineSub's Markdown editor cannot express."""
    from finesub.llm.knowledge.base import _match_normalize

    missing_items, missing_links = set(), set()
    for item in bundle['items']:
        if item['field'] != 'misheard':
            continue
        owner, value = local[item['node']], item['value']
        matching = [i for i in published.items_of(owner) if i.field == 'misheard'
                    and _match_normalize(i.value) == _match_normalize(value)]
        if not matching:
            missing_items.add((owner, value))
        elif len(matching) != 1 or matching[0].value != value:
            raise ReceiptError('已有误听词与本次投稿的写法冲突，请核对后重新提交')
    for link in bundle['links']:
        src, rel, dst = local[link['source']], link['rel'], local[link['target']]
        if rel not in INTERNAL_LINKS or src == dst:
            raise ReceiptError('投稿的内部关系无法安全写入')
        if not any(edge.rel == rel and edge.target_id == dst for edge in published.links_from(src)):
            missing_links.add((src, rel, dst))
    if not missing_items and not missing_links:
        return
    with published.begin('import', base_rev=published.current_rev(), note='合并审核通过的结构化知识') as txn:
        for owner, value in sorted(missing_items):
            # ShareService and native pull default to exact matching for a
            # new item. Never alter existing match flags or book evidence.
            txn.create_item(uuid.uuid4().hex, owner, 'misheard', value, fuzzy_enabled=False)
        for src, rel, dst in sorted(missing_links):
            txn.create_link(uuid.uuid4().hex, src, rel, dst)
    for owner, value in missing_items:
        if not any(i.field == 'misheard' and i.value == value and not i.fuzzy_enabled
                   for i in published.items_of(owner)):
            raise ReceiptError('误听词原生回读校验失败')
    for src, rel, dst in missing_links:
        if not any(edge.rel == rel and edge.target_id == dst for edge in published.links_from(src)):
            raise ReceiptError('内部关系原生回读校验失败')
    changes['misheard'] += len(missing_items)
    changes['links'] += len(missing_links)


def _confirmed_items(published, service, bundle, local, assigned):
    # FineSub deduplicates by normalized spelling. A different exact value
    # must not yield a positive receipt even when the server folds the alias.
    def matches(store, ident, row):
        return [i.item_id for i in store.items_of(ident)
                if i.field == row['field'] and i.value == row['value']]

    items = {}
    for row in bundle['items']:
        handle, owner = row['handle'], row['node']
        if (len(matches(published, local[owner], row)) == 1
                and matches(service.store, assigned[owner], row) == [assigned[handle]]):
            items[handle] = assigned[handle]
    return items


def _anchor_key(subject, local_id, node):
    # The native editor can reuse a row's local ID for a different statement.
    # Retain old assignments as well so a later restoration gets its original
    # ID. Never key across subjects or use IDs asserted by a contributor.
    identity = subject.local_id, subject.payload['category'], subject.payload['surface']
    value = None if node['kind'] == 'subject' else _signature(node['kind'], node['payload'])
    key = json.dumps((identity, local_id, value), ensure_ascii=False, separators=(',', ':'))
    return hashlib.sha256(key.encode()).hexdigest()


def _approve(service, token, published, subject, anchors, entry, override, changes):
    from finesub.llm.knowledge.share.exchange import threshold_report, unsatisfied_claims

    bundle = entry['bundle']
    local = _published_nodes(published, subject, bundle)
    for node in bundle['nodes']:
        if node.get('canonical_id'):
            raise ReceiptError('结构化投稿不能自行指定共享身份')
        anchor = anchors.get(_anchor_key(subject, local[node['handle']], node))
        if not anchor:
            continue
        prior = service.store.node(anchor)
        if not prior or prior.kind != node['kind'] or prior.canonical_id != anchor:
            raise ReceiptError('已确认的共享身份与团队共享库不一致')
        if prior.kind == 'subject':
            # New facts and a reviewed intro edit do not change the owner.
            same = all(prior.payload.get(k) == node['payload'].get(k) for k in ('category', 'surface'))
        else:
            same = _signature(prior.kind, prior.payload) == _signature(node['kind'], node['payload'])
        if same:
            node['canonical_id'] = anchor
    contributor = service.adopt_contributor(entry['author'])
    queue = service.push_as(contributor, bundle)
    if queue['status'] != 'pending' or queue['duplicate']:
        raise ReceiptError('本次投稿已处理，不能重复分配共享身份')
    qid = queue['queue_id']
    lease, = service.lease(token, queue_id=qid)['items']
    if not override and unsatisfied_claims(threshold_report(lease['bundle'])):
        raise ReceiptError('结构化投稿未达到 FineSub 证据门槛。管理员核对后可在发布说明单独填写一行“共享例外：具体理由”')
    verdict = service.verdict(token, queue_id=qid, lease_token=lease['lease_token'],
                              expected_version=lease['verdict_version'], verdict='approve',
                              reason='Hub 正式发布', override=override)
    status = service.push_status(qid, maintainer=token)
    assigned = status['assigned']
    if status['status'] != 'approved' or assigned != verdict['assigned']:
        raise ReceiptError('FineSub 未确认本次共享分配')
    confirmed = {}
    for node in bundle['nodes']:
        handle = node['handle']
        canonical = assigned[handle]
        actual = service.store.node(canonical)
        if (not actual or actual.canonical_id != canonical
                or node['canonical_id'] and node['canonical_id'] != canonical
                or _signature(actual.kind, actual.payload) != _signature(node['kind'], node['payload'])):
            raise ReceiptError('FineSub 共享身份回读校验失败')
        anchors[_anchor_key(subject, local[handle], node)] = confirmed[handle] = canonical
    _supplement(published, bundle, local, changes)
    confirmed.update(_confirmed_items(published, service, bundle, local, assigned))
    return {'assigned': confirmed, 'queue_id': qid, 'server_rev': service.store.current_rev()}


def _head(service):
    from finesub.llm.knowledge.share.exchange import verify_snapshot

    snapshot = service.snapshot()
    verify_snapshot(snapshot)
    return [snapshot['corpus_id'], snapshot['server_rev'], snapshot['chain_hash']]


def _extra_graph(store, paths):
    """Locate hidden fields independently of database IDs and revision numbers."""
    nodes, rows = {}, {}
    for subject in store.subjects():
        path = subject.payload['category'] + '/' + subject.payload['surface'] + '.md'
        if path not in paths:
            continue
        local = {subject.local_id: (path, '', 'subject', '')}
        for edge in store.children(subject.local_id):
            child = store.node(edge.child_id)
            if child:
                local[child.local_id] = (path, edge.section, *_signature(child.kind, child.payload))
        for ident, key in local.items():
            nodes[key] = ident if key not in nodes else None
        for ident, key in local.items():
            for item in store.items_of(ident):
                if item.field == 'misheard':
                    name = ('misheard', key, item.value, item.exact_enabled, item.fuzzy_enabled,
                            item.requires_subject_context, item.min_mora, item.maturity)
                    if not nodes[key] or name in rows:
                        raise ReceiptError('误听词无法唯一定位，请核对原始知识库')
                    rows[name] = item.item_id
            for link in store.links_from(ident):
                target = local.get(link.target_id)
                name = ('links', key, link.rel, target)
                if (link.rel not in INTERNAL_LINKS or target == key or not nodes[key]
                        or not nodes.get(target) or name in rows):
                    raise ReceiptError('内部关系无法唯一定位，请核对原始知识库')
                rows[name] = link.link_id
    return nodes, rows


def _digests(rows):
    grouped = {}
    for row in sorted(rows):
        grouped.setdefault(row[1][0], []).append(row)
    return {path: hashlib.sha256(json.dumps(values, ensure_ascii=False).encode()).hexdigest()
            for path, values in grouped.items()}


def _restore_extras(store, paths, target, changes):
    """A rollback is the only request that explicitly withdraws reviewed extras."""
    from finesub.llm.knowledge.node.store import KnowledgeStore
    from native_probe import _check_parent

    desired = {}
    if target['rev'] is not None:
        backup = Path('target.sqlite')
        _check_parent(backup, target['rev'])
        with KnowledgeStore(backup) as prior:
            _, desired = _extra_graph(prior, paths)
    if _digests(desired) != target['digests']:
        raise ReceiptError('目标版本误听词或内部关系摘要校验失败，无法回退')
    nodes, current = _extra_graph(store, paths)
    if current.keys() == desired.keys():
        return
    with store.begin('import', base_rev=store.current_rev(), note='恢复已发布的误听词和内部关系') as txn:
        for row in sorted(current.keys() - desired.keys()):
            if row[0] == 'misheard':
                txn.tombstone_item(current[row])
            else:
                txn.tombstone_link(current[row])
            changes[row[0]] += 1
        for row in sorted(desired.keys() - current.keys()):
            if not nodes.get(row[1]) or row[0] == 'links' and not nodes.get(row[3]):
                raise ReceiptError('无法将目标版本的误听词或内部关系唯一对应到恢复后的正文')
            if row[0] == 'misheard':
                _, key, value, exact, fuzzy, context, minimum, maturity = row
                txn.create_item(uuid.uuid4().hex, nodes[key], 'misheard', value, exact_enabled=exact,
                                fuzzy_enabled=fuzzy, requires_subject_context=context,
                                min_mora=minimum, maturity=maturity)
            else:
                _, source, rel, dest = row
                txn.create_link(uuid.uuid4().hex, nodes[source], rel, nodes[dest])
            changes[row[0]] += 1


def _issue(payload, repo, changes):
    from finesub.llm.knowledge.share.server import SERVER_STORE_FILENAME, ShareService

    token = secrets.token_urlsafe(32)
    anchors = payload['anchors']
    receipts = {}
    with closing(ShareService(Path.cwd(), maintainer_token=token)) as service:
        if payload['prior'] and _head(service) != payload['prior']:
            raise ReceiptError('团队共享库与已确认版本不一致，未发布')
        subjects = {}
        for node in repo.subjects():
            path = node.payload['category'] + '/' + node.payload['surface'] + '.md'
            subjects[path] = node if path not in subjects else None
        if len(subjects) != payload['subjects']:
            raise ReceiptError('正式知识库条目数不一致')
        for entry in payload['entries']:
            receipts[entry['id']] = _approve(service, token, repo.store, subjects.get(entry['path']),
                                              anchors, entry, payload['override'], changes)
        head = _head(service)
    with closing(sqlite3.connect(SERVER_STORE_FILENAME)) as conn:
        if (conn.execute('PRAGMA journal_mode=DELETE').fetchone() != ('delete',)
                or conn.execute('PRAGMA integrity_check').fetchone() != ('ok',)
                or conn.execute('PRAGMA foreign_key_check').fetchone()):
            raise ReceiptError('FineSub 团队共享库完整性校验失败')
    return {'head': head, 'anchors': anchors, 'receipts': receipts}


def run(payload, stage):
    from finesub.llm.knowledge.node.repo import KnowledgeRepo
    from native_probe import _check_parent, _compact_sqlite, verify_indexes

    changes = {'misheard': 0, 'links': 0}
    _check_parent(stage / 'knowledge.sqlite', payload['rev'])
    repo = KnowledgeRepo.open(stage, auto_import=False)
    try:
        result = _issue(payload, repo, changes) if payload['entries'] else {}
        paths = set(payload['paths'])
        target = payload['target']
        if target:
            _restore_extras(repo.store, paths, target, changes)
        _, extras = _extra_graph(repo.store, paths)
        digests = _digests(extras)
        if target and digests != target['digests']:
            raise ReceiptError('回退后误听词或内部关系与目标版本不一致')
        verify_indexes(repo, payload['indexes'])
        if any(changes.values()):
            repo.refresh_rendered()
        rev = repo.rev
    finally:
        KnowledgeRepo.forget(stage)
    _compact_sqlite(stage / 'knowledge.sqlite')
    _check_parent(stage / 'knowledge.sqlite', rev)
    return {**result, 'rev': rev, 'changes': changes, 'extra_digests': digests}


if __name__ == '__main__':
    sys.path[:0] = [sys.argv[1], str(Path(__file__).resolve().parent)]
    try:
        report = run(json.load(sys.stdin), Path(sys.argv[2]))
    except ReceiptError as exc:
        report = {'error': str(exc)}
    print(json.dumps(report, ensure_ascii=False))
