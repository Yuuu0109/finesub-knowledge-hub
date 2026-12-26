"""Synthetic modern profile probes. No implicit checkouts or knowledge directories."""
import os
from pathlib import Path

import pytest

from app import compat, native, node_markdown as grammar
from test_node_knowledge import COMMON, STREAMER, STYLE
from test_workflow import approve, client, isolated_database, latest, publish, upload, zip_files


@pytest.mark.parametrize('profile', grammar.MODERN)
@pytest.mark.parametrize('label,bad', [('语气词', '全部保留'), ('字幕长度', '超长'), ('背景媒体台词', '随意')])
def test_values_are_profile_specific(profile, label, bad):
    def errors(value, target):
        return compat.validate('style/测试.md', f'# 测试\n测试简介\n## 档案\n- [{label}] {value}\n', target)[1]
    assert errors(bad, profile)
    assert not errors(bad, grammar.CURRENT_PROFILE)
    for value in grammar.STYLE_VALUES[label]:
        assert not errors(value, profile)
    assert grammar.validate_release_profile(grammar.release_profile(profile)) == profile


def test_schema_is_not_a_version():
    assert grammar.profile_for_schema(5) == grammar.PROFILE
    assert grammar.profile_for_schema(6, 'v0.6.0') == grammar.CURRENT_PROFILE
    for version in (None, '0.11.0', '0.5.1'):
        with pytest.raises(ValueError):
            grammar.profile_for_schema(6, version)


def test_missing_native_runtime_does_not_publish(monkeypatch):
    monkeypatch.delenv('REVIEW_FS10_SRC', raising=False)
    a = client()
    assert a.put('/api/settings', json={'name': '隔离', 'profile': 'finesub-0.10.0'}).is_success
    upload(a, {'common/作品.md': COMMON})
    entry = latest(a)
    approve(a, entry)
    publish(a, [entry])
    row = a.get('/api/releases').json()[0]
    assert row['status'] == 'failed' and not row['current']
    assert 'REVIEW_FS10_SRC' in str(row['report'])


@pytest.mark.parametrize('profile', grammar.MODERN)
def test_native_validation_and_publication(profile, tmp_path):
    if not native.configured(profile):
        pytest.skip('Set REVIEW_FS09_SRC / REVIEW_FS10_SRC to the matching pinned src')
    docs = {'common/作品.md': COMMON, 'streamer/主播.md': STREAMER, 'style/团队风格.md': STYLE}
    a = client()
    assert a.put('/api/settings', json={'name': '隔离', 'profile': profile}).is_success
    upload(a, docs)
    entries = a.get('/api/entries').json()['items']
    assert len(entries) == 3
    for entry in entries:
        approve(a, entry)
    rid = publish(a, entries)
    row = a.get('/api/releases').json()[0]
    assert row['current'] and row['report']['native']['subjects'] == 3
    assert row['report']['native']['commit'] == grammar.MODERN[profile]
    assert zip_files(a, rid)['common/作品.md'] == COMMON
    with pytest.raises(ValueError, match='隔离团队库'):
        native.verify(profile, {}, target=tmp_path)
    with pytest.raises(ValueError, match='原生校验失败'):
        native.verify(profile, {'style/示例.md': {'content': '# 示例\n## 档案\n- [字幕长度] 超长\n'}})
    other = next(p for p in grammar.MODERN if p != profile)
    with pytest.raises(ValueError, match='版本不同'):
        native.verify(other, {}, src=Path(os.environ[native.SOURCES[profile]]))
