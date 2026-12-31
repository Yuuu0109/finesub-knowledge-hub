"""Backfill published FineSub IDs on a private copy of the submitting store.

The caller authenticates the receipt against the current member and keeps the
local handle map off the wire. Nonoka 0.9 includes the schema and node API,
but not share.cli. Follow FineSub 0.10's share.cli._cmd_status metadata writes
without creating an edit revision, using the *submitted* payload as sync base.
"""
import json
import re

from nonoka_import import ShareableStore, editor_library_id


_ID = re.compile(r'[A-Za-z0-9._-]{1,100}')
_CORPUS = re.compile(r'[a-z0-9]{8,64}')
_PREFIX = 'hub:binding:v1:'


def _valid(value, pattern=_ID):
    return isinstance(value, str) and pattern.fullmatch(value) is not None


def _positive(value):
    return type(value) is int and 0 < value < 2**63


def _scope(repo, team_id, corpus_id, source_id):
    if not _valid(team_id) or not _valid(corpus_id, _CORPUS):
        raise ValueError('回执中的团队或共享库标识无效')
    if source_id != editor_library_id(repo):
        raise ValueError('当前副本不是原投稿知识库')
    scope = {_PREFIX + 'team:' + team_id: corpus_id, _PREFIX + 'corpus:' + corpus_id: team_id,
             _PREFIX + 'source:' + corpus_id: source_id}
    saved = {key: repo.store.meta(key) for key in scope}
    if any(value is not None for value in saved.values()) and saved != scope:
        raise ValueError('团队、共享库或本地知识库与已有绑定不一致')
    return scope


def _check_submission(local, receipt, team_id, corpus_id, source_id):
    if not isinstance(local, dict) or not isinstance(receipt, dict):
        raise ValueError('投稿记录或回执格式错误')
    if (local.get('source_id') != source_id or local.get('team_id') != team_id
            or receipt.get('status') != 'published' or receipt.get('team_id') != team_id
            or receipt.get('corpus_id') != corpus_id
            or not all(_positive(receipt.get(k)) for k in ('server_rev', 'queue_id', 'base_rev'))
            or not all(_valid(receipt.get(k)) for k in ('release_id', 'revision_id', 'idempotency_key'))
            or not _positive(local.get('base_rev')) or receipt['base_rev'] != local['base_rev']
            or receipt['idempotency_key'] != local.get('idempotency_key')
            or not isinstance(receipt.get('digest'), str) or not re.fullmatch('[0-9a-f]{64}', receipt['digest'])
            or local.get('bundle_digest') != receipt['digest']):
        raise ValueError('需要本团队已正式发布且与本地投稿一致的回执')
    nodes, items = local.get('handle_map'), local.get('item_handle_map')
    assigned = receipt.get('assigned')
    owners, hashes = local.get('item_owners'), local.get('value_hashes')
    if not all(isinstance(m, dict) for m in (nodes, items, assigned, owners, hashes)):
        raise ValueError('投稿记录缺少节点对照表')
    for prefix, mapping in [('n', nodes), ('i', items)]:
        if any(not isinstance(h, str) or not re.fullmatch(prefix + '[1-9][0-9]*', h)
               or not _valid(ident) for h, ident in mapping.items()):
            raise ValueError('本地节点对照表无效')
    handles = nodes.keys() | items.keys()
    if (not nodes or len(set(nodes.values()) | set(items.values())) != len(handles)
            or owners.keys() != items.keys() or any(not isinstance(h, str) or h not in nodes for h in owners.values())
            or hashes.keys() != handles or not nodes.keys() <= assigned.keys() <= handles
            or not all(_valid(v) for v in assigned.values()) or len(set(assigned.values())) != len(assigned)):
        raise ValueError('发布回执包含未知、重复或缺失的节点映射')


def _bindings(store, corpus_id):
    """Index the official cross-corpus bindings once before checking a batch."""
    by_local = {}
    ours = {}
    for row in store.conn.execute('SELECT * FROM sync_state'):
        by_local.setdefault(row['local_id'], []).append(row)
        if row['remote'] == corpus_id:
            ours[row['canonical_id']] = row
    return by_local, ours


def _marker(corpus_id, canonical):
    return _PREFIX + 'node:' + corpus_id + ':' + canonical


def _previous(store, corpus_id, canonical, local_id, by_local, ours):
    raw = store.meta(_marker(corpus_id, canonical))
    sync = ours.get(canonical)
    rows = by_local.get(local_id, [])
    current = store.node(local_id)
    if current is None:
        raise ValueError('投稿节点已移除，不能绑定回执')
    if not raw and not rows and sync is None and not current.canonical_id:
        return current, None
    prior = json.loads(raw) if raw else None
    if (not isinstance(prior, dict) or not _positive(prior.get('server_rev')) or not _positive(prior.get('base_rev'))
            or not isinstance(prior.get('items'), dict) or not isinstance(prior.get('receipt'), str)
            or any(not isinstance(pair, list) or len(pair) != 2 or not _valid(pair[0])
                   or not isinstance(pair[1], str) for pair in prior['items'].values())
            or sync is None or rows != [sync] or current.canonical_id != canonical
            or prior.get('local_id') != local_id or prior.get('server_rev') != sync['last_server_rev']
            or prior.get('base_hash') != sync['last_pulled_payload_hash']):
        raise ValueError('发现其他团队、原生同步或相互冲突的已有绑定')
    return current, prior


def bound_ids(repo, *, team_id, corpus_id, source_id):
    """Return only IDs explicitly bound here, never another native remote's IDs."""
    _scope(repo, team_id, corpus_id, source_id)
    by_local, ours = _bindings(repo.store, corpus_id)
    nodes, items = {}, {}
    for canonical, row in ours.items():
        if not repo.store.meta(_marker(corpus_id, canonical)):
            continue
        ident = row['local_id']
        _, prior = _previous(repo.store, corpus_id, canonical, ident, by_local, ours)
        nodes[ident] = canonical
        for item in repo.store.items_of(ident):
            saved = prior['items'].get(item.item_id)
            if saved and saved[0] == item.canonical_item_id:
                items[item.item_id] = saved[0]
    return {'source_id': source_id, 'nodes': nodes, 'items': items}


def apply_receipt(repo, local, receipt, *, team_id, corpus_id, source_id):
    """Bind one authenticated receipt atomically. The original DB must remain closed."""
    from finesub.llm.knowledge.node.model import digest

    _check_submission(local, receipt, team_id, corpus_id, source_id)
    store = repo.store
    conn = store.conn
    base, server = local['base_rev'], receipt['server_rev']
    assigned = receipt['assigned']
    hashes = local['value_hashes']
    # Include the private map in the replay check to detect reassigned handles.
    stamp = digest([receipt, local['handle_map'], local['item_handle_map']])
    conn.execute('BEGIN IMMEDIATE')
    try:
        scope = _scope(repo, team_id, corpus_id, source_id)
        if base > repo.rev or not conn.execute('SELECT 1 FROM revisions WHERE rev=?', (base,)).fetchone():
            raise ValueError('原投稿版本不存在，请核对本地知识库')
        by_local, ours = _bindings(store, corpus_id)
        local_ids = local['handle_map'] | local['item_handle_map']
        requested = {cid: local_ids[h] for h, cid in assigned.items()}
        claimed = conn.execute(
            'SELECT canonical_id, local_id FROM node_versions WHERE valid_to_rev IS NULL AND canonical_id IS NOT NULL '
            'UNION ALL SELECT canonical_item_id, item_id FROM item_versions '
            'WHERE valid_to_rev IS NULL AND canonical_item_id IS NOT NULL')
        if any(cid in requested and ident != requested[cid] for cid, ident in claimed):
            raise ValueError('回执中的正式编号已被其他本地节点使用')
        public = ShareableStore(store)
        original_nodes = {h: public.node(ident, base) for h, ident in local['handle_map'].items()}
        if any(not old or digest(old.payload) != hashes[h] for h, old in original_nodes.items()):
            raise ValueError('投稿版本的节点或原值与本地记录不一致')
        subjects = [n.local_id for n in original_nodes.values() if n.kind == 'subject']
        if len(subjects) != 1:
            raise ValueError('投稿记录需要一个原始词条')
        subject = subjects[0]
        if not set(local['handle_map'].values()) <= {subject, *(m.child_id for m in store.children(subject, base))}:
            raise ValueError('投稿节点不属于同一个原始词条')
        grouped = {handle: [] for handle in local['handle_map']}
        for handle, ident in local['item_handle_map'].items():
            grouped[local['item_owners'][handle]].append((handle, ident))
        changed = items = replays = 0
        for handle, ident in local['handle_map'].items():
            cid = assigned[handle]
            rows = by_local.get(ident, [])
            previous_cid = rows[0]['canonical_id'] if rows else cid
            current, prior = _previous(store, corpus_id, previous_cid, ident, by_local, ours)
            changed += digest(current.payload) != hashes[handle]
            replay = prior is not None and prior['server_rev'] == server
            if prior and (prior.get('subject') != subject or prior['server_rev'] > server or prior['base_rev'] > base
                          or replay and prior['receipt'] != stamp):
                raise ValueError('回执过期或与已绑定版本冲突')
            # The server keeps the subject's identity, but can issue a new ID
            # for a changed child. Only replace this hub's verified older row.
            rebind = previous_cid != cid
            if rebind:
                if (not prior or current.kind == 'subject' or prior['base_rev'] >= base or replay
                        or prior['base_hash'] == hashes[handle] or cid in ours
                        or store.meta(_marker(corpus_id, cid)) is not None):
                    raise ValueError('正式编号变更与原投稿的绑定不一致')
                conn.execute('DELETE FROM sync_state WHERE remote=? AND canonical_id=? AND local_id=?',
                             (corpus_id, previous_cid, ident))
                conn.execute('DELETE FROM meta WHERE key=?', (_marker(corpus_id, previous_cid),))
            replays += replay
            known = prior['items'] if prior else {}
            if grouped[handle]:
                original = {i.item_id: i for i in store.items_of(ident, base)}
                live = {i.item_id: i for i in store.items_of(ident)}
            for h, item_id in grouped[handle]:
                if item_id not in original or digest(original[item_id].value) != hashes[h]:
                    raise ValueError('投稿版本的子项、所属节点或原值不一致')
                if h not in assigned:
                    continue  # Normalized server duplicates may have no exact receipt.
                item = live.get(item_id)
                if item is None:
                    raise ValueError('投稿子项已移除，不能绑定回执')
                previous_id, previous_hash = known.get(item_id, (None, None))
                if (item.canonical_item_id != previous_id or previous_id and previous_id != assigned[h]
                        and not rebind and previous_hash == hashes[h]):
                    raise ValueError('子项已有其他绑定，不能改写')
                changed += digest(item.value) != hashes[h]
                items += 1
                known[item_id] = [assigned[h], hashes[h]]
                if not replay:
                    conn.execute('UPDATE item_versions SET canonical_item_id=? '
                                 'WHERE item_id=? AND valid_to_rev IS NULL', (assigned[h], item_id))
            if replay:
                continue
            # FineSub sync._base_payload searches historical versions for this
            # hash. Never advance its merge base to edits made during review.
            conn.execute('UPDATE node_versions SET canonical_id=? WHERE local_id=? AND valid_to_rev IS NULL',
                         (cid, ident))
            conn.execute('INSERT OR REPLACE INTO sync_state '
                         '(remote, canonical_id, local_id, last_server_rev, last_pulled_payload_hash) '
                         'VALUES (?, ?, ?, ?, ?)', (corpus_id, cid, ident, server, hashes[handle]))
            marker = {'local_id': ident, 'subject': subject, 'base_hash': hashes[handle],
                      'server_rev': server, 'base_rev': base,
                      'receipt': stamp, 'items': known}
            conn.execute('INSERT OR REPLACE INTO meta(key, value) VALUES (?, ?)',
                         (_marker(corpus_id, cid), json.dumps(marker, separators=(',', ':'))))
        if replays and replays != len(grouped):
            raise ValueError('已有绑定不完整，请核对提交记录')
        conn.executemany('INSERT OR IGNORE INTO meta(key, value) VALUES (?, ?)', scope.items())
        conn.execute('COMMIT')
    except BaseException:
        conn.execute('ROLLBACK')
        raise
    return {'nodes': len(grouped), 'items': items, 'server_rev': server, 'replayed': bool(replays),
            'changed': changed, 'unchanged': len(grouped) + items - changed}
