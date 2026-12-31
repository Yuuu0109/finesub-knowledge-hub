"""Multi-source merge engine, zero-trust Runner lease/proposal guardrails, and QuickReview/Triage integration."""
import pytest

from app import compat
from app.db import MergeUnit, Session
from test_contributions import send, stamps
from test_workflow import approve, client, isolated_database, latest, publish, upload, zip_files


def _indexed_session(c, files):
    sid = c.post('/api/merge-sessions', json={'name': '汇总测试'}).json()['id']
    url = f'/api/merge-sessions/{sid}'
    source = c.post(url + '/sources', data={'label': '成员库'},
                    files={'file': ('source.zip', compat.make_zip(files), 'application/zip')})
    assert source.is_success, source.text
    assert c.post(url + '/index').is_success
    return url, c.get(url + '/units').json()['items']


def _propose(c, url, unit, verdict, **decision):
    result = c.post(f'{url}/units/{unit["id"]}/proposal', json={
        'unit_stamp': unit['unit_stamp'],
        'proposal': {'entity_decision': {'verdict': verdict, **decision}, 'operations': []},
    })
    assert result.is_success and result.json()['accepted'], result.text
    return result.json()['unit']


def _seed_baseline(admin_c):
    assert admin_c.put('/api/settings', json={'name': '汇总测试库', 'profile': 'finesub-0.6.0'}).is_success
    base_mygo = (
        '# MyGO!!!!!\n女子乐队企划。\n\n'
        '## 档案\n'
        '- [本名] MyGO!!!!!\n'
        '- [生日] 4月1日\n'
        '- [总库独有] 永不被删\n\n'
        '## 术语\n'
        '- 迷子 | 迷子 | 迷路 | 乐队粉丝常用称呼\n'
    )
    upload(admin_c, {'common/MyGO!!!!!.md': base_mygo})
    entry = latest(admin_c)
    approve(admin_c, entry)
    return publish(admin_c, [entry])


def test_multi_source_deterministic_bucketing_never_deletes_and_merges_term_aliases():
    admin_c = client()
    _seed_baseline(admin_c)

    ms = admin_c.post('/api/merge-sessions', json={'name': '12月三方库汇总'}).json()
    sid = ms['id']

    # Source 1: rendered ZIP with (a) additive update + term alias union for MyGO!!!!! (omits [总库独有]!),
    # (b) pure new entry, (c) conflicting [生日] on another shared entry
    src1_zip = compat.make_zip({
        'rendered/common/MyGO!!!!!.md': (
            '# MyGO!!!!!\n女子乐队企划。\n\n'
            '## 档案\n'
            '- [本名] MyGO!!!!!\n'
            '- [生日] 4月1日\n'
            '- [所属] BanG Dream\n\n'
            '## 术语\n'
            '- 迷子 | 迷子 | MyGO粉 | 乐队粉丝常用称呼\n'
        ),
        'rendered/common/纯新条目.md': '# 纯新条目\n新增的合成角色。\n\n## 档案\n- [本名] 纯新条目\n',
    })
    r1 = admin_c.post(f'/api/merge-sessions/{sid}/sources',
                      data={'label': '成员A库', 'contributor_name': '成员A', 'trust_tier': 'member_library'},
                      files={'file': ('member-a.zip', src1_zip, 'application/zip')})
    assert r1.status_code == 200, r1.text

    # Source 2: fuzzy alias/title duplicate ("MyGO.md") with conflicting birthday + raw unstructured note
    src2_zip = compat.make_zip({
        'rendered/common/MyGO.md': (
            '# MyGO\n女子乐队企划。\n\n'
            '## 档案\n'
            '- [本名] MyGO\n'
            '- [生日] 4月2日\n'
        ),
        '散落笔记.md': '零散记录：某场演出吉他手弹错了前奏，观众戏称名场面。',
    })
    r2 = admin_c.post(f'/api/merge-sessions/{sid}/sources',
                      data={'label': '成员B库', 'contributor_name': '成员B', 'trust_tier': 'member_library'},
                      files={'file': ('member-b.zip', src2_zip, 'application/zip')})
    assert r2.status_code == 200, r2.text

    # Source 3: CSV spreadsheet import
    csv_bytes = '角色名,分类,别名,配音\n海松,common,松松,山田\n'.encode('utf-8')
    r3 = admin_c.post(f'/api/merge-sessions/{sid}/sources',
                      data={'label': '角色表CSV', 'contributor_name': '整理人', 'trust_tier': 'member_library'},
                      files={'file': ('chars.csv', csv_bytes, 'text/csv')})
    assert r3.status_code == 200, r3.text

    # Source 4: public material ticket imported into the same merge session
    mat = admin_c.post('/api/materials/extract', json={
        'text': '{| class="wikitable"\n! 角色名 !! 别名 !! 所属\n|-\n| 蓝杉 || 杉杉 || 海风社\n|}',
        'attribution': '自制合成表 CC-BY-SA',
        'permitted': True,
    })
    assert mat.status_code == 200, mat.text
    r4 = admin_c.post(f'/api/merge-sessions/{sid}/sources',
                      data={'label': '公开资料', 'material_id': mat.json()['id'], 'trust_tier': 'untrusted_external'})
    assert r4.status_code == 200, r4.text

    indexed = admin_c.post(f'/api/merge-sessions/{sid}/index')
    assert indexed.status_code == 200, indexed.text
    units = admin_c.get(f'/api/merge-sessions/{sid}/units').json()['items']
    by_path = {u['target_path']: u for u in units}

    # Pure new entries from ZIP, CSV, and Wiki are ready without needing AI
    assert by_path['common/纯新条目.md']['bucket'] == 'pure_new'
    assert by_path['common/纯新条目.md']['ai_status'] == 'not_needed'
    assert by_path['common/海松.md']['bucket'] == 'pure_new'
    assert '[配音] 山田' in by_path['common/海松.md']['deterministic_draft']
    assert by_path['common/蓝杉.md']['bucket'] == 'pure_new'

    # Unstructured note lands in unstructured_note bucket needing AI
    assert by_path['common/散落笔记.md']['bucket'] == 'unstructured_note'
    assert by_path['common/散落笔记.md']['ai_status'] == 'pending'

    # MyGO!!!!! merged with MyGO -> entity_ambiguity; baseline [总库独有] is preserved; term aliases unioned!
    mygo = by_path['common/MyGO!!!!!.md']
    assert mygo['bucket'] == 'entity_ambiguity'
    assert '[总库独有] 永不被删' in mygo['deterministic_draft']
    assert '[所属] BanG Dream' in mygo['deterministic_draft']
    assert '迷路、MyGO粉' in mygo['deterministic_draft']
    assert any(c['kind'] == 'label' and c['section'] == '档案' for c in mygo['conflicts'])


def test_distinct_rebuilds_only_the_ambiguous_sources_without_mixing_facts():
    a = client()
    url, units = _indexed_session(a, {
        'common/松林.md': '# 松林\n角色\n## 档案\n- [爱好] 音乐\n',
        'common/松-林.md': '# 松-林\n作品\n## 档案\n- [地点] 北京\n',
        'common/其他.md': '# 其他\n无关内容\n## 档案\n- [季节] 夏天\n',
    })
    mixed = next(u for u in units if u['bucket'] == 'entity_ambiguity')
    other = next(u for u in units if u['bucket'] == 'pure_new')
    _propose(a, url, mixed, 'distinct', absorb_titles_as_aliases=['松林'])
    by_path = {u['target_path']: u for u in a.get(url + '/units').json()['items']}
    assert set(by_path) == {'common/松林.md', 'common/松-林.md', 'common/其他.md'}
    assert by_path['common/其他.md']['id'] == other['id']
    for name, own, foreign in [('松林', '音乐', '北京'), ('松-林', '北京', '音乐')]:
        part = by_path[f'common/{name}.md']
        assert part['status'] == 'ready' and not part['absorb_paths']
        assert own in part['final_content'] and foreign not in part['final_content']
        assert {e['raw_path'] for e in part['evidence_pool'].values()} == {part['target_path']}
    assert a.post(url + '/commit', json={'auto_approve': True}).json()['approved'] == 3


def test_distinct_preserves_an_unmodified_fuzzy_baseline():
    a = client()
    _seed_baseline(a)
    original = latest(a)
    url, units = _indexed_session(a, {'common/MyGO.md': '# MyGO\n其他作品\n## 档案\n- [主题] 海洋\n'})
    _propose(a, url, units[0], 'distinct')
    parts = a.get(url + '/units').json()['items']
    assert len(parts) == 1 and parts[0]['target_path'] == 'common/MyGO.md'
    assert '海洋' in parts[0]['final_content'] and '永不被删' not in parts[0]['final_content']
    assert a.post(url + '/commit', json={}).json()['created'] == 1
    assert original in a.get('/api/entries').json()['items']


def test_uncertain_entity_requires_manual_review_even_for_auto_approval():
    a = client()
    url, units = _indexed_session(a, {
        'common/海松.md': '# 海松\n角色\n## 档案\n- [爱好] 音乐\n',
        'common/海-松.md': '# 海-松\n作品\n## 档案\n- [地点] 北京\n',
    })
    unit = _propose(a, url, units[0], 'uncertain')
    assert unit['status'] == 'open' and unit['ai_proposal']['unresolved_choices']
    assert not a.post(url + '/tasks/lease', json={'runner_id': 'retry'}).json()['leased']
    resolve = f'{url}/units/{unit["id"]}/resolve'
    assert a.patch(resolve, json={'action': 'ready'}).status_code == 409
    assert a.post(url + '/commit', json={'auto_approve': True}).status_code == 422
    assert not a.get('/api/entries').json()['items']
    content = unit['final_content'].replace('- [地点] 北京', '')
    assert a.patch(resolve, json={'action': 'edit', 'content': content}).json()['status'] == 'ready'
    assert a.post(url + '/commit', json={}).json()['created'] == 1


def test_legacy_ready_draft_with_a_negative_entity_verdict_needs_review():
    a = client()
    url, units = _indexed_session(a, {
        'common/海松.md': '# 海松\n角色\n## 档案\n- [爱好] 音乐\n',
        'common/海-松.md': '# 海-松\n作品\n## 档案\n- [地点] 北京\n',
    })
    with Session.begin() as db:
        unit = db.get(MergeUnit, units[0]['id'])
        unit.ai_proposal_json = {'entity_decision': {'verdict': 'distinct'}, 'unresolved_choices': []}
        unit.status, unit.ai_status = 'ready', 'completed'
    assert a.post(url + '/commit', json={'auto_approve': True}).status_code == 409
    assert not a.get('/api/entries').json()['items']


def _field_conflict_session(a):
    upload(a, {'common/蓝舟.md': '# 蓝舟\n一艘船。\n## 档案\n- [颜色] 深蓝色\n'})
    original = latest(a)
    approve(a, original)
    publish(a, [original])
    url, units = _indexed_session(a, {
        'common/蓝舟.md': '# 蓝舟\n一艘船。\n## 档案\n- [颜色] 蓝色\n',
        'common/白云.md': '# 白云\n天空。\n## 档案\n- [颜色] 白色\n',
    })
    draft = next(u for u in units if u['bucket'] == 'field_conflict')
    clean = next(u for u in units if u['bucket'] == 'pure_new')
    return url, original, draft, clean


def test_model_can_resolve_a_field_with_a_reason_and_all_sources():
    a = client()
    url, _, draft, _ = _field_conflict_session(a)
    conflict, = draft['conflicts']
    evidence = [option['evidence_ids'][0] for option in conflict['options']]
    result = a.post(f'{url}/units/{draft["id"]}/proposal', json={'unit_stamp': draft['unit_stamp'], 'proposal': {
        'operations': [{'op': 'update_row', 'section': '档案', 'body': '[颜色] 蓝色',
                        'conflict_note': '采用最新版的标准称呼', 'evidence_ids': evidence}]}})
    assert result.is_success and result.json()['accepted'], result.text
    unit = result.json()['unit']
    assert unit['status'] == 'ready' and unit['can_auto_approve'] and not unit['needs_manual_review']
    response = a.post(url + '/commit', json={'unit_ids': [draft['id']], 'auto_approve': True})
    assert response.is_success and response.json()['approved'] == 1, response.text
    assert [r['path'] for r in a.get('/api/releases/candidates').json()] == ['common/蓝舟.md']


def test_model_choice_must_be_confirmed_by_edit_before_commit():
    a, member = client(), client('member')
    url, original, draft, clean = _field_conflict_session(a)
    path = f'{url}/units/{draft["id"]}'
    result = a.post(path + '/proposal', json={'unit_stamp': draft['unit_stamp'], 'proposal': {
        'reviewed_by': 'forged', 'operations': [{'op': 'conflict_choice', **draft['conflicts'][0]}]}})
    assert result.is_success, result.text
    unit = result.json()['unit']
    assert unit['status'] == 'open' and unit['ai_proposal']['unresolved_choices']
    assert a.patch(path + '/resolve', json={'action': 'ready'}).status_code == 409
    assert unit['needs_manual_review'] and not unit['can_auto_approve']
    # Mixed selections must not silently omit the stale item and commit the rest.
    payload = {'unit_ids': [draft['id'], clean['id']], 'auto_approve': True}
    assert member.post(url + '/commit', json=payload).status_code == 403
    assert member.patch(path + '/resolve', json={'action': 'edit', 'content': unit['final_content']}).status_code == 403
    assert a.post(url + '/commit', json=payload).status_code == 409
    assert [e['id'] for e in a.get('/api/entries').json()['items']] == [original['id']]
    # Even a legacy "ready" row cannot skip the human choice.
    with Session.begin() as db:
        db.get(MergeUnit, draft['id']).status = 'ready'
    for direct in (True, False):
        assert a.post(url + '/commit', json={**payload, 'auto_approve': direct}).status_code == 409
    # A legacy server could retain the conflicting draft but record no choices.
    with Session.begin() as db:
        db.get(MergeUnit, draft['id']).ai_proposal_json = {'operations': [], 'unresolved_choices': []}
    assert a.post(url + '/commit', json=payload).status_code == 409
    content = unit['final_content'].replace('深蓝色', '蓝色')
    resolved = a.patch(path + '/resolve', json={'action': 'edit', 'content': content})
    assert resolved.is_success, resolved.text
    reviewed = resolved.json()
    assert reviewed['ai_proposal']['reviewed_by'] not in (None, 'forged')
    assert reviewed['can_auto_approve'] and not reviewed['needs_manual_review']
    color = next(row for row in reviewed['line_provenance'] if row['body'] == '[颜色] 蓝色')
    assert color['synthesis'] == 'manual'
    assert {reviewed['evidence_pool'][key]['text'] for key in color['evidence_ids']} == {'[颜色] 蓝色'}
    assert a.post(url + '/commit', json=payload).json()['approved'] == 2


def test_manual_edit_while_waiting_for_model_protects_human_choice_from_late_result():
    a = client()
    url, units = _indexed_session(a, {
        'common/海松.md': '# 海松\n角色\n## 档案\n- [爱好] 音乐\n',
        'common/海-松.md': '# 海-松\n作品\n## 档案\n- [地点] 北京\n',
    })
    unit, = units
    path = f'{url}/units/{unit["id"]}'
    assert a.patch(path + '/resolve', json={'action': 'ready'}).status_code == 409
    assert a.post(url + '/tasks/lease', json={'runner_id': 'late'}).json()['leased']
    corrected = unit['final_content'].replace('北京', '上海')
    assert corrected != unit['final_content']
    saved = a.patch(path + '/resolve', json={'action': 'edit', 'content': corrected})
    assert saved.is_success and saved.json()['can_auto_approve'], saved.text
    late = a.post(path + '/proposal', json={
        'unit_stamp': unit['unit_stamp'], 'runner_id': 'late',
        'proposal': {'entity_decision': {'verdict': 'distinct'}, 'operations': []}})
    assert late.status_code == 409
    assert a.get(url + '/units').json()['items'][0]['final_content'] == corrected
    assert a.post(url + '/commit', json={}).json()['created'] == 1


def test_failed_model_result_needs_a_valid_edit_even_if_runner_supplies_a_reviewer():
    a = client()
    assert a.put('/api/settings', json={'name': '核对', 'profile': 'finesub-0.6.0'}).is_success
    url, units = _indexed_session(a, {'streamer/蓝舟.md': '# 蓝舟\n主播。\n## 档案\n- [本名] 蓝舟\n'})
    draft, = units
    path = f'{url}/units/{draft["id"]}'
    result = a.post(path + '/proposal', json={'unit_stamp': draft['unit_stamp'], 'proposal': {
        'reviewed_by': 'forged', 'conflicts_checked': True, 'operations': [
            {'op': 'append_row', 'section': '频道用语', 'body': '[口头禅] 非四列',
             'evidence_ids': [next(iter(draft['evidence_pool']))]}]}})
    assert result.is_success and not result.json()['accepted'], result.text
    unit = result.json()['unit']
    assert unit['status'] == 'open' and unit['ai_status'] == 'failed'
    assert unit['needs_manual_review'] and not unit['can_auto_approve']
    assert not unit['ai_proposal']['reviewed_by']
    assert a.patch(path + '/resolve', json={'action': 'ready'}).status_code == 409
    assert a.post(url + '/commit', json={'auto_approve': True}).status_code == 422
    assert a.patch(path + '/resolve', json={'action': 'edit', 'content': draft['final_content']}).is_success
    assert a.post(url + '/commit', json={'auto_approve': True}).json()['approved'] == 1


def test_runner_lease_zero_trust_proposal_and_quick_review_guardrails():
    admin_c, member_c = client(), client('member')
    _seed_baseline(admin_c)

    # Also seed an existing duplicate entry `common/MyGO.md` so entity absorption creates a grouped deletion
    upload(admin_c, {'common/MyGO.md': '# MyGO\n旧缩写条目。\n\n## 档案\n- [本名] MyGO\n'})
    old_mygo = latest(admin_c)
    approve(admin_c, old_mygo)
    publish(admin_c, [old_mygo])

    ms = admin_c.post('/api/merge-sessions', json={'name': 'AI消歧验收'}).json()
    sid = ms['id']
    src_zip = compat.make_zip({
        'rendered/common/MyGO.md': '# MyGO\n女子乐队企划。\n\n## 档案\n- [本名] MyGO\n- [生日] 4月2日\n- [别称补充] 迷子团\n',
    })
    admin_c.post(f'/api/merge-sessions/{sid}/sources',
                 data={'label': '成员C库'},
                 files={'file': ('c.zip', src_zip, 'application/zip')})
    admin_c.post(f'/api/merge-sessions/{sid}/index')

    # Lease pending AI tasks
    lease = admin_c.post(f'/api/merge-sessions/{sid}/tasks/lease', json={'runner_id': 'local-runner-1', 'limit': 5}).json()
    assert len(lease['leased']) >= 1
    task = lease['leased'][0]
    uid = task['unit_id']
    stamp = task['unit_stamp']
    ev_keys = [k for k in task['evidence_pool'] if k.startswith('S1:')]
    assert ev_keys

    # Guardrail 1: AI cannot emit delete_entry
    bad_del = admin_c.post(f'/api/merge-sessions/{sid}/units/{uid}/proposal', json={
        'unit_stamp': stamp, 'runner_id': 'local-runner-1',
        'proposal': {'operations': [{'op': 'delete_entry', 'evidence_ids': [ev_keys[0]]}]},
    })
    assert bad_del.status_code == 422

    # Guardrail 2: AI cannot fabricate evidence_ids
    bad_ev = admin_c.post(f'/api/merge-sessions/{sid}/units/{uid}/proposal', json={
        'unit_stamp': stamp, 'runner_id': 'local-runner-1',
        'proposal': {'operations': [{'op': 'append_row', 'section': '背景', 'body': '[事实] 编造', 'evidence_ids': ['S99:L999']}]},
    })
    assert bad_ev.status_code == 422

    # Guardrail 3: Stale stamp is rejected with 409
    bad_stamp = admin_c.post(f'/api/merge-sessions/{sid}/units/{uid}/proposal', json={
        'unit_stamp': '0' * 64, 'runner_id': 'local-runner-1',
        'proposal': {'operations': []},
    })
    assert bad_stamp.status_code == 409

    # Valid proposal with entity absorption + grounded evidence succeeds
    ok = admin_c.post(f'/api/merge-sessions/{sid}/units/{uid}/proposal', json={
        'unit_stamp': stamp, 'runner_id': 'local-runner-1',
        'provider_meta': {'mode': 'local_runner', 'engine': 'codex-cli', 'model': 'gpt-6.2-sol'},
        'proposal': {
            'entity_decision': {
                'verdict': 'same_entity',
                'canonical_title': 'MyGO!!!!!',
                'absorb_titles_as_aliases': ['MyGO'],
                'rationale': '同一乐队缩写',
            },
            'operations': [{
                'op': 'append_row', 'section': '背景',
                'body': '[别称补充] 迷子团',
                'evidence_ids': [ev_keys[0]],
                'synthesis': 'ai_merged',
                'conflict_note': '来自成员C库补充',
            }],
        },
    })
    assert ok.status_code == 200, ok.text
    assert ok.json()['accepted'] is True
    assert ok.json()['unit']['status'] == 'ready'
    assert '永不被删' in ok.json()['unit']['final_content']
    assert '旧缩写条目。' in ok.json()['unit']['final_content']

    # Commit into review queue -> creates target upsert + absorbed deletion sharing same group_id
    committed = admin_c.post(f'/api/merge-sessions/{sid}/commit', json={'unit_ids': [uid]})
    assert committed.status_code == 200, committed.text
    assert committed.json()['created'] == 2

    # Member sees multi-source citation on QuickReview card
    deck = member_c.get('/api/quick/cards').json()
    assert any('AI 综合建议' in (card.get('citation') or '') and '成员C库' in (card.get('citation') or '')
               for card in deck['items'])

    # Triage flags AI-assisted revisions with risk tags and BLOCKS bulk approval
    queue = admin_c.get('/api/quick/queue').json()['items']
    ai_row = next(r for r in queue if r['path'] == 'common/MyGO!!!!!.md')
    assert 'AI 汇总待核对' in ai_row['risks']
    assert ai_row['group_id'] is not None
    bulk_attempt = admin_c.post('/api/quick/bulk', json={'items': [{'id': ai_row['id'], 'stamp': ai_row['stamp']}]})
    assert bulk_attempt.status_code == 409


def _absorption_session(a, extra=''):
    assert a.put('/api/settings', json={'name': '保留旧资料', 'profile': 'finesub-0.6.0'}).is_success
    upload(a, {
        'common/彩舟.md': '# 彩舟\n正式介绍。\n## 档案\n- [本名] 彩舟\n- [地点] 海边\n',
        'common/小舟.md': '# 小舟\n早期介绍。\n## 档案\n- [本名] 小舟\n- [别名] 木舟\n- [年份] 2020\n'
                          + extra + '## 术语\n- boat | 船 | 小艇 | 说明\n',
        'common/彩船.md': '# 彩船\n另一个介绍。\n## 档案\n- [年份] 2020\n- [颜色] 红色\n'
                          '## 术语\n- boat | 船 | 渡船 | 说明\n',
    })
    entries = a.get('/api/entries').json()['items']
    assert len(entries) == 3
    for entry in entries:
        approve(a, entry)
    publish(a, entries)
    url, units = _indexed_session(a, {'common/彩舟.md': '# 彩舟\n新简介。\n## 档案\n- [季节] 夏天\n'})
    return url, _propose(a, url, units[0], 'same_entity', absorb_titles_as_aliases=['小舟', '彩船', '小舟'])


def test_absorption_preserves_all_published_facts_and_evidence_through_release():
    a = client()
    url, unit = _absorption_session(a)
    assert unit['status'] == 'ready'
    for text in ('正式介绍。', '早期介绍。', '另一个介绍。', '[年份] 2020', '[颜色] 红色',
                 '[地点] 海边', '[季节] 夏天', '木舟', '小艇', '渡船'):
        assert text in unit['final_content']
    assert unit['final_content'].count('[年份]') == 1
    evidence = unit['evidence_pool']
    year = next(r for r in unit['line_provenance'] if r['body'] == '[年份] 2020')
    assert {evidence[k]['raw_path'] for k in year['evidence_ids']} == {'common/小舟.md', 'common/彩船.md'}
    committed = a.post(url + '/commit', json={'auto_approve': True})
    assert committed.is_success and committed.json()['approved'] == 3, committed.text
    entries = a.get('/api/entries').json()['items']
    assert len({e['group_id'] for e in entries}) == 1 and entries[0]['group_id']
    assert sum(e['operation'] == 'delete' for e in entries) == 2
    released = zip_files(a, publish(a, entries))
    assert released['common/彩舟.md'] == unit['final_content']
    assert 'common/小舟.md' not in released and 'common/彩船.md' not in released


def test_conflicting_published_facts_block_grouped_deletion_until_review():
    a = client()
    url, unit = _absorption_session(a, '- [地点] 山区\n')
    assert unit['status'] == 'open'
    choices = unit['ai_proposal']['unresolved_choices']
    assert any({o['body'] for o in c['options']} == {'[地点] 海边', '[地点] 山区'} for c in choices)
    resolve = f'{url}/units/{unit["id"]}/resolve'
    assert a.patch(resolve, json={'action': 'ready'}).status_code == 409
    assert a.post(url + '/commit', json={'auto_approve': True}).status_code == 422
    assert all(e['published'] for e in a.get('/api/entries').json()['items'])
    content = unit['final_content'].replace('[地点] 海边', '[地点] 海边和山区')
    reviewed = a.patch(resolve, json={'action': 'edit', 'content': content}).json()
    location = next(r for r in reviewed['line_provenance'] if r['body'] == '[地点] 海边和山区')
    assert {reviewed['evidence_pool'][k]['raw_path'] for k in location['evidence_ids']} == {'common/彩舟.md', 'common/小舟.md'}
    assert a.post(url + '/commit', json={}).json()['created'] == 3


def test_edited_absorption_cannot_silently_drop_a_unique_published_fact():
    a = client()
    url, unit = _absorption_session(a)
    edited = unit['final_content'].replace('- [颜色] 红色', '')
    resolve = f'{url}/units/{unit["id"]}/resolve'
    assert a.patch(resolve, json={'action': 'edit', 'content': edited}).is_success
    assert a.post(url + '/commit', json={'auto_approve': True}).status_code == 409
    assert all(e['published'] for e in a.get('/api/entries').json()['items'])


@pytest.mark.parametrize('name,approved', [('彩舟', False), ('旧称', True)])
def test_merge_commit_preserves_unpublished_target_and_absorbed_revisions(name, approved):
    a, member = client(), client('member')
    files = {f'common/{n}.md': f'# {n}\n合成作品\n## 档案\n- [地点] 车站\n' for n in ('彩舟', '旧称')}
    upload(a, files)
    entries = a.get('/api/entries').json()['items']
    for entry in entries:
        approve(a, entry)
    release = publish(a, entries)
    url, units = _indexed_session(a, {'common/彩舟.md': '# 彩舟\n新简介\n## 档案\n- [季节] 夏天\n'})
    unit = _propose(a, url, units[0], 'same_entity', absorb_titles_as_aliases=['旧称'])
    assert unit['status'] == 'ready'

    text = files[f'common/{name}.md'].replace('车站', '学校')
    selection = stamps(send(member, text, release, name=name + '.md'))
    assert send(member, text, release, selection, name=name + '.md').is_success
    if approved:
        approve(a, latest(a))
    before = a.get('/api/entries').json()['items']
    result = a.post(url + '/commit', json={'auto_approve': approved})
    assert result.status_code == 409 and name in result.text
    assert a.get('/api/entries').json()['items'] == before
    assert a.get(url + '/units').json()['items'][0]['status'] == 'ready'


def test_merge_commit_rejects_new_path_taken_after_indexing():
    a = client()
    url, _ = _indexed_session(a, {'common/彩舟.md': '# 彩舟\n作品\n## 档案\n- [地点] 车站\n'})
    upload(a, {'common/彩舟.md': '# 彩舟\n其他作品\n## 档案\n- [地点] 学校\n'})
    head = latest(a)
    assert a.post(url + '/commit', json={'auto_approve': True}).status_code == 409
    assert latest(a) == head


def test_merge_commit_cannot_overwrite_another_unit_in_the_same_batch():
    a = client()
    url, units = _indexed_session(a, {'common/小舟.md': '小舟的笔记', 'common/彩船.md': '彩船的笔记'})
    assert len(units) == 2
    for unit in units:
        _propose(a, url, unit, 'same_entity', canonical_title='彩舟')
    result = a.post(url + '/commit', json={'auto_approve': True})
    assert result.status_code == 409
    assert not a.get('/api/entries').json()['items']
    assert all(u['status'] == 'ready' for u in a.get(url + '/units').json()['items'])


def test_merge_commit_auto_approve_skips_pending_queue():
    admin_c = client()
    session = admin_c.post('/api/merge-sessions', json={'name': '直通汇总'}).json()
    sid = session['id']
    src = admin_c.post(
        f'/api/merge-sessions/{sid}/sources',
        data={'label': '成员D库', 'category': 'common', 'trust_tier': 'member_library'},
        files={'file': ('new_term.md', '# 新条目\n直接通过测试。\n## 档案\n- [别称] 测测\n'.encode('utf-8'), 'text/markdown')},
    )
    assert src.status_code == 200, src.text
    assert admin_c.post(f'/api/merge-sessions/{sid}/index').status_code == 200
    units = admin_c.get(f'/api/merge-sessions/{sid}/units').json()['items']
    assert len(units) == 1 and units[0]['status'] == 'ready'

    committed = admin_c.post(f'/api/merge-sessions/{sid}/commit', json={
        'unit_ids': [units[0]['id']],
        'auto_approve': True,
    })
    assert committed.status_code == 200, committed.text
    assert committed.json()['approved'] == 1
    assert admin_c.get('/api/quick/queue').json()['total'] == 0
    candidates = admin_c.get('/api/releases/candidates').json()
    assert any(c['path'] == 'common/新条目.md' for c in candidates)
