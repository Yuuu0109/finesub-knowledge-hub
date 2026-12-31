"""Retain verifiable signals on a merged local copy, never on a shared export."""
from contextlib import closing
from dataclasses import dataclass, field
import json
from pathlib import Path
import sqlite3


@dataclass
class _Node:
    ident: str
    kind: str
    payload: dict
    since: int
    subject: str = ''
    children: dict = field(default_factory=dict)
    items: dict = field(default_factory=dict)


def _unique(index, key, value):
    # Neither iteration order nor an identical spelling settles a duplicate.
    index[key] = value if key not in index else None


def _catalog(conn):
    from finesub.llm.knowledge.node.model import NON_SEMANTIC_PAYLOAD_KEYS, digest

    nodes = {}
    for row in conn.execute(
            'SELECT local_id, kind, payload, valid_from_rev FROM nodes JOIN node_versions USING(local_id) '
            'WHERE valid_to_rev IS NULL'):
        payload = json.loads(row['payload'])
        for key in NON_SEMANTIC_PAYLOAD_KEYS:
            payload.pop(key, None)
        nodes[row['local_id']] = _Node(row['local_id'], row['kind'], payload, row['valid_from_rev'])

    parents = {}
    for edge in conn.execute('SELECT * FROM membership_versions WHERE valid_to_rev IS NULL'):
        _unique(parents, edge['child_id'], edge)
    roots = {}
    for ident, node in nodes.items():
        if ident not in parents and node.kind == 'subject':
            category, title = node.payload.get('category'), node.payload.get('surface')
            if category and title:
                node.subject = ident
                _unique(roots, (category, title), node)
        edge = parents.get(ident)
        if edge and edge['parent_id'] in nodes:
            node.since = max(node.since, edge['valid_from_rev'])
            key = edge['section'], node.kind, digest(node.payload)
            _unique(nodes[edge['parent_id']].children, key, node)

    for item in conn.execute('SELECT * FROM items JOIN item_versions USING(item_id) WHERE valid_to_rev IS NULL'):
        owner = nodes.get(item['local_id'])
        if owner:
            _unique(owner.items, (item['field'], item['value']), item)
    return roots


def _match(source, target):
    """Walk only through unambiguous, single-parent paths in both libraries."""
    nodes, items = {}, {}
    pending = [(source, target, None, None)]
    while pending:
        left, right, parent, dest_parent = pending.pop()
        for key, old in left.items():
            new = right.get(key)
            if not old or not new:
                continue
            if parent:
                old.subject, new.subject = parent.subject, dest_parent.subject
                old.since = max(old.since, parent.since)
            elif old.payload.get('entry_type') != new.payload.get('entry_type'):
                continue
            nodes[old.ident] = old, new
            for item_key, item in old.items.items():
                other = new.items.get(item_key)
                if item and other:
                    items[item['item_id']] = item, other
            if old.children and new.children:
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


def _copy_evidence(source, store, nodes, items):
    from finesub.llm.knowledge.node.signals import record_evidence

    copied = 0
    for row in source.execute('SELECT * FROM evidence'):
        # FineSub interprets "user" as the local human's endorsement of a name.
        if (row['node_id'] not in nodes or row['evidence_kind'] == 'user'
                or row['verdict'] not in ('confirmed', 'refuted', 'unverifiable')):
            continue
        old, new = nodes[row['node_id']]
        path = _claim(row, old, new, items)
        if not path:
            continue
        fields = {k: row[k] for k in ('value_hash', 'verdict', 'evidence_kind', 'task_id',
                                      'source_ref', 'span', 'algo_version')}
        if record_evidence(store, node_id=new.ident, field_path=path, **fields):
            # Native inserts stamp "now". Restore the actual observation date on
            # this insertion only, since two dated checks can change name trust.
            store.conn.execute('UPDATE evidence SET created_at=? WHERE evidence_id=last_insert_rowid()',
                               (row['created_at'],))
            copied += 1
    return copied


def _copy_events(source, store, nodes, items):
    from finesub.llm.knowledge.node.signals import book_event

    # The report joins signals by task/window/rev. Never join distinct runs
    # by flattening their local revision numbers into the destination revision.
    windows = "SELECT task_id, coalesce(window_id, '') FROM events GROUP BY 1, 2"
    occupied = set(map(tuple, store.conn.execute(windows)))
    occupied.update(map(tuple, source.execute(windows + ' HAVING count(DISTINCT rev)>1')))
    revisions = {r[0] for r in source.execute('SELECT rev FROM revisions')}
    rev = store.current_rev()
    copied = 0
    for row in source.execute('SELECT * FROM events'):
        if (row['trace_id'] or row['parent_event_id'] is not None or not row['task_id']
                or row['kind'] not in ('matched', 'exposed', 'landed') or row['rev'] not in revisions
                or (row['task_id'], row['window_id'] or '') in occupied or row['node_id'] not in nodes):
            continue
        old, new = nodes[row['node_id']]
        if old.subject != row['subject_id'] or old.since > row['rev'] or old.payload != new.payload:
            continue
        item_id = None
        if row['item_id'] is not None:
            pair = items.get(row['item_id'])
            if not pair or pair[0]['local_id'] != old.ident or pair[0]['valid_from_rev'] > row['rev']:
                continue
            if any(pair[0][k] != pair[1][k] for k in (
                    'exact_enabled', 'fuzzy_enabled', 'requires_subject_context', 'min_mora', 'maturity')):
                continue
            item_id = pair[1]['item_id']
        event = dict(row, subject_id=new.subject, node_id=new.ident, item_id=item_id, rev=rev)
        copied += int(book_event(store, event))
    return copied


def retain_learning(repo, source_root) -> dict:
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
        total = source.execute('SELECT (SELECT count(*) FROM events) + (SELECT count(*) FROM evidence)').fetchone()[0]
        dest.execute('SAVEPOINT retain_learning')
        try:
            nodes, items = _match(_catalog(source), _catalog(dest))
            evidence = _copy_evidence(source, repo.store, nodes, items)
            events = _copy_events(source, repo.store, nodes, items)
        except BaseException:
            dest.execute('ROLLBACK TO retain_learning')
            raise
        finally:
            dest.execute('RELEASE retain_learning')
    return {'events': events, 'evidence': evidence, 'skipped': total - events - evidence}
