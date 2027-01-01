"""Run each engine in a private process with synthetic, disposable data."""
from contextlib import closing
import hashlib
import json
import os
from pathlib import Path
import sqlite3
import subprocess
import sys
from unittest.mock import patch

import pytest


@pytest.mark.parametrize('key', ['REVIEW_FS09_SRC', 'REVIEW_FS10_SRC'])
def test_learning_archive(tmp_path_factory, key):
    from app import native

    if not os.environ.get(key):
        pytest.skip('Requires the pinned engine src in ' + key)
    src = Path(os.environ[key]).resolve()
    assert native.SOURCES[native.identify(src)['profile']] == key
    # Leave room for the 64-byte snapshot name under the Windows temp root.
    tmp_path = tmp_path_factory.mktemp('la')
    env = {k: v for k, v in os.environ.items() if k.upper() in ('PATH', 'SYSTEMROOT', 'WINDIR')}
    env.update({k: str(tmp_path) for k in ('HOME', 'USERPROFILE', 'APPDATA', 'LOCALAPPDATA', 'TMP', 'TEMP')})
    env['FINESUB_KNOWLEDGE_ROOT'] = str(tmp_path / 'isolated')
    subprocess.run([sys.executable, '-B', '-I', '-X', 'utf8', str(Path(__file__).resolve()), str(src)],
                   cwd=tmp_path, env=env, check=True, timeout=30)


def _exercise():
    from app import learning_archive
    from app.native_learning import retain_learning
    from finesub.llm.knowledge.node.model import digest
    from finesub.llm.knowledge.node.repo import KnowledgeRepo
    from finesub.llm.knowledge.node.signals import book_event, record_evidence
    from test_native_learning import _library

    source = _library('incoming', 'incoming')
    target = _library('target', 'base')
    dest = target.store.conn
    conn = source.store.conn

    def event(repo, prefix, task, item='alias'):
        assert book_event(repo.store, dict(kind='matched', task_id=task, subject_id=prefix,
                                          node_id=prefix + '-line', item_id=prefix + '-' + item,
                                          window_id='w1', rev=repo.rev, algo_version='test'))

    def evidence(repo, prefix, task, kind='external', name='小莱'):
        assert record_evidence(repo.store, node_id=prefix + '-line', field_path='items/' + prefix + '-alias',
                               value_hash=digest(name), task_id=task, evidence_kind=kind, verdict='confirmed')

    event(source, 'incoming', 'new')
    event(source, 'incoming', 'common')
    event(target, 'base', 'common')
    event(source, 'incoming', 'dependent')
    event(source, 'incoming', 'mismatch', 'rule')
    event(source, 'incoming', 'missing')
    conn.execute("UPDATE events SET parent_event_id=1 WHERE task_id='dependent'")
    conn.execute("UPDATE events SET node_id='absent' WHERE task_id='missing'")
    evidence(source, 'incoming', 'new')
    evidence(source, 'incoming', 'common')
    evidence(target, 'base', 'common')
    evidence(source, 'incoming', 'stale', name='旧译名')
    evidence(source, 'incoming', 'private', kind='user')
    conn.execute("INSERT INTO line_acks(node_id, rev, created_at) VALUES ('incoming-line', 1, '2025')")
    conn.execute("INSERT INTO candidate_decisions(candidate_key, content_digest, status, created_at, reason) "
                 "VALUES ('s1', 'h', 'pending', '2025', '仅限本机的理由')")
    KnowledgeRepo.forget(source.root)
    path = source.root / 'knowledge.sqlite'
    with closing(sqlite3.connect(path)) as frozen:
        frozen.execute('PRAGMA journal_mode=DELETE')
    original = path.read_bytes()
    identity = hashlib.sha256(original).hexdigest()
    root = Path('archives').absolute()
    folder = root / identity
    tables = list(dest.execute("SELECT name FROM sqlite_schema WHERE type='table'"))

    # The destination and sidecar must both stay untouched on an archive failure.
    with patch.object(Path, 'rename', side_effect=OSError('no space')), pytest.raises(OSError, match='no space'):
        retain_learning(target, source.root, archive_dir=root)
    assert not list(root.iterdir())
    for table in ('events', 'evidence'):
        assert dest.execute(f'SELECT count(*) FROM {table}').fetchone()[0] == 1
    with pytest.raises(ValueError, match='独立目录'):
        retain_learning(target, source.root, archive_dir=target.root / 'rendered')

    result = retain_learning(target, source.root, archive_dir=root, source_key='来源 1')
    counts = dict(events=1, evidence=1, skipped=7, archived=7, duplicates=2)
    assert result == {**counts, 'archiveId': identity}
    assert path.read_bytes() == (folder / 'knowledge.sqlite').read_bytes() == original
    assert tables == list(dest.execute("SELECT name FROM sqlite_schema WHERE type='table'"))
    assert not dest.execute('SELECT * FROM line_acks').fetchall()
    assert not dest.execute('SELECT * FROM candidate_decisions').fetchall()
    manifest = learning_archive.verify_archive(folder)
    assert manifest['sourceKey'] == '来源 1' and manifest['counts'] == counts
    assert manifest['sourceRevision'] == manifest['targetRevision'] == 1
    assert manifest['tables']['events'] == {'copied': 1, 'duplicate': 1, 'archived': 3}
    assert manifest['tables']['evidence'] == {'copied': 1, 'duplicate': 1, 'archived': 2}
    assert manifest['reasons']['依赖其他事件或追踪链'] == 1
    assert manifest['reasons']['个人认可仅保留在来源库'] == 2
    assert manifest['reasons']['无法唯一对应词条或正文'] == 1
    index = folder / 'records.jsonl'
    lines = index.read_text(encoding='utf-8')
    assert '仅限本机的理由' not in lines
    rows = [json.loads(line) for line in lines.splitlines()]
    assert len(rows) == len({(r['kind'], r['sourceId']) for r in rows}) == 11
    assert sum(manifest['reasons'].values()) == len(rows)
    for row in rows:
        if row['status'] == 'archived':
            assert row['targetId'] is None
        else:
            assert row['sourceNodeId'] == 'incoming-line' and row['targetNodeId'] == 'base-line'
            assert row['sourceItemId'] == 'incoming-alias' and row['targetItemId'] == 'base-alias'
            assert row['targetId'] == (1 if row['status'] == 'duplicate' else 2)
    assert retain_learning(target, source.root, archive_dir=root, source_key='来源 2') == {
        'events': 0, 'evidence': 0, 'skipped': 0, 'archived': 0, 'duplicates': 0, 'archiveId': identity}
    assert learning_archive.verify_archive(folder) == manifest
    assert list(root.iterdir()) == [folder]
    assert retain_learning(target, source.root) == dict(events=0, evidence=0, skipped=9)
    # A second run in a different target revision makes the original event
    # ambiguous. The archive must not attribute it to either destination ID.
    with target.store.begin('harness') as txn:
        txn.create_node('extra', 'note', {'text': '独立修订'})
    event(target, 'base', 'common')
    later = root.parent / 'later'
    assert retain_learning(target, source.root, archive_dir=later, source_key=0) == {
        'events': 0, 'evidence': 0, 'skipped': 9, 'archived': 8, 'duplicates': 3, 'archiveId': identity}
    updated = learning_archive.verify_archive(later / identity)
    assert updated['sourceKey'] == '0' and updated['targetRevision'] == 2
    assert updated['reasons']['同一事件对应多个目标修订'] == 1
    metadata = folder / 'manifest.json'
    original_meta = metadata.read_bytes()
    manifest['counts']['archived'] += 1
    metadata.write_text(json.dumps(manifest), encoding='utf-8')
    with pytest.raises(ValueError, match='统计校验失败'):
        retain_learning(target, source.root, archive_dir=root)
    metadata.write_bytes(original_meta)
    index.write_bytes(b'incomplete')
    with pytest.raises(ValueError, match='校验失败'):
        retain_learning(target, source.root, archive_dir=root)
    assert index.read_bytes() == b'incomplete'
    KnowledgeRepo.forget(target.root)


def _bound_libraries():
    """The same published slot can have different local names and IDs."""
    from app.native_learning import retain_learning
    from finesub.llm.knowledge.node.model import digest
    from finesub.llm.knowledge.node.repo import KnowledgeRepo
    from finesub.llm.knowledge.node.signals import book_event, record_evidence
    from nonoka_import import editor_library_id
    from share_mapping import apply_receipt
    from test_native_learning import _library

    def bound(folder, prefix='base', team='team1', corpus='corpus01', **ids):
        repo = _library(folder, prefix)
        nodes = {'n1': prefix, 'n2': prefix + '-line'}
        with repo.store.begin('user') as tx:
            for ident in nodes.values():
                tx.update_node(ident, visibility='shareable')
        hashes = {h: digest(repo.store.node(ident).payload) for h, ident in nodes.items()}
        source_id = editor_library_id(repo)
        local = dict(team_id=team, source_id=source_id, handle_map=nodes, base_rev=repo.rev,
                     item_handle_map={'i1': prefix + '-alias'}, item_owners={'i1': 'n2'},
                     value_hashes=dict(hashes, i1=digest('小莱')), bundle_digest='a' * 64, idempotency_key='push1')
        assigned = {'n1': 'shared', 'n2': 'line', 'i1': 'alias', **ids}
        receipt = dict(status='published', team_id=team, corpus_id=corpus, queue_id=1, server_rev=1,
                       release_id='release1', revision_id='revision1', idempotency_key='push1', base_rev=repo.rev,
                       digest=local['bundle_digest'], assigned=assigned)
        apply_receipt(repo, local, receipt, team_id=team, corpus_id=corpus, source_id=source_id)
        return repo

    src = bound('publisher', prefix='incoming')
    for task, item in [('match', 'alias'), ('rules', 'rule')]:
        assert book_event(src.store, dict(kind='matched', task_id=task, subject_id='incoming',
                                         node_id='incoming-line', item_id='incoming-' + item,
                                         window_id='w1', rev=src.rev, algo_version='test'))
    for node, path, name in [('incoming', 'payload.intro', '合成资料。'),
                             ('incoming', 'payload.surface', '星海'),
                             ('incoming-line', 'payload.zh', '莱特'),
                             ('incoming-line', 'items/incoming-alias', '小莱')]:
        assert record_evidence(src.store, node_id=node, field_path=path, value_hash=digest(name),
                               verdict='confirmed', evidence_kind='external', task_id='check')
    KnowledgeRepo.forget(src.root)
    original = (src.root / 'knowledge.sqlite').read_bytes()
    dest = bound('renamed')
    with dest.store.begin('user') as tx:
        old = dest.store.node('base').payload
        tx.update_node('base', payload={**old, 'surface': '月海'})
        tx.create_node('unrelated', 'subject', old)
    report = retain_learning(dest, src.root, archive_dir='bound')
    assert report['events'] == 1 and report['evidence'] == 3 and report['archived'] == 2
    rows = dest.store.conn.execute('SELECT node_id, field_path FROM evidence').fetchall()
    assert set(map(tuple, rows)) == {('base', 'payload.intro'), ('base-line', 'payload.zh'),
                                     ('base-line', 'items/base-alias')}
    row = dest.store.conn.execute('SELECT subject_id, node_id, item_id FROM events').fetchone()
    assert tuple(row) == ('base', 'base-line', 'base-alias')

    def check(target, copied):
        assert retain_learning(target, src.root) == dict(events=0, evidence=copied, skipped=6 - copied)
        assert not target.store.conn.execute('SELECT * FROM events').fetchall()
        KnowledgeRepo.forget(target.root)

    for i, opts in enumerate([dict(team='team2'), dict(corpus='corpus02'), dict(n1='different')]):
        check(bound('conflict' + str(i), **opts), 0)
    check(bound('child', n2='other'), 2)
    check(bound('item', i1='other'), 3)
    changed = bound('content')
    with changed.store.begin('user') as tx:
        tx.update_node('base-line', payload={**changed.store.node('base-line').payload, 'zh': '新译名'})
    check(changed, 2)
    for i, sql in enumerate([
            "UPDATE meta SET value='other' WHERE key='hub:binding:v1:source:corpus01'",
            "DELETE FROM meta WHERE key='hub:binding:v1:team:team1'",
            "UPDATE meta SET value='{}' WHERE key='hub:binding:v1:node:corpus01:shared'",
            "UPDATE sync_state SET last_server_rev=2 WHERE local_id='base'",
            "UPDATE node_versions SET canonical_id='bogus' WHERE local_id='base' AND valid_to_rev IS NULL",
            "UPDATE node_versions SET payload='{}' WHERE local_id='base' AND valid_from_rev=2",
    ]):
        broken = bound('broken' + str(i))
        # Keep today's content valid while testing a corrupt historical base.
        with broken.store.begin('user') as tx:
            tx.update_node('base', visibility='local')
        broken.store.conn.execute(sql)
        check(broken, 0)
    fake = _library('fake', 'base')
    fake.store.conn.execute("UPDATE node_versions SET canonical_id='shared' WHERE local_id='base'")
    check(fake, 0)
    assert (src.root / 'knowledge.sqlite').read_bytes() == original
    KnowledgeRepo.forget(dest.root)


if __name__ == '__main__':
    tests = Path(__file__).resolve().parent
    sys.path[:0] = [sys.argv[1], str(tests.parent), str(tests), str(tests.parents[1] / 'desktop')]
    _exercise()
    _bound_libraries()
