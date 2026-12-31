"""Retain verifiable signals on a merged local copy, never on a shared export."""
from contextlib import closing
from dataclasses import dataclass, field
import json
from pathlib import Path
import re
import sqlite3
from types import SimpleNamespace

from .learning_archive import learning_records


_PREFIX = 'hub:binding:v1:'
_ID = re.compile(r'[A-Za-z0-9._-]{1,100}')
_INVALID = object()


def _unique(index, key, value):
    # Neither iteration order nor an identical spelling settles a duplicate.
    index[key] = value if key not in index else None


@dataclass
class _Candidates:
    by_value: dict = field(default_factory=dict)
    by_binding: dict = field(default_factory=dict)

    def add(self, key, row, binding):
        _unique(self.by_value, key, (binding, row))
        if binding is not None and binding is not _INVALID:
            _unique(self.by_binding, binding, (key, row))

    def pairs(self, other, *, subjects=False):
        # Reserve both ends of a formal match, including when its content
        # no longer agrees. A same-name entry cannot then claim either end.
        for binding, left in self.by_binding.items():
            right = other.by_binding.get(binding)
            if left and right and (left[0] == right[0] or subjects and left[0][0] == right[0][0]):
                yield left[1], right[1]
        for key, left in self.by_value.items():
            right = other.by_value.get(key)
            if not left or not right:
                continue
            a, b = left[0], right[0]
            if (a is _INVALID or b is _INVALID or a and b or
                    a in other.by_binding or b in self.by_binding):
                continue
            yield left[1], right[1]


@dataclass
class _Node:
    ident: str
    kind: str
    payload: dict
    since: int
    subject: str = ''
    binding: tuple | None = None
    bound_since: int | None = None
    children: _Candidates = field(default_factory=_Candidates)
    items: _Candidates = field(default_factory=_Candidates)


def _bindings(conn, parents):
    """Read only complete desktop/share_mapping.py receipts on this copy.

    These are local identity hints, never authority to accept different
    content. A native canonical_id alone does not identify a Hub team.
    """
    from finesub.llm.knowledge.node.model import digest

    sync = {}
    for row in conn.execute('SELECT * FROM sync_state'):
        _unique(sync, row['local_id'], row)
    meta = {k[len(_PREFIX):]: v for k, v in conn.execute(
        'SELECT key, value FROM meta WHERE key GLOB ?', (_PREFIX + '*',))}
    nodes = {ident: _INVALID for ident in sync}
    items = {}
    if not meta:
        return nodes, items
    # The desktop bridge stages this helper alongside the isolated merge.
    from nonoka_import import editor_library_id
    source_id = editor_library_id(SimpleNamespace(store=SimpleNamespace(conn=conn)))
    markers = {}
    for key, raw in meta.items():
        if not key.startswith('node:'):
            continue
        try:
            marker = json.loads(raw)
        except (ValueError, TypeError, RecursionError):
            continue
        if isinstance(marker, dict) and isinstance(marker.get('local_id'), str):
            ident = marker['local_id']
            nodes[ident] = _INVALID
            _unique(markers, ident, (key, marker))
    for ident, entry in markers.items():
        row = sync.get(ident)
        if not row or not entry:
            continue
        key, marker = entry
        corpus, canonical = row['remote'], row['canonical_id']
        if not isinstance(corpus, str) or not re.fullmatch('[a-z0-9]{8,64}', corpus):
            continue
        team = meta.get('corpus:' + corpus)
        if (not isinstance(team, str) or not _ID.fullmatch(team) or
                meta.get('team:' + team) != corpus or meta.get('source:' + corpus) != source_id or
                not isinstance(canonical, str) or not _ID.fullmatch(canonical) or
                key != 'node:' + corpus + ':' + canonical):
            continue
        edge = parents.get(ident)
        base, server = marker.get('base_rev'), marker.get('server_rev')
        saved = marker.get('items')
        if (marker.get('subject') != (edge['parent_id'] if edge else ident) or
                type(base) is not int or not 0 < base < 2**63 or
                type(server) is not int or server <= 0 or server != row['last_server_rev'] or
                marker.get('base_hash') != row['last_pulled_payload_hash'] or not isinstance(saved, dict) or
                not isinstance(marker.get('receipt'), str) or not re.fullmatch('[a-f0-9]{64}', marker['receipt'])):
            continue
        submitted = conn.execute(
            'SELECT payload FROM node_versions WHERE local_id=? AND valid_from_rev<=? '
            'AND (valid_to_rev IS NULL OR valid_to_rev>?) AND EXISTS (SELECT 1 FROM revisions WHERE rev=?)',
            (ident, base, base, base)).fetchone()
        if not submitted or digest(json.loads(submitted[0])) != marker['base_hash']:
            continue
        nodes[ident] = team, corpus, canonical
        for item_id, value in saved.items():
            if (isinstance(value, list) and len(value) == 2 and isinstance(value[0], str)
                    and _ID.fullmatch(value[0])):
                items[ident, item_id] = ((team, corpus, value[0]), value[1])
            else:
                items[ident, item_id] = (_INVALID, None)
    return nodes, items


def _binding(current, saved):
    if saved is None and not current:
        return None
    if saved and saved is not _INVALID and saved[2] == current:
        return saved
    return _INVALID


def _bound_subject_since(conn, node):
    """Find the continuous history of this same, already bound owner.

    A local rename does not invalidate a child's unchanged event. Do not
    cross an unbound version, deleted interval, or category/type change.
    """
    since = node.since
    for row in conn.execute('SELECT valid_from_rev, valid_to_rev, canonical_id, payload FROM node_versions '
                            'WHERE local_id=? AND valid_from_rev<? ORDER BY valid_from_rev DESC',
                            (node.ident, since)):
        if row['valid_to_rev'] != since or row['canonical_id'] != node.binding[2]:
            break
        previous = json.loads(row['payload'])
        if any(previous.get(k) != node.payload.get(k) for k in ('category', 'entry_type')):
            break
        since = row['valid_from_rev']
    return since


def _catalog(conn):
    from finesub.llm.knowledge.node.model import NON_SEMANTIC_PAYLOAD_KEYS, digest

    parents = {}
    for edge in conn.execute('SELECT * FROM membership_versions WHERE valid_to_rev IS NULL'):
        _unique(parents, edge['child_id'], edge)
    bindings, saved_items = _bindings(conn, parents)
    nodes = {}
    for row in conn.execute(
            'SELECT local_id, kind, payload, valid_from_rev, canonical_id FROM nodes JOIN node_versions USING(local_id) '
            'WHERE valid_to_rev IS NULL'):
        payload = json.loads(row['payload'])
        for key in NON_SEMANTIC_PAYLOAD_KEYS:
            payload.pop(key, None)
        ident = row['local_id']
        bindings[ident] = _binding(row['canonical_id'], bindings.get(ident))
        nodes[ident] = _Node(ident, row['kind'], payload, row['valid_from_rev'],
                             binding=None if bindings[ident] is _INVALID else bindings[ident])

    roots = _Candidates()
    for ident, node in nodes.items():
        binding = bindings[ident]
        if ident not in parents and node.kind == 'subject':
            category, title = node.payload.get('category'), node.payload.get('surface')
            if category and title:
                node.subject = ident
                if node.binding:
                    node.bound_since = _bound_subject_since(conn, node)
                roots.add((category, title), node, binding)
        edge = parents.get(ident)
        if edge and edge['parent_id'] in nodes:
            node.since = max(node.since, edge['valid_from_rev'])
            key = edge['section'], node.kind, digest(node.payload)
            owner = bindings[edge['parent_id']]
            if binding and binding is not _INVALID and (not owner or owner is _INVALID or owner[:2] != binding[:2]):
                binding = _INVALID
            nodes[edge['parent_id']].children.add(key, node, binding)

    for item in conn.execute('SELECT * FROM items JOIN item_versions USING(item_id) WHERE valid_to_rev IS NULL'):
        owner = nodes.get(item['local_id'])
        if owner:
            saved, value_hash = saved_items.get((owner.ident, item['item_id']), (None, None))
            binding = _binding(item['canonical_item_id'], saved)
            if saved and digest(item['value']) != value_hash:
                binding = _INVALID
            owner.items.add((item['field'], item['value']), item, binding)
    return roots


def _match(source, target):
    """Walk only through unambiguous, single-parent paths in both libraries."""
    nodes, items = {}, {}
    pending = [(source, target, None, None)]
    while pending:
        left, right, parent, dest_parent = pending.pop()
        for old, new in left.pairs(right, subjects=parent is None):
            if parent:
                old.subject, new.subject = parent.subject, dest_parent.subject
                owner_since = parent.since
                if (parent.bound_since and parent.binding == dest_parent.binding
                        and old.binding and old.binding == new.binding):
                    owner_since = parent.bound_since
                old.since = max(old.since, owner_since)
            elif old.payload.get('entry_type') != new.payload.get('entry_type'):
                continue
            nodes[old.ident] = old, new
            for item, other in old.items.pairs(new.items):
                items[item['item_id']] = item, other
            if old.children.by_value and new.children.by_value:
                pending.append((old.children, new.children, old, new))
    return nodes, items


def _claim(row, old, new, items):
    from finesub.llm.knowledge.node.model import digest, payload_group_fields

    path = row['field_path']
    if path.startswith('items/'):
        pair = items.get(path[6:])
        if not pair or pair[0]['local_id'] != old.ident:
            return None
        value = pair[0]['value']
        path = 'items/' + pair[1]['item_id']
    elif path.startswith('payload.'):
        value = old.payload.get(path[8:])
        if not isinstance(value, str) or value != new.payload.get(path[8:]):
            return None
    elif path.startswith('payload:'):
        value = payload_group_fields(old.kind, old.payload, path[8:])
        if value != payload_group_fields(new.kind, new.payload, path[8:]):
            return None
    else:
        return None
    return path if value and digest(value) == row['value_hash'] else None


def _copy_evidence(source, store, nodes, items, ledger):
    from finesub.llm.knowledge.node.model import digest
    from finesub.llm.knowledge.node.signals import record_evidence

    for row in source.execute('SELECT * FROM evidence'):
        # FineSub interprets "user" as the local human's endorsement of a name.
        if row['evidence_kind'] == 'user':
            ledger.record('evidence', row, '个人认可仅保留在来源库')
            continue
        if row['node_id'] not in nodes:
            ledger.record('evidence', row, '无法唯一对应词条或正文')
            continue
        if row['verdict'] not in ('confirmed', 'refuted', 'unverifiable'):
            ledger.record('evidence', row, '无法识别核查结果')
            continue
        old, new = nodes[row['node_id']]
        path = _claim(row, old, new, items)
        if not path:
            ledger.record('evidence', row, '证据对应的字段、别名或值不一致')
            continue
        fields = {k: row[k] for k in ('value_hash', 'verdict', 'evidence_kind', 'task_id',
                                      'source_ref', 'span', 'algo_version')}
        if record_evidence(store, node_id=new.ident, field_path=path, **fields):
            # Native inserts stamp "now". Restore the actual observation date on
            # this insertion only, since two dated checks can change name trust.
            store.conn.execute('UPDATE evidence SET created_at=? WHERE evidence_id=last_insert_rowid()',
                               (row['created_at'],))
            ident = store.conn.execute('SELECT last_insert_rowid()').fetchone()[0] if ledger.stream else None
            ledger.record('evidence', row, '已保留原始核查时间和来源', status='copied',
                          target_id=ident, target_field=path)
        elif ledger.stream:
            # Use the same normalized identity as native record_evidence.
            key = digest(dict(fields, node_id=new.ident, field_path=path,
                              source_ref=row['source_ref'] or None, span=row['span'] or None))
            existing = store.conn.execute('SELECT evidence_id FROM evidence WHERE dedupe_key=?', (key,)).fetchone()
            if existing:
                ledger.record('evidence', row, '已有相同证据', status='duplicate',
                              target_id=existing[0], target_field=path)
            else:
                ledger.record('evidence', row, '无法确定目标证据', target_field=path)
        else:
            ledger.record('evidence', row, '已有相同证据', status='duplicate')


def _event_key(row):
    return tuple(row[k] for k in ('task_id', 'window_id', 'kind', 'opportunity', 'subject_id',
                                  'node_id', 'item_id', 'matcher', 'span', 'algo_version'))


def _map_event(row, nodes, items, revisions, reruns, rev):
    if row['trace_id'] or row['parent_event_id'] is not None:
        return None, '依赖其他事件或追踪链'
    if not row['task_id'] or row['kind'] not in ('matched', 'exposed', 'landed'):
        return None, '任务缺失或事件类型未知'
    if row['rev'] not in revisions or (row['task_id'], row['window_id'] or '') in reruns:
        return None, '无法确定对应的任务修订'
    if row['node_id'] not in nodes:
        return None, '无法唯一对应词条或正文'
    old, new = nodes[row['node_id']]
    if old.subject != row['subject_id'] or old.since > row['rev'] or old.payload != new.payload:
        return None, '事件发生时的词条版本或内容不一致'
    item_id = None
    if row['item_id'] is not None:
        pair = items.get(row['item_id'])
        if not pair or pair[0]['local_id'] != old.ident or pair[0]['valid_from_rev'] > row['rev']:
            return None, '无法对应事件发生时的别名或误听项'
        if any(pair[0][k] != pair[1][k] for k in (
                'exact_enabled', 'fuzzy_enabled', 'requires_subject_context', 'min_mora', 'maturity')):
            return None, '匹配规则不一致'
        item_id = pair[1]['item_id']
    return dict(row, subject_id=new.subject, node_id=new.ident, item_id=item_id, rev=rev), None


def _copy_events(source, store, nodes, items, ledger):
    from finesub.llm.knowledge.node.signals import book_event

    # The report joins signals by task/window/rev. Never join distinct runs
    # by flattening their local revision numbers into the destination revision.
    windows = "SELECT task_id, coalesce(window_id, '') FROM events GROUP BY 1, 2"
    occupied = set(map(tuple, store.conn.execute(windows)))
    reruns = set(map(tuple, source.execute(windows + ' HAVING count(DISTINCT rev)>1')))
    revisions = {r[0] for r in source.execute('SELECT rev FROM revisions')}
    rev = store.current_rev()
    existing = {}
    if occupied and ledger.stream is not None:
        for target in store.conn.execute("SELECT * FROM events WHERE trace_id='' AND parent_event_id IS NULL"):
            _unique(existing, _event_key(target), target['event_id'])
    for row in source.execute('SELECT * FROM events'):
        event, reason = _map_event(row, nodes, items, revisions, reruns, rev)
        if reason:
            ledger.record('events', row, reason)
            continue
        key = _event_key(event) if ledger.stream else None
        if key in existing:
            if existing[key] is None:
                ledger.record('events', row, '同一事件对应多个目标修订')
            else:
                ledger.record('events', row, '已有相同事件', status='duplicate', target_id=existing[key])
            continue
        if (row['task_id'], row['window_id'] or '') in occupied:
            ledger.record('events', row, '同一任务窗口已有其他记录')
            continue
        if book_event(store, event):
            ident = None
            if ledger.stream:
                ident = store.conn.execute('SELECT last_insert_rowid()').fetchone()[0]
                existing[key] = ident
            ledger.record('events', row, '已对应到合并后的词条', status='copied', target_id=ident)
        else:
            ledger.record('events', row, '无法确定目标事件')


def retain_learning(repo, source_root, *, archive_dir=None, source_key=None) -> dict:
    """Called only for a local, opted-in SQLite merge after applying the text.

    Read the isolated input without triggering schema/style migrations. Only
    evidence and flat events are added, without creating a synthetic revision.
    """
    path = Path(source_root).resolve() / 'knowledge.sqlite'
    dest = repo.store.conn
    if path.samefile(repo.root / 'knowledge.sqlite'):
        raise ValueError('学习记录需要独立的来源副本')
    with closing(sqlite3.connect(path.as_uri() + '?mode=ro', uri=True)) as source:
        source.row_factory = sqlite3.Row
        source.execute('PRAGMA trusted_schema=OFF')
        for conn in (source, dest):
            version = conn.execute("SELECT value FROM meta WHERE key='schema_version'").fetchone()
            if not version or version[0] != '6':
                raise ValueError('学习记录仅支持版本 6 的知识库')
        dest.execute('SAVEPOINT retain_learning')
        try:
            nodes, items = _match(_catalog(source), _catalog(dest))
            with learning_records(path, source, repo, nodes, items, archive_dir, source_key) as ledger:
                if not ledger.archive_id:
                    _copy_evidence(source, repo.store, nodes, items, ledger)
                    _copy_events(source, repo.store, nodes, items, ledger)
        except BaseException:
            dest.execute('ROLLBACK TO retain_learning')
            raise
        finally:
            dest.execute('RELEASE retain_learning')
    result = ledger.counts()
    if ledger.archive_id:
        result['archiveId'] = ledger.archive_id
    return result
