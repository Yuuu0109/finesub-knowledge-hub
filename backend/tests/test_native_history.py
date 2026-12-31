"""Real FineSub engine against synthetic, disposable SQLite stores."""
import os
from pathlib import Path

import pytest

from app.native_history import apply_documents


SRC = os.getenv('REVIEW_FS10_SRC')
pytestmark = pytest.mark.skipif(not SRC, reason='Requires the pinned standalone FineSub src')
PATH = 'common/云岸.md'
DOC = '# 云岸\n合成场景。\n## 档案\n- [本名] 云岸\n- [别名] 云岸镇\n## 背景\n- [天气] 晴\n'
OLD = '# 云岸\n合成场景。\n\n## 档案\n本名: 云岸\n别名: 云岸镇\n类型: 梗\n'


@pytest.fixture
def repo(tmp_path, monkeypatch):
    monkeypatch.syspath_prepend(str(Path(SRC).resolve()))
    from finesub.llm.knowledge.node.repo import KnowledgeRepo

    root = tmp_path / 'stage'
    try:
        yield KnowledgeRepo.open(root, auto_import=False)
    finally:
        KnowledgeRepo.forget(root)


def docs(content=DOC, kind='其他'):
    return {PATH: dict(content=content, kind=kind)}


def test_import_delta_keeps_native_history_and_original_writer(repo):
    from finesub.llm.knowledge.node.edit import edit_subject
    from finesub.llm.knowledge.node.human_marks import ack_lines
    from finesub.llm.knowledge.node.signals import book_event

    store = repo.store
    assert apply_documents(repo, docs())['created'] == 1
    ident = repo.resolve('云岸镇').subject_id
    child = next(m.child_id for m in store.children(ident) if m.section == '背景')
    assert not store.conn.execute('SELECT * FROM evidence').fetchall()
    # A real user edit still gets its own evidence and can be acknowledged.
    person = DOC.replace('晴', '小雨')
    edit_subject(repo, store.node(ident), person, refresh=False)
    assert store.conn.execute('SELECT * FROM evidence WHERE evidence_kind="user"').fetchall()
    apply_documents(repo, docs(), previous=docs(person))
    assert ack_lines(store, ident)
    with store.begin('import') as tx:
        tx.create_item('hidden', child, 'misheard', '天气', exact_enabled=False,
                       fuzzy_enabled=True, requires_subject_context=True, min_mora=4)
    book_event(store, dict(kind='injected', subject_id=ident, node_id=child, rev=repo.rev, algo_version='demo'))
    before = repo.rev
    tables = ('events', 'evidence', 'line_acks', 'item_versions')

    def rows(table):
        return [tuple(r) for r in store.conn.execute(f'SELECT * FROM {table} ORDER BY rowid')]

    saved = {table: rows(table) for table in tables}
    new = docs(DOC.replace('晴', '阴'), '游戏')
    assert apply_documents(repo, new, previous=docs())['updated'] == 1
    assert repo.resolve('云岸镇').subject_id == ident
    assert store.node(ident).payload['entry_type'] == '游戏'
    assert store.node(child, before).payload['text'] == '晴'
    assert store.node(child).payload['text'] == '阴'
    assert saved == {table: rows(table) for table in tables}
    assert {r[0] for r in store.conn.execute('SELECT kind FROM revisions WHERE rev > ?', (before,))} == {'import'}
    after = repo.rev
    assert apply_documents(repo, new, previous=new)['unchanged'] == 1
    assert apply_documents(repo, new)['unchanged'] == 1
    assert repo.rev == after


def test_only_explicit_removals_retire_and_restore_keeps_history(repo):
    private = {'common/私有.md': dict(content=DOC.replace('云岸', '私有'))}
    apply_documents(repo, docs() | private)
    old = repo.rev
    ident = repo.resolve('云岸').subject_id
    other = repo.resolve('私有').subject_id
    apply_documents(repo, {}, previous=docs())
    assert repo.rev == old
    assert apply_documents(repo, {}, previous=docs(), allow_delete=True)['retired'] == 1
    assert not repo.resolve('云岸')
    assert repo.resolve('私有').subject_id == other
    assert apply_documents(repo, docs(), previous={}, allow_delete=True)['created'] == 1
    assert repo.resolve('云岸') and repo.store.node(ident, old).payload['surface'] == '云岸'
    assert repo.resolve('私有').subject_id == other


def test_filtered_merge_preserves_private_children_and_hidden_sections(repo):
    source = DOC.replace('## 背景', '- [收录范围] 个人备注\n## 背景') + '## 私有\n私有记录\n'
    apply_documents(repo, docs(source))
    ident = repo.resolve('云岸').subject_id
    store = repo.store
    hidden = []
    with store.begin('user') as tx:
        tx.update_node(ident, visibility='shareable')
        for edge in store.children(ident):
            child = store.node(edge.child_id)
            if child.payload['text'] in ('个人备注', '私有记录'):
                hidden.append(child)
            else:
                tx.update_node(child.local_id, visibility='shareable')
    assert len(hidden) == 2
    apply_documents(repo, docs(DOC.replace('晴', '大雨')), preserve_private=True)
    assert '大雨' in repo.entry_text(ident)
    assert all(store.node(c.local_id) == c for c in hidden)
    assert all(c.payload['text'] in repo.entry_text(ident) for c in hidden)
    with store.begin('user') as tx:
        tx.update_node(ident, visibility='local')
    with pytest.raises(ValueError, match='私有条目同名'):
        apply_documents(repo, docs(), preserve_private=True)


def test_key_and_alias_collision_leave_base_intact(repo):
    apply_documents(repo, docs())
    rev = repo.rev
    with pytest.raises(ValueError, match='exists'):
        apply_documents(repo, {'streamer/云岸镇.md': dict(content='# 云岸镇\n合成资料。\n## 档案\n- [本名] 云岸镇\n')})
    assert repo.rev == rev and len(repo.subjects()) == 1


def test_reject_new_alias_of_an_unlisted_entry(repo):
    apply_documents(repo, docs())
    second = DOC.replace('云岸', '青山').replace('青山镇', '云岸镇')
    with pytest.raises(ValueError, match='名称或别名冲突'):
        apply_documents(repo, {'common/青山.md': dict(content=second)})


def test_logical_path_for_long_title_is_independent_of_rendered_filename(repo):
    from finesub.llm.knowledge.node.repo import rendered_file_name

    title = '云' * 81
    path = f'common/{title}.md'
    first = {path: dict(content=f'# {title}\n合成简介。\n')}
    apply_documents(repo, first)
    node = repo.subjects()[0]
    assert rendered_file_name(node) == node.local_id + '.md'
    apply_documents(repo, {path: dict(content=f'# {title}\n简介更新。\n')}, previous=first)
    assert repo.store.node(node.local_id).payload['intro'] == '简介更新。'


def test_reject_change_to_shared_node_under_unselected_entry(repo):
    other = {'common/青山.md': dict(content='# 青山\n合成简介。\n')}
    apply_documents(repo, docs() | other)
    ident = repo.resolve('云岸').subject_id
    shared = next(m.child_id for m in repo.store.children(ident) if m.section == '背景')
    with repo.store.begin('import') as tx:
        tx.create_membership('other', repo.resolve('青山').subject_id, shared, '背景', 0)
    with pytest.raises(ValueError, match='未选择'):
        apply_documents(repo, docs(DOC.replace('晴', '雨')))


def test_reject_stale_base_missing_entry_and_malformed_edits(repo):
    with pytest.raises(ValueError, match='缺少条目'):
        apply_documents(repo, {}, previous=docs(), allow_delete=True)
    apply_documents(repo, docs())
    rev = repo.rev
    with pytest.raises(ValueError, match='回读'):
        apply_documents(repo, {}, previous=docs(DOC.replace('晴', '雨')), allow_delete=True)
    with pytest.raises(ValueError, match='标题'):
        apply_documents(repo, docs(DOC.replace('云岸', '青山')))
    with pytest.raises(ValueError, match='四列'):
        apply_documents(repo, docs(DOC.replace('晴', 'Rain|雨|别名')))
    assert repo.rev == rev


def test_old_profile_alias_and_fact_round_trip(repo):
    apply_documents(repo, docs(OLD, '梗'))
    ident = repo.resolve('云岸镇').subject_id
    assert repo.store.node(ident).payload['entry_type'] == '梗'
    apply_documents(repo, docs(OLD.replace('云岸镇', '云岸市'), '梗'))
    assert repo.resolve('云岸市').subject_id == ident
    assert repo.resolve('云岸镇') is None


def test_preserve_imported_fact_history(repo, tmp_path):
    from finesub.llm.knowledge.node.repo import KnowledgeRepo

    root = tmp_path / 'legacy'
    (root / 'common').mkdir(parents=True)
    (root / PATH).write_bytes(OLD.encode())
    legacy = KnowledgeRepo.open(root)
    try:
        ident = legacy.resolve('云岸镇').subject_id
        facts = [legacy.store.node(m.child_id) for m in legacy.store.children(ident)]
        assert all(f.kind == 'fact' for f in facts) and len(facts) == 3
        before = legacy.rev
        apply_documents(legacy, docs(OLD.replace('梗', '游戏'), '游戏'))
        assert legacy.resolve('云岸镇').subject_id == ident
        assert legacy.store.node(facts[0].local_id) == facts[0]
        assert legacy.store.node(facts[-1].local_id, before) is not None
        assert '类型: 游戏' in legacy.entry_text(ident)
    finally:
        KnowledgeRepo.forget(root)


@pytest.mark.parametrize('replacement', ['replace', 'line', 'subject'])
def test_cloud_retire_hidden_associations_with_replaced_or_removed_rows(repo, replacement):
    before = DOC + '- Alpha|阿尔法|旧别名|旧术语\n- Beta|贝塔||保留术语\n- Gamma|伽马||关联目标\n'
    apply_documents(repo, docs(before))
    store = repo.store
    ident = repo.resolve('云岸').subject_id

    def terms():
        return {n.payload['surface']: n.local_id for edge in store.children(ident)
                if (n := store.node(edge.child_id)).kind == 'term'}

    ids = terms()
    old, survivor, target = ids['Alpha'], ids['Beta'], ids['Gamma']
    note = next(m.child_id for m in store.children(ident) if store.node(m.child_id).payload.get('label') == '天气')
    with store.begin('import') as tx:
        tx.create_item('old', old, 'misheard', '甲误听', fuzzy_enabled=True)
        tx.create_item('kept', survivor, 'misheard', '乙误听', fuzzy_enabled=True)
        tx.create_item('note', note, 'misheard', '笔记误听', fuzzy_enabled=True)
        tx.create_link('outgoing', old, 'see_also', target)
        tx.create_link('incoming', survivor, 'see_also', old)
        tx.create_link('unchanged', survivor, 'see_also', target)
        tx.create_link('note-edge', note, 'see_also', target)
    rev = repo.rev
    after = before.replace('- Alpha|阿尔法|旧别名|旧术语\n',
                           '- Delta|德尔塔|新别名|另一术语\n' if replacement == 'replace' else '')
    after = after.replace('[天气] 晴', '[交通] 步行')
    current = {} if replacement == 'subject' else docs(after)
    apply_documents(repo, current, previous=docs(before), allow_delete=True)
    assert store.node(old, rev).payload['surface'] == 'Alpha'
    assert any(i.value == '甲误听' for i in store.items_of(old, rev))
    assert store.links_from(old, rev) and store.links_to(old, rev)
    assert store.node(old) is None and not store.items_of(old)
    assert not store.links_from(old) and not store.links_to(old)
    assert not store.items_of(note) and not store.links_from(note)
    if replacement == 'subject':
        assert not store.node(survivor) and not store.items_of(survivor) and not store.links_from(survivor)
    else:
        assert terms()['Beta'] == survivor and terms()['Gamma'] == target
        assert [i.item_id for i in store.items_of(survivor)] == ['kept']
        assert [edge.link_id for edge in store.links_from(survivor)] == ['unchanged']
        if replacement == 'replace':
            new = terms()['Delta']
            assert new != old and [i.value for i in store.items_of(new)] == ['新别名']
            assert not store.links_from(new) and not store.links_to(new)
        edited = docs(after.replace('保留术语', '更新了说明'))
        apply_documents(repo, edited, previous=current, allow_delete=True)
        assert terms()['Beta'] == survivor
        assert [i.item_id for i in store.items_of(survivor)] == ['kept']
        assert [edge.link_id for edge in store.links_from(survivor)] == ['unchanged']


def test_cloud_deleting_a_parent_does_not_retire_a_shared_line(repo):
    other = {'common/另一条.md': dict(content='# 另一条\n合成场景。\n## 背景\n- [天气] 晴\n')}
    apply_documents(repo, docs() | {'common/另一条.md': dict(content='# 另一条\n合成场景。\n## 背景\n')})
    first, second = (repo.resolve(title).subject_id for title in ('云岸', '另一条'))
    shared = next(m.child_id for m in repo.store.children(first) if m.section == '背景')
    with repo.store.begin('import') as txn:
        txn.create_membership('second-edge', second, shared, '背景', 0)
        txn.create_item('shared-item', shared, 'misheard', '晴', fuzzy_enabled=True)
    apply_documents(repo, other, previous=docs() | other, allow_delete=True)
    assert repo.store.node(first) is None
    assert [m.parent_id for m in repo.store.parents(shared)] == [second]
    assert [i.item_id for i in repo.store.items_of(shared)] == ['shared-item']
