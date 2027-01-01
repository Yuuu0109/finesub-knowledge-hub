"""Only synthetic SQLite libraries, with each pinned engine in its own process."""
import os
from pathlib import Path
import subprocess
import sys


def test_native_learning(tmp_path):
    import pytest
    from app import native

    configured = [p for p in native.SOURCES if native.configured(p)]
    if not configured:
        pytest.skip('Set REVIEW_FS09_SRC or REVIEW_FS10_SRC to the matching pinned src')
    for profile in configured:
        src = Path(os.environ[native.SOURCES[profile]]).resolve()
        assert native.identify(src)['profile'] == profile
        root = tmp_path / profile
        root.mkdir()
        env = {k: v for k, v in os.environ.items() if k.upper() in ('PATH', 'SYSTEMROOT', 'WINDIR')}
        env.update({k: str(root) for k in ('HOME', 'USERPROFILE', 'APPDATA', 'LOCALAPPDATA', 'TMP', 'TEMP')})
        env['FINESUB_KNOWLEDGE_ROOT'] = str(root / 'isolated')
        subprocess.run([sys.executable, '-B', '-I', '-X', 'utf8', str(Path(__file__).resolve()), str(src)],
                       cwd=root, env=env, check=True, timeout=30)


def _library(root, prefix, category='common'):
    from finesub.llm.knowledge.node.repo import KnowledgeRepo

    repo = KnowledgeRepo.open(root, auto_import=False)
    with repo.store.begin('import') as txn:
        txn.create_node(prefix, 'subject', {'category': category, 'surface': '星海', 'intro': '合成资料。'})
        txn.create_node(prefix + '-line', 'term', {'surface': 'ライト', 'zh': '莱特', 'desc': '船员'})
        txn.create_membership(prefix + '-edge', prefix, prefix + '-line', '角色', 0)
        txn.create_item(prefix + '-alias', prefix + '-line', 'aliases', '小莱')
        txn.create_item(prefix + '-rule', prefix + '-line', 'misheard', 'ライトさん',
                        fuzzy_enabled=prefix == 'incoming')
    return repo


def _exercise():
    from unittest.mock import patch
    from app.native_learning import retain_learning
    from finesub.llm.knowledge.node import signals
    from finesub.llm.knowledge.node.model import digest, payload_group_hash
    from finesub.llm.knowledge.node.repo import KnowledgeRepo

    source = _library('source', 'incoming')
    target = _library('target', 'local')
    db = target.store.conn
    with target.store.begin('user') as txn:
        txn.create_node('mine', 'subject', {'category': 'style', 'surface': '星海', 'intro': '我的风格'})
    previous = target.rev
    history = [tuple(r) for r in db.execute('SELECT * FROM revisions')]
    old = source.store.node('incoming-line')

    def evidence(path, value_hash, kind='external'):
        assert signals.record_evidence(source.store, node_id=old.local_id, field_path=path,
                                       value_hash=value_hash, verdict='confirmed', evidence_kind=kind,
                                       source_ref='episode-7', task_id='check', span='1-3')

    def event(task, item=None, subject='incoming'):
        return dict(kind='matched', opportunity='', subject_id=subject, node_id='incoming-line',
                    item_id=item, rev=source.rev, window_id='w1', task_id=task, algo_version='scan-1')

    evidence('payload.zh', digest('莱特'))
    evidence('payload:core', payload_group_hash(old.kind, old.payload))
    evidence('items/incoming-alias', digest('小莱'))
    evidence('payload.zh', digest('原译名'))
    evidence('items/incoming-alias', digest('曾用名'))
    evidence('payload.zh', digest('莱特'), 'user')
    source.store.conn.execute("UPDATE evidence SET created_at='2025-03-01T00:00:00+00:00'")
    source.store.conn.execute("INSERT INTO line_acks(node_id, rev, created_at) VALUES ('incoming-line', 1, '2025')")
    for signal in (event('new', 'incoming-alias'), event('rules', 'incoming-rule'), event('parent'),
                   event('wrong-subject', subject='different'), event('common'), event('rerun')):
        assert signals.book_event(source.store, signal)
    source.store.conn.execute("UPDATE events SET parent_event_id=1 WHERE task_id='parent'")
    # Same task/window in another library already exists at an older revision.
    assert signals.book_event(target.store, dict(event('common'), subject_id='local', node_id='local-line'))
    with source.store.begin('harness') as txn:
        txn.create_node('extra', 'note', {'text': '独立修订'})
    assert signals.book_event(source.store, event('rerun'))
    KnowledgeRepo.forget(source.root)
    original = (source.root / 'knowledge.sqlite').read_bytes()

    # A failure in the second pass cannot leave the evidence pass committed.
    with patch.object(signals, 'book_event', side_effect=RuntimeError('test interruption')):
        try:
            retain_learning(target, source.root)
        except RuntimeError as exc:
            assert str(exc) == 'test interruption'
        else:
            raise AssertionError('expected interrupted import')
    assert db.execute('SELECT count(*) FROM evidence').fetchone()[0] == 0
    assert retain_learning(target, source.root) == {'events': 1, 'evidence': 3, 'skipped': 9}
    assert (source.root / 'knowledge.sqlite').read_bytes() == original
    assert history == [tuple(r) for r in db.execute('SELECT * FROM revisions')]
    assert db.execute('SELECT count(*) FROM line_acks').fetchone()[0] == 0
    assert not target.store.items_of('local-line')[1].fuzzy_enabled
    imported = db.execute("SELECT * FROM events WHERE task_id='new'").fetchone()
    assert (imported['subject_id'], imported['node_id'], imported['item_id'], imported['rev']) == (
        'local', 'local-line', 'local-alias', previous)
    rows = list(db.execute('SELECT * FROM evidence'))
    assert {r['field_path'] for r in rows} == {'items/local-alias', 'payload.zh', 'payload:core'}
    assert all(r['created_at'] == '2025-03-01T00:00:00+00:00' and r['source_ref'] == 'episode-7'
               and r['node_id'] == 'local-line' and r['task_id'] == 'check' for r in rows)

    with target.store.begin('harness') as txn:
        txn.create_node('another', 'note', {'text': '另一条修订'})
    skipped = {'events': 0, 'evidence': 0, 'skipped': 13}
    assert retain_learning(target, source.root) == skipped
    assert retain_learning(_library('other', 'other', 'streamer'), source.root) == skipped
    duplicate = _library('duplicate', 'dup')
    with duplicate.store.begin('import') as txn:
        txn.create_node('dup2', 'subject', duplicate.store.node('dup').payload)
    assert retain_learning(duplicate, source.root) == skipped
    changed = _library('changed', 'changed')
    with changed.store.begin('user') as txn:
        txn.update_node('changed-line', payload={**old.payload, 'zh': '另一个译名'})
    assert retain_learning(changed, source.root) == skipped
    KnowledgeRepo.forget()


def _after_document_merge():
    from app.native_history import apply_documents
    from app.native_learning import retain_learning
    from finesub.llm.knowledge.node.model import digest
    from finesub.llm.knowledge.node.repo import KnowledgeRepo
    from finesub.llm.knowledge.node.signals import log_exposed_nodes, record_evidence

    source = KnowledgeRepo.open('incoming-doc', auto_import=False)
    target = KnowledgeRepo.open('base-doc', auto_import=False)
    body = '# 双月岛\n合成地点。\n## 背景\n- [天气] 晴\n'
    documents = {'common/双月岛.md': {'kind': '其他', 'content': body}}
    apply_documents(source, documents)
    original = source.subjects()[0].local_id
    child = source.store.children(original)[0].child_id
    log_exposed_nodes(source.store, [(original, child)], task_id='earlier')
    documents['common/双月岛.md']['content'] = body.replace('晴', '小雨')
    apply_documents(source, documents)
    child = source.store.children(original)[0].child_id
    log_exposed_nodes(source.store, [(original, child)], task_id='later')
    record_evidence(source.store, node_id=child, field_path='payload.text', value_hash=digest('小雨'),
                    verdict='confirmed', evidence_kind='transcript', task_id='later')
    KnowledgeRepo.forget(source.root)
    apply_documents(target, documents)
    target_id = target.subjects()[0].local_id
    new_child = target.store.children(target_id)[0].child_id
    assert target_id != original and child != new_child
    assert retain_learning(target, source.root) == {'events': 1, 'evidence': 1, 'skipped': 1}
    assert tuple(target.store.conn.execute('SELECT node_id, task_id FROM events').fetchone()) == (new_child, 'later')
    assert target.store.conn.execute('SELECT node_id FROM evidence').fetchone()[0] == new_child
    assert not target.store.conn.execute('PRAGMA foreign_key_check').fetchall()
    KnowledgeRepo.forget(target.root)


if __name__ == '__main__':
    sys.path[:0] = [sys.argv[1], str(Path(__file__).resolve().parents[1])]
    _exercise()
    _after_document_merge()
