"""Receipt binding on disposable copies of native stores."""
from copy import deepcopy
import json
import os
from pathlib import Path
import subprocess
import sys

import pytest


ROOT = Path(__file__).resolve().parents[2]


@pytest.fixture
def staged(tmp_path, monkeypatch):
    source = os.getenv('REVIEW_FS10_SRC')
    if not source:
        pytest.skip('Requires the pinned FineSub share module')
    monkeypatch.syspath_prepend(os.getenv('REVIEW_FS09_SRC') or source)
    monkeypatch.syspath_prepend(str(ROOT / 'desktop'))
    from finesub.llm.knowledge.node.repo import KnowledgeRepo
    from finesub.llm.knowledge.node.signals import book_event
    from nonoka_import import snapshot_database
    import share_mapping
    import share_push

    root = tmp_path / 'original'
    original = KnowledgeRepo.open(root, auto_import=False)
    try:
        with original.store.begin('import') as tx:
            tx.create_node('subject', 'subject', dict(surface='蓝舟', category='common', intro='节目吉祥物。',
                                                      entry_type='其他', section_order=['背景']), visibility='shareable')
            tx.create_node('row', 'note', {'text': '海边'}, visibility='shareable')
            tx.create_membership('edge', 'subject', 'row', '背景', 0)
            tx.create_item('alias', 'subject', 'aliases', '小舟')
        book_event(original.store, dict(kind='exposed', subject_id='subject', node_id='row',
                                        task_id='only-local', rev=original.rev, algo_version='demo'))
        snapshot_database(root / 'knowledge.sqlite', tmp_path / 'copy')
    finally:
        KnowledgeRepo.forget(root)

    def submit(folder, server_rev=8):
        plan = share_push.build(tmp_path / f'push{server_rev}', folder / 'knowledge.sqlite',
                                Path(source) / 'finesub/llm/knowledge/share/exchange.py')
        packet, = plan['packages']
        local = dict(packet['local'], team_id='team-1', user_id='member-1')
        receipt = dict(team_id='team-1', status='published', corpus_id='corpus01', server_rev=server_rev,
                       queue_id=server_rev, release_id='release-1', revision_id='revision-1',
                       idempotency_key=local['idempotency_key'], base_rev=local['base_rev'],
                       digest=local['bundle_digest'], assigned={'n1': 'subject1', 'n2': 'row1', 'i1': 'alias1'})
        return local, receipt

    local, receipt = submit(root)
    scope = dict(team_id='team-1', corpus_id='corpus01', source_id=local['source_id'])
    repo = KnowledgeRepo.open(tmp_path / 'copy', auto_import=False)
    try:
        yield repo, share_mapping, scope, local, receipt, submit
    finally:
        KnowledgeRepo.forget(tmp_path / 'copy')
    original = KnowledgeRepo.open(root, auto_import=False)
    try:
        assert original.rev == 1 and original.store.node('subject').canonical_id is None
        assert not original.store.conn.execute('SELECT * FROM sync_state').fetchall()
    finally:
        KnowledgeRepo.forget(root)


def test_backfill_retains_submitted_base_after_pending_edits_and_recognizes_replay(staged, tmp_path):
    repo, mapping, scope, local, receipt, submit = staged
    original = repo.store.node('subject').payload
    with repo.store.begin('user') as tx:
        tx.update_node('subject', payload={**original, 'surface': '蓝船'})
        tx.update_node('row', payload={'text': '北岸'})
        tx.update_item('alias', value='新别名')
    report = mapping.apply_receipt(repo, local, receipt, **scope)
    assert report == dict(nodes=2, items=1, server_rev=8, changed=3, unchanged=0, replayed=False)
    assert repo.rev == 2 and repo.store.node('subject').payload['surface'] == '蓝船'
    assert repo.store.items_of('subject')[0].value == '新别名'
    assert repo.store.node('subject', 1).canonical_id is None
    assert repo.store.conn.execute('SELECT task_id FROM events').fetchone()[0] == 'only-local'
    assert mapping.bound_ids(repo, **scope) == {
        'source_id': local['source_id'], 'nodes': {'subject': 'subject1', 'row': 'row1'}, 'items': {'alias': 'alias1'}}
    assert mapping.apply_receipt(repo, local, receipt, **scope)['replayed']
    assert repo.rev == 2
    # Prove that official 0.10 pull can still find the submitted 0.9 payload
    # and perform its native three-way check after an intervening local edit.
    script = """
import sys
sys.path.insert(0, sys.argv[1])
from finesub.llm.knowledge.node.store import KnowledgeStore
from finesub.llm.knowledge.share.sync import PullReport, _base_payload, _merge_scalars
with KnowledgeStore(sys.argv[2]) as store:
    row = store.conn.execute("SELECT * FROM sync_state WHERE remote='corpus01' AND canonical_id='subject1'").fetchone()
    base = _base_payload(store, row['local_id'], row['last_pulled_payload_hash'])
    assert base['surface'] == '蓝舟'
    report = PullReport(remote='corpus01')
    merged = _merge_scalars(store.node(row['local_id']).payload, base, base, label='蓝舟',
                            canonical_id='subject1', local_id=row['local_id'], report=report)
    assert merged['surface'] == '蓝船' and not report.unsettled()
"""
    subprocess.run([sys.executable, '-B', '-I', '-X', 'utf8', '-c', script, os.environ['REVIEW_FS10_SRC'],
                    str(tmp_path / 'copy/knowledge.sqlite')], check=True, cwd=tmp_path, timeout=30)
    newer_local, newer_receipt = submit(tmp_path / 'copy', 9)
    newer_receipt['assigned'].update(n2='row2', i1='alias2')
    assert mapping.apply_receipt(repo, newer_local, newer_receipt, **scope)['changed'] == 0
    assert mapping.apply_receipt(repo, newer_local, newer_receipt, **scope)['replayed']
    assert mapping.bound_ids(repo, **scope)['items'] == {'alias': 'alias2'}
    assert mapping.bound_ids(repo, **scope)['nodes'] == {'subject': 'subject1', 'row': 'row2'}
    assert repo.store.node('row', 1).payload['text'] == '海边'
    assert repo.store.node('row').payload['text'] == '北岸'
    assert not repo.store.conn.execute("SELECT 1 FROM sync_state WHERE canonical_id='row1'").fetchone()
    with pytest.raises(ValueError, match='过期'):
        mapping.apply_receipt(repo, local, receipt, **scope)
    assert mapping.bound_ids(repo, **scope)['nodes']['row'] == 'row2'


def test_official_push_and_repeated_native_pull_do_not_duplicate_submitted_nodes(staged, tmp_path):
    repo, mapping, scope, _, receipt, _ = staged
    import share_push
    src = Path(os.environ['REVIEW_FS10_SRC'])
    packet, = share_push.build(tmp_path / 'frozen', tmp_path / 'copy/knowledge.sqlite',
                               src / 'finesub/llm/knowledge/share/exchange.py')['packages']
    local = dict(packet['local'], team_id=scope['team_id'])
    assert packet['bundle']['nodes'][0]['payload'] == repo.store.node('subject').payload

    def official(script, data):
        code = 'import json, sys\nsys.path.insert(0, sys.argv[1])\n' + script
        return subprocess.run([sys.executable, '-B', '-I', '-X', 'utf8', '-c', code, src], cwd=tmp_path,
                              input=json.dumps(data), check=True, capture_output=True,
                              timeout=30, encoding='utf-8').stdout

    approved = json.loads(official("""
from finesub.llm.knowledge.share.server import ShareService
service = ShareService('server', maintainer_token='test-only')
try:
    queue = service.push(service.register()['token'], json.load(sys.stdin))
    lease, = service.lease('test-only')['items']
    verdict = service.verdict('test-only', queue_id=queue['queue_id'], lease_token=lease['lease_token'],
                              expected_version=lease['verdict_version'], verdict='approve', override='test-only')
    print(json.dumps(dict(assigned=verdict['assigned'], snapshot=service.snapshot(), queue_id=queue['queue_id'])))
finally:
    service.close()
""", packet['bundle']))
    snapshot = approved.pop('snapshot')
    scope['corpus_id'] = snapshot['corpus_id']
    receipt.update(**approved, corpus_id=scope['corpus_id'], server_rev=snapshot['server_rev'],
                   idempotency_key=local['idempotency_key'], digest=local['bundle_digest'])
    with repo.store.begin('user') as tx:
        tx.update_node('subject', payload={**repo.store.node('subject').payload, 'surface': '本地新名'})
        tx.update_item('alias', value='本地新别名')
    result = mapping.apply_receipt(repo, local, receipt, **scope)
    assert result['changed'] == 2 and result['unchanged'] == 1
    official("""
from finesub.llm.knowledge.node.store import KnowledgeStore
from finesub.llm.knowledge.share.sync import apply_snapshot
snapshot = json.load(sys.stdin)
with KnowledgeStore('copy/knowledge.sqlite') as store:
    for _ in range(2):
        pull = apply_snapshot(store, snapshot, remote=snapshot['corpus_id'])
        assert pull.created_nodes == pull.created_items == pull.created_memberships == 0
        assert len(store.subjects()) == len(store.children('subject')) == len(store.items_of('subject')) == 1
        assert store.node('subject').payload['surface'] == '本地新名'
        assert store.items_of('subject')[0].value == '本地新别名'
""", snapshot)
    assert mapping.bound_ids(repo, **scope)['nodes']['row'] == receipt['assigned']['n2']
    assert mapping.apply_receipt(repo, local, receipt, **scope)['replayed']


@pytest.mark.parametrize('fields', [{}, {'native_names': [], 'reading': '', 'section_order': []}])
def test_push_preserves_missing_and_explicit_empty_fields_without_weakening_receipt_checks(staged, tmp_path, fields):
    from finesub.llm.knowledge.node.model import digest
    import share_push

    repo, mapping, scope, _, receipt, _ = staged
    head = dict(repo.store.node('subject').payload)
    head.pop('section_order')
    head.update(fields)
    with repo.store.begin('user') as tx:
        tx.update_node('subject', payload=head)
    packet, = share_push.build(tmp_path / 'wire', tmp_path / 'copy/knowledge.sqlite',
                               Path(os.environ['REVIEW_FS10_SRC']) / 'finesub/llm/knowledge/share/exchange.py')['packages']
    local = dict(packet['local'], team_id=scope['team_id'])
    assert packet['bundle']['nodes'][0]['payload'] == head
    assert local['value_hashes']['n1'] == digest(head)
    receipt.update(base_rev=local['base_rev'], idempotency_key=local['idempotency_key'], digest=local['bundle_digest'])
    mapping.apply_receipt(repo, local, receipt, **scope)
    different = dict(head, reading='别的读音')
    repo.store.conn.execute('UPDATE sync_state SET last_pulled_payload_hash=? WHERE local_id=?',
                            (digest(different), 'subject'))
    with pytest.raises(ValueError, match='已有绑定'):
        mapping.apply_receipt(repo, local, receipt, **scope)


def test_unknown_or_stale_mapping_is_atomic(staged):
    repo, mapping, scope, local, receipt, _ = staged
    for changes in [{'status': 'pending'}, {'status': 'approved'}, {'team_id': 'other'},
                    {'corpus_id': 'corpus02'}, {'queue_id': 0}, {'server_rev': True},
                    {'idempotency_key': 'different'}, {'digest': '0' * 64}, {'base_rev': 3},
                    {'assigned': {'n1': 'subject1'}},
                    {'assigned': dict(receipt['assigned'], i2='extra')},
                    {'assigned': dict(receipt['assigned'], n2='subject1')}]:
        with pytest.raises(ValueError):
            mapping.apply_receipt(repo, local, {**receipt, **changes}, **scope)
    for changes in [{'source_id': 'other'}, {'item_owners': {'i1': 'n2'}},
                    {'value_hashes': dict(local['value_hashes'], n2='0' * 64)}]:
        with pytest.raises(ValueError):
            mapping.apply_receipt(repo, {**local, **changes}, receipt, **scope)
    with pytest.raises(ValueError, match='原投稿知识库'):
        mapping.apply_receipt(repo, dict(local, source_id='other'), receipt, **dict(scope, source_id='other'))
    assert not repo.store.conn.execute('SELECT * FROM sync_state').fetchall()
    assert repo.store.items_of('subject')[0].canonical_item_id is None
    assert repo.store.node('subject').canonical_id is None


def test_no_team_can_reassign_existing_bindings(staged):
    repo, mapping, scope, local, receipt, _ = staged
    mapping.apply_receipt(repo, local, receipt, **scope)
    for team, corpus in [('team-2', 'corpus01'), ('team-1', 'corpus02'), ('team-2', 'corpus02')]:
        with pytest.raises(ValueError):
            mapping.apply_receipt(repo, dict(local, team_id=team), dict(receipt, team_id=team, corpus_id=corpus),
                                  **dict(scope, team_id=team, corpus_id=corpus))
    for changes in [{'n1': 'different'}, {'n2': 'different'}, {'i1': 'different'}]:
        newer = dict(receipt, server_rev=9, assigned=dict(receipt['assigned'], **changes))
        with pytest.raises(ValueError):
            mapping.apply_receipt(repo, local, newer, **scope)
    assert mapping.bound_ids(repo, **scope)['nodes']['subject'] == 'subject1'


def test_preexisting_native_remote_is_not_claimed_by_the_hub(staged):
    repo, mapping, scope, local, receipt, _ = staged
    conn = repo.store.conn
    conn.execute("UPDATE node_versions SET canonical_id='row1' WHERE local_id='row'")
    conn.execute("INSERT INTO sync_state(remote, canonical_id, local_id) VALUES ('corpus01','row1','row')")
    with pytest.raises(ValueError, match='已有绑定'):
        mapping.apply_receipt(repo, local, receipt, **scope)
    assert not mapping.bound_ids(repo, **scope)['nodes']
    assert repo.store.node('subject').canonical_id is None
    assert conn.execute('SELECT COUNT(*) FROM sync_state').fetchone()[0] == 1


def test_unassigned_item_is_not_fabricated(staged):
    repo, mapping, scope, local, receipt, _ = staged
    receipt = deepcopy(receipt)
    del receipt['assigned']['i1']
    result = mapping.apply_receipt(repo, local, receipt, **scope)
    assert result['items'] == 0 and repo.store.items_of('subject')[0].canonical_item_id is None
