"""A multi-source decision must account for each conflicting value separately."""
from copy import deepcopy
import io
from pathlib import Path

import pytest

from app import merge_engine, native


PROFILE = 'finesub-0.6.0'
PATH = 'common/蓝舟.md'
BASE = '# 蓝舟\n海边小船。\n## 档案\n- [颜色] 红色\n- [年份] 2020\n## 术语\n- boat | 船 | 小舟 | 渡船\n'
SOURCE = ('# 蓝舟\n节目吉祥物。\n## 档案\n- [颜色] 蓝色\n- [年份] 2021\n'
          '- [更正] 档案原记为 2020，正式更正为 2021\n## 术语\n- boat | 小船 | 轻舟 | 渡船\n')


def _unit():
    docs = []
    for code, text in [('S1', SOURCE), ('S2', SOURCE.replace('蓝色', '白色'))]:
        (doc,), _ = merge_engine.parse_source_upload('蓝舟.md', text.encode(), profile=PROFILE)
        docs.append({**doc, 'source_id': code, 'source_code': code, 'label': code,
                     'content': doc['raw_content']})
    unit, = merge_engine.build_merge_units({PATH: {'content': BASE}}, docs, PROFILE)
    assert {c['key'] for c in unit['conflicts']} == {'简介', '颜色', '年份', 'boat'}
    return unit


def _operations(unit):
    result = {}
    for c in unit['conflicts']:
        key = c['key']
        result[key] = {
            'op': 'set_intro' if key == '简介' else 'update_row',
            'section': c['section'], 'match_key': key,
            'evidence_ids': [o['evidence_ids'][0] for o in c['options']],
            'body': {'颜色': '[颜色] 红色、蓝色、白色', '年份': '[年份] 2021',
                     '简介': '海边小船是节目吉祥物。', 'boat': 'boat | 小船 | 小舟、轻舟 | 渡船'}[key],
            'conflict_note': {'年份': '更正记录确认正式年份为 2021',
                              'boat': '沿用成员资料中更具体的译名并合并别名'}.get(key, '各资料互补，合并保留'),
        }
    result['年份']['evidence_ids'].append('S1:L6')
    return result


def _apply(unit, ops):
    return merge_engine.apply_ai_proposal(unit, {'operations': ops, 'confidence': 1}, PROFILE)


def test_cited_corrections_and_complementary_facts_resolve_their_own_conflicts():
    unit = _unit()
    edits = _operations(unit)
    original = deepcopy(unit)
    applied = _apply(unit, list(edits.values()))
    assert not applied['validation_errors'] and not applied['unresolved_choices']
    assert unit == original
    for edit in edits.values():
        assert edit['body'] in applied['rendered']
        row, = [p for p in applied['line_provenance'] if p['body'] == edit['body']]
        assert row['evidence_ids'] == edit['evidence_ids']
        assert row['conflict_note'] == edit['conflict_note']
    assert all(p['synthesis'] != 'conflict_default' for p in applied['line_provenance'])
    partial = _apply(unit, [edits['年份']])
    assert {c['key'] for c in partial['unresolved_choices']} == {'简介', '颜色', 'boat'}


@pytest.mark.parametrize('change', [
    None, {'conflict_note': ''}, {'op': 'append_row'},
    {'body': '[年份] 2030'}, {'body': '[年份] 2022', 'confidence': 1},
    {'evidence_ids': ['S1:L5', 'S2:L5']},  # Two sources, one alternative.
    {'evidence_ids': ['B:L4', 'S1:L4']},   # Valid ids for another field.
])
def test_empty_unrelated_or_unsubstantiated_operations_never_clear_pending_choices(change):
    unit = _unit()
    ops = [{**_operations(unit)['年份'], **change}] if change is not None else []
    pending = _apply(unit, ops)['unresolved_choices']
    assert len(pending) == len(unit['conflicts'])
    assert all(c['requires_human_choice'] for c in pending)


def test_each_manual_option_must_quote_the_matching_original_value():
    unit = _unit()
    conflict = next(c for c in unit['conflicts'] if c['key'] == '颜色')
    choice = {'op': 'conflict_choice', **deepcopy(conflict), 'summary': '颜色需要确认'}
    pending = _apply(unit, [*_operations(unit).values(), choice])['unresolved_choices']
    assert len(pending) == 1 and pending[0]['options'] == conflict['options']
    assert pending[0]['summary'] == '颜色需要确认'
    for changes in ({'evidence_ids': ['S1:L4']}, {'evidence_ids': ['B:L5']},
                    {'body': '[颜色] 绿色'}, {'evidence_ids': [[]]}):
        forged = deepcopy(choice)
        forged['options'][0].update(changes)
        with pytest.raises(ValueError, match='conflict_choice'):
            _apply(unit, [forged])
    for changes in ({'options': choice['options'][:-1]}, {'key': '年份'}, {'section': '背景'}):
        with pytest.raises(ValueError, match='conflict_choice'):
            _apply(unit, [{**choice, **changes}])


def test_update_cannot_use_a_match_hint_to_overwrite_an_unrelated_field():
    unit = _unit()
    with pytest.raises(ValueError, match='原标签'):
        _apply(unit, [{**_operations(unit)['年份'], 'body': '[新字段] 2021'}])


def test_resolution_cannot_hide_a_duplicate_or_overwrite_an_unrelated_row():
    unit = _unit()
    edits = _operations(unit)
    with pytest.raises(ValueError, match='对应原文'):
        _apply(unit, [*edits.values(), {'op': 'update_row', 'section': '档案',
                                        'body': '[更正] 替换说明', 'evidence_ids': ['B:L4']}])
    duplicate = {'op': 'append_row', 'section': '档案', 'body': '[年份] 2020', 'evidence_ids': ['B:L5']}
    pending = _apply(unit, [*edits.values(), duplicate])['unresolved_choices']
    assert [c['key'] for c in pending] == ['年份']


def test_manual_edits_retain_quotes_for_chosen_values_and_synthesized_facts():
    unit = _unit()
    reviewed = '# 蓝舟\n节目吉祥物。\n## 档案\n- [颜色] 三色\n- [年份] 2021\n## 术语\n- boat | 小船 | 轻舟 | 渡船\n'
    rows = merge_engine.reviewed_provenance(reviewed, unit['line_provenance'], unit['conflicts'],
                                            category='common', profile=PROFILE)
    evidence = {p['body']: set(p['evidence_ids']) for p in rows}
    assert evidence == {'节目吉祥物。': {'S1:L2', 'S2:L2'}, '[颜色] 三色': {'B:L4', 'S1:L4', 'S2:L4'},
                        '[年份] 2021': {'S1:L5', 'S2:L5'}, 'boat | 小船 | 轻舟 | 渡船': {'S1:L8', 'S2:L8'}}


def test_local_runner_compiles_verified_correction_as_usable_bundle(tmp_path, monkeypatch):
    from test_nonoka_slots import NONOKA_SRC, _has_nonoka_fixture

    if not _has_nonoka_fixture():
        pytest.skip('Requires local Nonoka 0.10.0 finesub-knowledge fixture')
    monkeypatch.syspath_prepend(str(Path(__file__).resolve().parents[2] / 'scripts'))
    import local_runner
    import nonoka_slots

    profile = 'finesub-0.9.0'
    team = tmp_path / 'team.zip'
    base = '# 蓝舟\n海边小船。\n## 档案\n- [年份] 2020\n- [颜色] 蓝色\n'
    team.write_bytes(native.build_nonoka_bundle(profile, {PATH: {'content': base}}, src=NONOKA_SRC)[0])
    personal = tmp_path / 'private'
    incoming = '# 蓝舟\n海边小船。\n## 档案\n- [年份] 2021\n- [更正] 正式年份从 2020 更正为 2021\n'
    native.verify(profile, {PATH: {'content': incoming}}, src=NONOKA_SRC, target=personal, compact_store=True)

    class Provider(local_runner.RunnerProvider):
        def invoke(self, task, repair_errors=None):
            conflict, = task['conflicts']
            assert conflict['key'] == '年份'
            ids = [o['evidence_ids'][0] for o in conflict['options']]
            ids += [e for e, row in task['evidence_pool'].items() if '[更正]' in row['text']]
            return {'operations': [{
                'op': 'update_row', 'section': '档案', 'match_key': '年份', 'body': '[年份] 2021',
                'evidence_ids': ids, 'conflict_note': '采用正式更正记录中的年份',
            }]}, {}

    out = tmp_path / 'merged.zip'
    result = local_runner.run_local_merge(team, personal, provider=Provider(), model_scope='all',
                                          finesub_src=NONOKA_SRC, out_bundle=out)
    assert result['ai']['ai_processed'] == 1 and not result['ai']['unresolved_conflicts']
    manifest, raw = nonoka_slots.verify_nonoka_bundle(out)
    assert not manifest['release']['unresolved_merge']
    content = nonoka_slots._load_bundle_docs(io.BytesIO(raw))[PATH]
    assert '[年份] 2021' in content and '[年份] 2020' not in content
    assert '[颜色] 蓝色' in content and '[更正]' in content
