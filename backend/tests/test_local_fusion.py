"""Synthetic desktop plans, isolated from review storage and provider credentials."""
import json
import os
from pathlib import Path
import subprocess
import sys

import pytest

from app import local_fusion, native, native_probe


def doc(title, rows='', kind='游戏', intro='合成资料。', category='common'):
    return {'path': f'{category}/{title}.md', 'kind': kind, 'body': f'# {title}\n{intro}\n{rows}'}


def test_desktop_import_needs_no_service_dependencies():
    command = ('from app.local_fusion import plan\n'
               'base = {"path": "common/a.md", "body": "# a\\nA\\n"}\n'
               'new = dict(base, body=base["body"] + "## B\\n- C\\n")\n'
               'assert plan([base], [new])["merged"] == 1')
    subprocess.run([sys.executable, '-B', '-E', '-S', '-c', command], check=True,
                   cwd=Path(__file__).resolve().parents[1], env={
                       k: v for k, v in os.environ.items() if not k.startswith('REVIEW_')})


def test_keeps_unique_documents_and_merges_only_new_information():
    base = doc('星', '## 档案\n- [原有] 一\n## 术语\n- 星 | 星星 | 星光 | 名称\n')
    extra = doc('星', '## 档案\n- [追加] 二\n## 术语\n- 星 | 星星 | 星辰 | 名称\n')
    unchanged = doc('云')
    added = doc('月', '## 背景\n- 独有内容\n## 元数据\n最近更新日期：2026-01-01\n')
    plan = local_fusion.plan([base, unchanged, doc('海')], [added, unchanged, extra])
    assert not plan['conflicts'] and plan['modelResolved'] == 0
    assert plan['added'] == plan['identical'] == plan['merged'] == 1
    merged, *rest = plan['documents']
    assert rest == [unchanged, doc('海'), added]
    assert '[原有] 一' in merged['body'] and '[追加] 二' in merged['body']
    assert '星光、星辰' in merged['body']
    assert '[追加]' not in base['body']
    again = local_fusion.plan(plan['documents'], [added, unchanged, extra])
    assert again['documents'] == plan['documents'] and again['identical'] == 3


def test_different_names_never_leak_evidence_into_same_path_or_replace_new_sources():
    base = doc('月湾', '## 档案\n- [别名] 海湾\n- [生日] 一月\n')
    changed = doc('月湾', '## 档案\n- [生日] 二月\n')
    alias = doc('海湾', '## 档案\n- [特征] 另一条目独有\n')
    similar = doc('月-湾', '## 档案\n- [特征] 另一条目独有\n')
    cross = doc('月湾', '## 档案\n- [特征] 另一条目独有\n', category='streamer', kind='')
    plan = local_fusion.plan([base], [alias, changed, similar, cross])
    assert plan['documents'] == [base, alias, similar, cross]
    assert plan['added'] == 3
    assert any(alias['path'] in message and base['path'] in message for message in plan['warnings'])
    assert any(cross['path'] in message and base['path'] in message for message in plan['warnings'])
    assert not any(similar['path'] in message for message in plan['warnings'])
    assert set(plan['conflicts']) == {base['path']}
    task = plan['conflicts'][base['path']]['task']
    assert {e['raw_path'] for e in task['evidence_pool'].values()} == {base['path']}
    assert '另一条目独有' not in json.dumps(task, ensure_ascii=False)


@pytest.mark.parametrize('before,after', [
    (doc('X'), doc('x')),
    (doc('星'), doc('星', kind='人物')),
    (doc('星', '## 档案\n- [本名] 甲\n'), doc('星', '## 档案\n- [本名] 乙\n')),
    (doc('星', '## 档案\n- 本名：原文\n'), doc('星', '## 档案\n- 本名：变更\n')),
])
def test_preserves_homonyms_and_legacy_identity_fields_for_human_choice(before, after):
    plan = local_fusion.plan([before], [after], {before['path']: {'operations': []}})
    assert plan['documents'] == [before] and plan['modelResolved'] == 0
    item = plan['conflicts'][before['path']]
    assert item['base'] == before and item['incoming'] == after and item['reason']
    assert 'task' not in item and 'suggested' not in item


def test_local_runner_proposal_reuses_cloud_evidence_and_checks():
    before = doc('星', '## 档案\n- [生日] 一月\n- [原有] 保留\n')
    after = doc('星', '## 档案\n- [生日] 二月\n- [新增] 保留\n')
    path = before['path']

    def plan(proposal=None):
        return local_fusion.plan([before], [after], {path: proposal})

    conflict = plan()['conflicts'][path]
    task = conflict['task']
    assert task['category_rules'] and task['bucket'] == 'field_conflict'
    assert task['target_path'] == path and task['profile'] == local_fusion.PROFILE
    assert '[原有] 保留' in conflict['suggested']['body'] and '[新增] 保留' in conflict['suggested']['body']
    options = task['conflicts'][0]['options']
    ids = [o['evidence_ids'][0] for o in options]
    op = {'op': 'update_row', 'section': '档案', 'match_key': '生日', 'body': '[生日] 二月',
          'evidence_ids': ids, 'conflict_note': '导入库已核对'}
    for proposal in [
        {'operations': []}, {'operations': [{'op': 'delete_entry'}]},
        {'operations': [dict(op, evidence_ids=['fake'])]},
        {'operations': [dict(op, evidence_ids=ids[:1])]},
        {'operations': [op], 'entity_decision': {'verdict': 'uncertain'}},
        {'operations': [op], 'entity_decision': {'verdict': 'distinct'}},
        {'operations': [op], 'entity_decision': {'verdict': 'same_entity', 'canonical_title': '星星'}},
        {'operations': [op], 'entity_decision': {'verdict': 'same_entity', 'absorb_titles_as_aliases': ['其他']}},
    ]:
        pending = plan(proposal)
        assert pending['documents'] == [before] and path in pending['conflicts']
        assert pending['modelResolved'] == 0
    resolved = plan({'operations': [op]})
    assert not resolved['conflicts'] and resolved['modelResolved'] == 1 and resolved['merged'] == 0
    result = resolved['documents'][0]['body']
    assert '[生日] 二月' in result and '[生日] 一月' not in result
    assert '[原有] 保留' in result and '[新增] 保留' in result


def test_duplicate_entries_or_mismatched_headings_are_not_overwritten():
    with pytest.raises(ValueError, match='重名'):
        local_fusion.plan([], [doc('x'), doc('X')])
    with pytest.raises(ValueError, match='文件名'):
        local_fusion.plan([], [dict(doc('甲'), path='common/乙.md')])


def test_specific_type_fills_an_empty_index_even_without_body_changes():
    base = doc('月', kind='')
    specific = doc('月', kind='游戏')
    plan = local_fusion.plan([base], [specific])
    assert plan['documents'] == [specific] and plan['merged'] == 1


def test_name_collision_warnings_skip_existing_owners_and_styles_and_stop_at_three():
    original = [doc('星'), doc('月', '## 档案\n- [别名] 星\n')]
    assert not local_fusion.plan(original, [doc('星', category='style', kind='')])['warnings']
    sources = [doc(title, '## 档案\n- [别名] 星\n') for title in '金木水火']
    result = local_fusion.plan(original, sources)
    assert len(result['documents']) == 6 and not result['conflicts']
    assert result['warnings'] and '别名重复' in result['warnings'][0]
    changed = [doc(t, kind='人物') for t in '金木水火']
    homonyms = local_fusion.plan(sources, changed)
    assert len(homonyms['warnings']) == 3
    assert len(homonyms['conflicts']) == 4


def test_warn_about_a_new_alias_introduced_by_a_clean_merge():
    extra = doc('月', '## 档案\n- [别名] 星\n')
    result = local_fusion.plan([doc('星'), doc('月')], [extra])
    assert result['merged'] == 1 and len(result['warnings']) == 1
    assert all(f'common/{title}.md' in result['warnings'][0] for title in '星月')


def test_reclassification_history_does_not_block_unrelated_changes():
    original = doc('星', '## 元数据\n重分类理由：资料已归类\n')
    other = doc('月', '## 档案\n- [所属] 甲\n')
    plan = local_fusion.plan([original, doc('月')], [doc('星'), other])
    assert plan['conflicts'][original['path']]['base'] == original
    assert '[所属] 甲' in plan['documents'][1]['body'] and plan['merged'] == 1


def test_offline_preview_never_collapses_homonymous_terms(monkeypatch):
    monkeypatch.delenv('REVIEW_FS09_SRC', raising=False)
    base = doc('星', '## 术语\n- 光 | 星光 | | 第一个含义\n- 光 | 月光 | | 第二个含义\n')
    extra = doc('星', '## 档案\n- [所属] 甲\n')
    result = local_fusion.plan([base], [extra])
    assert result['documents'] == [base]
    assert result['conflicts'][base['path']]['incoming'] == extra


def test_isolated_worker_reuses_native_source_line_correction(monkeypatch):
    # Undo both process-wide bindings after exercising the isolated worker API.
    monkeypatch.setattr(native, 'configured', native.configured)
    monkeypatch.setattr(native, '_invoke', native._invoke)
    monkeypatch.setattr(native_probe, 'project_entry', lambda cat, text: {
        'intro': '合成资料。', 'rows': [{'line': 4, 'body': '一'}]})
    local_fusion.bind_local_engine()
    text = doc('星', '## 背景\n<!-- 私人说明 -->\n- 一\n')['body']
    view = native.project(local_fusion.PROFILE, [('common', text)])[('common', text)]
    assert view['rows'][0]['line'] == 5
    with pytest.raises(ValueError, match='只允许解析'):
        native.verify(local_fusion.PROFILE, {})


@pytest.mark.skipif(not native.configured(local_fusion.PROFILE), reason='Requires the pinned FineSub 0.9 source')
def test_native_alias_quoting_and_renderer_notes():
    before = doc('月湾', '## 角色\n- [角色一] 海 | 海 | 月/海 | 名称\n')
    after = doc('月湾', '## 角色\n- [角色一] 海 | 海 | 「山、海」 | 名称 <!-- 未核 -->\n')
    result = local_fusion.plan([before], [after])
    assert not result['conflicts'] and '月/海、「山、海」' in result['documents'][0]['body']
