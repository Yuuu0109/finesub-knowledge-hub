"""The same synthetic knowledge through ingestion, comparison and publication."""
from collections import OrderedDict
import os
from pathlib import Path
import shutil

import pytest

from app import delta, merge_engine as engine, native
from test_contributions import send, stamps
from test_merges import _indexed_session
from test_workflow import approve, client, isolated_database, latest, publish, upload


@pytest.fixture(params=native.SOURCES)
def profile(request):
    if not native.configured(request.param):
        pytest.skip('Requires the corresponding pinned FineSub source')
    return request.param


HEADER = '# 月湾\n合成游戏。\n## 角色\n'
TERM = '[角色一] ルミナ|露米娜|Lumina|领航员：含|分隔符'
BASE = HEADER + '- ' + TERM + '\n'
PREVIEW = (HEADER + '<!-- 完整预览说明\n不进入证据 -->\n- ' +
           TERM.replace('|', ' | ', 3) + ' <!-- 未核 -->\n')


def merge(profile, before, incoming, category='common'):
    docs, _ = engine.parse_source_upload('月湾.md', incoming.encode(), default_category=category, profile=profile)
    sources = [dict(d, source_code='S1', source_id='1', label='甲', content=d['raw_content']) for d in docs]
    baseline = {f'{category}/月湾.md': {'content': before, 'kind': '游戏' if category == 'common' else ''}}
    return docs[0], engine.build_merge_units(baseline, sources, profile)


def test_native_term_and_check_note_are_stable(profile):
    doc, units = merge(profile, BASE, PREVIEW)
    row, = doc['parsed_rows']
    assert row['kind'] == 'term' and row['key'] == '[角色一] ルミナ'
    assert row['line'] == 6 and '未核' not in row['body']
    assert '预览说明' not in doc['raw_content']
    assert not units
    projections = native.project(profile, [('common', text) for text in (BASE, PREVIEW)])
    assert delta.changes(BASE, PREVIEW, 'common', projections) == []


def test_native_alias_tokens_are_indivisible(profile):
    incoming = PREVIEW.replace('Lumina', 'Ｌｕｍｉｎａ、海/月、星;光、「千歌、光」')
    _, (unit,) = merge(profile, BASE, incoming)
    assert unit['bucket'] == 'additive_clean'
    assert 'Lumina、海/月、星;光、「千歌、光」 | 领航员：含|分隔符' in unit['final_content']
    assert '预览说明' not in str(unit['evidence_pool'])
    assert unit['evidence_pool']['S1:L6']['text'].endswith('领航员：含|分隔符')


def test_style_examples_are_never_coalesced_into_aliases(profile):
    before = '# 月湾\n合成示例。\n## 正例\n- A | B | C | D\n'
    doc, (unit,) = merge(profile, before, before.replace(' C ', ' E '), 'style')
    assert doc['parsed_rows'][0]['kind'] == 'note'
    assert '- A | B | C | D\n- A | B | E | D' in unit['final_content']
    tagged = before.replace('## 正例\n- ', '## 约定\n- [标点] 保留标点。\n## 正例\n- [标点] ')
    _, (unit,) = merge(profile, tagged, tagged.replace(' C ', ' E '), 'style')
    assert unit['status'] == 'open' and unit['conflicts'][0]['key'] == '标点'


def test_same_spelling_different_meanings_remain_visible(profile):
    before = BASE + '- [角色一] ルミナ|露米娜|Lumina|客串角色\n'
    _, units = merge(profile, before, before)
    assert units == []
    _, (unit,) = merge(profile, before, BASE.replace('领航员', '水手'))
    assert unit['status'] == 'open' and '客串角色' in unit['final_content']
    assert len(unit['conflicts'][0]['options']) == 3


def test_old_projection_requires_reindex_for_auto_approval(profile, monkeypatch):
    admin = client()
    assert admin.put('/api/settings', json={'name': '隔离', 'profile': profile}).is_success
    with monkeypatch.context() as offline:
        offline.delenv(native.SOURCES[profile])
        url, _ = _indexed_session(admin, {'common/月湾.md': BASE})
    result = admin.post(url + '/commit', json={'auto_approve': True})
    assert result.status_code == 409 and '重新索引' in result.text
    assert admin.post(url + '/index').is_success
    assert admin.post(url + '/commit', json={'auto_approve': True}).json()['approved'] == 1


@pytest.mark.parametrize('version', ('finesub-0.6.0', 'finesub-0.10.0'))
def test_manual_homonym_split_rebuilds_from_each_original_source(version):
    admin = client()
    assert admin.put('/api/settings', json={'name': '隔离', 'profile': version}).is_success
    sid = admin.post('/api/merge-sessions', json={'name': '同名来源'}).json()['id']
    url = f'/api/merge-sessions/{sid}'
    titles = {'乐队': '月湾', '画家': '月湾（作者）'}
    for label in titles:
        text = f'# 月湾\n{label}。\n## 档案\n- [身份] {label}\n'
        assert admin.post(url + '/sources', data={'label': label},
                          files={'file': ('月湾.md', text.encode(), 'text/markdown')}).is_success
    assert admin.post(url + '/index').is_success
    unit, = admin.get(url + '/units').json()['items']
    sources = unit['candidates'][0]['sources']
    resolve = f'{url}/units/{unit["id"]}/resolve'
    same = {s['source_id']: '月湾' for s in sources}
    assert admin.patch(resolve, json={'action': 'split', 'split_titles': same}).status_code == 422
    split = {s['source_id']: titles[s['label']] for s in sources}
    result = admin.patch(resolve, json={'action': 'split', 'split_titles': split})
    assert result.is_success, result.text
    assert len(result.json()['units']) == 2
    for item in result.json()['units']:
        source, = item['candidates'][0]['sources']
        name = titles[source['label']]
        assert item['target_path'] == f'common/{name}.md'
        assert item['final_content'].startswith(f'# {name}\n{source["label"]}。')
        assert {e['label'] for e in item['evidence_pool'].values()} == {source['label']}
        assert {e['raw_path'] for e in item['evidence_pool'].values()} == {'common/月湾.md'}
    assert admin.patch(resolve, json={'action': 'ready'}).status_code == 404
    assert admin.post(url + '/commit', json={}).json()['created'] == 2


def test_index_mismatch_stops_bundle(profile):
    with pytest.raises(ValueError, match='原生索引不匹配'):
        native.verify(profile, {'common/月湾.md': {'content': BASE}},
                      package_indexes={'common': '', 'streamer': ''})


def test_import_and_contribution_ignore_notes_but_check_native_names(profile):
    admin = client()
    assert admin.put('/api/settings', json={'name': '隔离', 'profile': profile}).is_success
    upload(admin, {'common/月湾.md': BASE})
    entry = latest(admin)
    approve(admin, entry)
    rid = publish(admin, [entry])
    assert upload(admin, {'common/月湾.md': PREVIEW})['items'][0]['classification'] == 'duplicate'
    preview = send(client('member'), PREVIEW, base=rid, name='月湾.md')
    assert preview.json()['duplicates'] == 1 and not preview.json()['items']

    upload(admin, {'common/夜港.md': '# 夜港\n合成地名。\n## 档案\n- [别名] 月灣\n'})
    other = next(e for e in admin.get('/api/entries').json()['items'] if e['path'] == 'common/夜港.md')
    decision = admin.post(f'/api/entries/{other["entry_id"]}/decision',
                          json={'revision_id': other['id'], 'status': 'approved', 'reason': '测试'})
    assert decision.status_code == 422 and '名称或别名冲突' in decision.text


def test_contribution_preview_and_submit_leave_projection_cache_unchanged(profile, monkeypatch):
    admin, member = client(), client('member')
    assert admin.put('/api/settings', json={'name': '隔离', 'profile': profile}).is_success
    cache = OrderedDict()
    monkeypatch.setattr(native, '_PROJECT_CACHE', cache)
    native.project(profile, [('common', BASE)])
    assert cache
    before = cache.copy()

    draft = BASE.replace('领航员', '水手')
    selected = stamps(send(member, draft, name='月湾.md'))
    assert selected and cache == before
    submitted = send(member, draft, name='月湾.md', stamps=selected)
    assert submitted.json()['created'] == 1
    assert cache == before


def test_projection_does_not_load_an_unconfigured_source(monkeypatch):
    for profile, env in native.SOURCES.items():
        monkeypatch.delenv(env, raising=False)
        assert native.project(profile, [('common', BASE)]) == {}
    assert native.project('finesub-0.6.0', [('common', BASE)]) == {}


def test_cached_projection_rechecks_installed_engine(profile, tmp_path, monkeypatch):
    source = Path(os.environ[native.SOURCES[profile]]).resolve()
    src = tmp_path / 'src'
    shutil.copytree(source, src, ignore=shutil.ignore_patterns('__pycache__'))
    manifest = 'UPSTREAM.json' if (source.parent / 'UPSTREAM.json').is_file() else 'VERSION'
    shutil.copyfile(source.parent / manifest, tmp_path / manifest)
    entry = ('common', BASE)
    expected = native.project(profile, [entry], src=src)
    assert expected[entry]['rows']
    with monkeypatch.context() as cached:
        cached.setattr(native.subprocess, 'run', lambda *a, **k: pytest.fail('缓存命中无需启动引擎'))
        native.project(profile, [entry], src=src)[entry]['rows'].clear()
        assert native.project(profile, [entry], src=src) == expected

        module = src / 'finesub/llm/knowledge/node/importer.py'
        original = module.read_bytes()
        module.write_bytes(b' ' * len(original))
        with pytest.raises(ValueError, match='原生模块与固定版本不符'):
            native.project(profile, [entry], src=src)
        module.write_bytes(original)
        assert native.project(profile, [entry], src=src) == expected
        src.rename(tmp_path / 'offline')
        with pytest.raises(ValueError, match='原生引擎目录缺失'):
            native.project(profile, [entry], src=src)
