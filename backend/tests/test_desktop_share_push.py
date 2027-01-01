"""Synthetic push integration, using the installed pinned engine only."""
import json
import os
from pathlib import Path

import pytest


ROOT = Path(__file__).resolve().parents[2]


@pytest.fixture
def adapter(monkeypatch):
    monkeypatch.syspath_prepend(str(ROOT / 'desktop'))
    import share_push
    return share_push


@pytest.fixture
def engine(monkeypatch):
    src = os.getenv('REVIEW_FS10_SRC')
    if not src:
        pytest.skip('Requires the official FineSub 0.10 src')
    monkeypatch.syspath_prepend(os.getenv('REVIEW_FS09_SRC') or src)
    return Path(src) / 'finesub/llm/knowledge/share/exchange.py'


def test_reject_different_exchange_before_execution(adapter, tmp_path):
    path = tmp_path / 'exchange.py'
    path.write_bytes(b'raise AssertionError("unverified code ran")')
    with pytest.raises(ValueError, match='校验失败'):
        adapter._exchange(path)


@pytest.mark.parametrize('path', ['C:/Users/person/subtitle.ass', r'D:\work\note.md',
                                  '/home/person/knowledge', 'file:///tmp/local', r'\\host\team'])
def test_reject_local_paths_before_upload(adapter, path):
    wire = {'nodes': [{'payload': {'intro': '官网 https://example.org/'}}], 'items': [], 'memberships': []}
    adapter._check_public_text(wire)
    wire['items'] = [{'value': path}]
    with pytest.raises(ValueError, match='本机路径'):
        adapter._check_public_text(wire)


def test_shareable_snapshot_one_bundle_per_subject_and_local_only_maps(adapter, engine, tmp_path):
    from finesub.llm.knowledge.node.model import digest
    from finesub.llm.knowledge.node.repo import KnowledgeRepo
    from finesub.llm.knowledge.node.signals import book_event, record_evidence

    source = tmp_path / 'source'
    db = source / 'knowledge.sqlite'
    repo = KnowledgeRepo.open(source, auto_import=False)
    try:
        with repo.store.begin('import', note='private-history') as tx:
            for ident, title in [('a', '云岸'), ('b', '蓝杉'), ('c', '私有标题'), ('d', '旧资料')]:
                payload = dict(surface=title, intro='合成场景。', category='common', entry_type='其他')
                if ident == 'a':
                    payload.update(section_order=['档案', '背景', '私有备注'], native_names=['私有读音'],
                                   reading='私有读音', source_path='C:/private-history')
                if ident == 'b':
                    payload.update(native_names=['私有缓存名'], reading='私有缓存音')
                tx.create_node('local-' + ident, 'subject', payload,
                               visibility='local' if ident == 'c' else 'shareable',
                               canonical_id='foreign-' + ident)
            tx.create_node('local-row', 'note', dict(text='晴天', source_ref='private-history'),
                           visibility='shareable', canonical_id='foreign-row')
            tx.create_node('local-secret', 'note', dict(text='私有读音', visibility='local_only'),
                           visibility='shareable', canonical_id='foreign-secret')
            tx.create_node('local-hidden', 'note', dict(text='私有信息'), canonical_id='foreign-hidden')
            tx.create_node('local-old', 'fact', dict(field='类型', value='梗'), visibility='shareable')
            tx.create_node('local-public', 'note', dict(label='本名', text='蓝杉（らん） / Blue'),
                           visibility='shareable')
            tx.create_item('local-item', 'local-a', 'aliases', '云岸镇')
            tx.create_item('local-alias', 'local-hidden', 'aliases', '私有别名')
            tx.create_membership('edge-1', 'local-a', 'local-row', '背景', 0)
            tx.create_membership('edge-2', 'local-a', 'local-secret', '档案', 1)
            tx.create_membership('edge-3', 'local-a', 'local-hidden', '私有备注', 0)
            tx.create_membership('edge-4', 'local-d', 'local-old', '档案', 0)
            tx.create_membership('edge-5', 'local-b', 'local-public', '档案', 0)
            tx.create_link('local-link', 'local-a', 'see_also', 'local-b')
        repo.store.conn.execute("UPDATE item_versions SET canonical_item_id='foreign-item' WHERE item_id='local-item'")
        repo.store.conn.execute("UPDATE membership_versions SET canonical_membership_id='foreign-edge' "
                                "WHERE membership_id='edge-1'")
        for value in ('晴天', '过期内容'):
            record_evidence(repo.store, node_id='local-row', field_path='payload.text', value_hash=digest(value),
                            verdict='confirmed', evidence_kind='user', task_id='private-history',
                            source_ref='C:/private-history')
        book_event(repo.store, dict(kind='exposed', subject_id='local-a', node_id='local-row',
                                    task_id='private-history', rev=repo.rev, algo_version='demo'))
        submitted = digest(repo.store.node('local-a').payload)
        source_id = adapter.editor_library_id(repo)
        # Read a backup while committed changes can still be in the WAL.
        plan = adapter.build(tmp_path / 'frozen', db, engine)
        assert repo.rev == plan['base_rev'] and repo.store.node('local-a').canonical_id == 'foreign-a'
    finally:
        KnowledgeRepo.forget(source)
    assert plan['source_id'] == source_id
    assert plan['skipped_subjects'] == plan['skipped_legacy'] == 1
    assert plan['skipped_nodes'] == 2
    assert sorted(entry['title'] for entry in plan['packages']) == ['云岸', '蓝杉']
    exchange = adapter._exchange(engine)
    from app.push_native import project_bundles
    preview = project_bundles([entry['bundle'] for entry in plan['packages']])
    for entry in plan['packages']:
        wire, local = entry['bundle'], entry['local']
        assert not exchange.validate_bundle(wire)
        assert sum(n['kind'] == 'subject' for n in wire['nodes']) == 1
        assert not wire['links']
        assert local['source_id'] == source_id
        assert local['idempotency_key'] == wire['idempotency_key']
        assert local['bundle_digest'] == exchange.bundle_content_digest(exchange.sanitize_bundle(wire))
        assert preview['common/' + entry['title'] + '.md']['digest'] == local['bundle_digest']
        text = json.dumps(wire, ensure_ascii=False)
        for secret in ('local-', 'foreign-', '私有', 'private-history', 'source_path', 'handle_map', source_id):
            assert secret not in text
        if entry['title'] == '云岸':
            assert wire['nodes'][0]['payload']['section_order'] == ['档案', '背景']
            assert len(wire['memberships']) == len(wire['claim_summaries']) == 1
            claim = wire['claim_summaries'][0]
            assert claim['exposed_count'] == claim['confirmed_count'] == 1
            assert claim['source_refs'] == claim['evidence_kinds'] == []
            assert local['handle_map'] == {'n1': 'local-a', 'n2': 'local-row'}
            assert local['item_handle_map'] == {'i1': 'local-item'}
            assert local['item_owners'] == {'i1': 'n1'}
            assert local['value_hashes']['n1'] == submitted
            assert local['value_hashes']['i1'] == digest('云岸镇')
        if entry['title'] == '蓝杉':
            assert wire['nodes'][0]['payload']['native_names'] == ['Blue']
            assert wire['nodes'][0]['payload']['reading'] == 'らん'
