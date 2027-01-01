"""Restoring a prior value must leave the original member's binding usable."""
from contextlib import closing
import os
from pathlib import Path
import sqlite3

import pytest

from app import native
from app.native_learning import retain_learning
from app.learning_archive import verify_archive
from test_workflow import client, isolated_database
from test_share_receipts import PROFILE, bundle, publish_one, receipt, submit


@pytest.mark.skipif(not native.configured(PROFILE), reason='Requires pinned FineSub 0.10.0')
def test_different_members_restore_original_row_identity():
    admin, a, b = client(), client('member'), client('peer')
    assert admin.put('/api/settings', json={'name': '隔离', 'profile': PROFILE}).is_success
    release = ''
    assignments = []
    for index, (member, text) in enumerate(((a, '晴天'), (b, '下雨'), (a, '晴天'))):
        graph = bundle(key=f'weather-statement-{index}')
        graph['nodes'][1]['payload']['text'] = text
        push = submit(admin, member, graph, release)
        release = publish_one(admin, push)['id']
        assignments.append(receipt(member, push)['assigned'])
    first, changed, restored = assignments
    assert changed['n1'] == first['n1']
    assert changed['n2'] != first['n2']
    assert restored == first


@pytest.mark.skipif(not native.configured(PROFILE), reason='Requires pinned FineSub 0.10.0')
def test_desktop_to_service_and_back_with_two_distinct_local_libraries(tmp_path_factory, monkeypatch):
    desktop = Path(__file__).resolve().parents[2] / 'desktop'
    monkeypatch.syspath_prepend(os.getenv('REVIEW_FS09_SRC') or os.environ['REVIEW_FS10_SRC'])
    monkeypatch.syspath_prepend(str(desktop))
    from finesub.llm.knowledge.node.repo import KnowledgeRepo
    from finesub.llm.knowledge.node.signals import book_event
    from share_mapping import apply_receipt
    from share_push import build

    tmp = tmp_path_factory.mktemp('pair')
    admin = client()
    assert admin.put('/api/settings', json={'name': '隔离', 'profile': PROFILE}).is_success
    previous = ''
    assignments = []
    for prefix, username in [('first', 'member'), ('second', 'peer')]:
        member = client(username)
        folder = tmp / prefix
        repo = KnowledgeRepo.open(folder, auto_import=False)
        line = prefix + '-row'
        try:
            with repo.store.begin('import') as tx:
                tx.create_node(prefix, 'subject', dict(surface='海岸', category='common', intro='合成地点。',
                               entry_type='其他', section_order=['背景']), visibility='shareable')
                tx.create_node(line, 'note', {'text': '晴天'}, visibility='shareable')
                tx.create_membership(prefix + '-edge', prefix, line, '背景', 0)
                tx.create_item(prefix + '-alias', prefix, 'aliases', '沙滩')
            assert book_event(repo.store, dict(kind='exposed', subject_id=prefix, node_id=line,
                                               task_id=prefix + '-private', rev=repo.rev, algo_version='test'))
            packet, = build(tmp / (prefix + '-push'), folder / 'knowledge.sqlite',
                            desktop / 'third_party/finesub/exchange.py')['packages']
            assert prefix + '-private' not in str(packet['bundle'])
            push = submit(admin, member, packet['bundle'], previous)
            previous = publish_one(admin, push)['id']
            signed = receipt(member, push)
            local = dict(packet['local'], team_id=push['team_id'], user_id=push['user_id'])
            result = apply_receipt(repo, local, signed, team_id=push['team_id'],
                                   corpus_id=signed['corpus_id'], source_id=local['source_id'])
            assert result['nodes'] == 2 and result['items'] == 1
            assignments.append(signed['assigned'])
            if prefix == 'second':
                # Keep only the formal binding in common. The local titles now differ.
                with repo.store.begin('user') as tx:
                    tx.update_node(prefix, payload=dict(repo.store.node(prefix).payload, surface='海岸边'))
                repo.store.conn.execute("INSERT INTO line_acks(node_id, rev, created_at) VALUES (?, 1, '2026')",
                                        (line,))
        finally:
            KnowledgeRepo.forget(folder)
    assert assignments[0] == assignments[1]
    with closing(sqlite3.connect(tmp / 'second/knowledge.sqlite')) as frozen:
        frozen.execute('PRAGMA journal_mode=DELETE')
    destination = KnowledgeRepo.open(tmp / 'first', auto_import=False)
    try:
        result = retain_learning(destination, tmp / 'second', archive_dir=tmp / 'archive')
        assert result['events'] == 1 and result['archived'] == 1
        assert set(map(tuple, destination.store.conn.execute('SELECT node_id,task_id FROM events'))) == {
            ('first-row', 'first-private'), ('first-row', 'second-private')}
        manifest = verify_archive(tmp / 'archive' / result['archiveId'])
        assert manifest['tables']['line_acks']['archived'] == 1
    finally:
        KnowledgeRepo.forget(tmp / 'first')
