"""Synthetic modern profile probes. No implicit checkouts or knowledge directories."""
import json
import os
from pathlib import Path
import subprocess
import sys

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
    assert row['report']['native']['index_verification'] == 'native'
    assert zip_files(a, rid)['common/作品.md'] == COMMON
    with pytest.raises(ValueError, match='隔离团队库'):
        native.verify(profile, {}, target=tmp_path)
    for label, value in [('语气词', '全部保留'), ('字幕长度', '超长'), ('背景媒体台词', '随意')]:
        invalid = f'# 示例\n合成风格。\n## 档案\n- [{label}] {value}\n'
        with pytest.raises(ValueError, match=rf'\[{label}\] 只能写'):
            native.verify(profile, {'style/示例.md': {'content': invalid}})
    other = next(p for p in grammar.MODERN if p != profile)
    with pytest.raises(ValueError, match='版本不同'):
        native.verify(other, {}, src=Path(os.environ[native.SOURCES[profile]]))


def test_nonoka_010_knowledge_host_uses_its_own_versions(tmp_path):
    """Exercise the real package process. Never target a running Nonoka or its data."""
    if not native.configured('finesub-0.9.0'):
        pytest.skip('Set REVIEW_FS09_SRC to the bundled Nonoka Sub X 0.10.0 src')
    src = Path(os.environ['REVIEW_FS09_SRC']).resolve()
    if not (src.parent / 'UPSTREAM.json').is_file():
        pytest.skip('This check requires the Nonoka bundle, not standalone FineSub')
    adapter = src.parent / 'adapter'
    profile = 'finesub-0.9.0'
    root = tmp_path / 'isolated-team'
    content = '# 松林\n合成地点。\n## 背景\n- [天气] 晴\n'
    report = native.verify(profile, {'common/松林.md': {'content': content}}, target=root)
    assert report['engine'] == 'nonoka/finesub-knowledge'
    assert report['commit'] == grammar.MODERN[profile]
    assert not report['shared_snapshot']
    run = tmp_path / 'run'
    run.mkdir()

    def manage(action, **fields):
        env = {k: v for k, v in os.environ.items() if k.upper() in ('PATH', 'SYSTEMROOT', 'WINDIR')}
        env.update({k: str(tmp_path) for k in ('HOME', 'USERPROFILE', 'APPDATA', 'LOCALAPPDATA', 'TMP', 'TEMP')})
        context = {'paths': {'run': str(run), 'state_file': str(run / 'state.json'), 'knowledge_root': str(root)}}
        frames = [{'context': context}, {'op': 'manage', 'request': {'action': action, **fields}}]
        proc = subprocess.run(
            [sys.executable, '-B', '-I', '-X', 'utf8', '-c',
             'import runpy, sys; sys.path[:0] = sys.argv[1:]; '
             'runpy.run_module("finesub_knowledge_host", run_name="__main__")', str(adapter), str(src)],
            cwd=tmp_path, env=env, input=''.join(json.dumps(frame) + '\n' for frame in frames),
            capture_output=True, timeout=30, encoding='utf-8')
        assert proc.returncode == 0, proc.stderr
        response = json.loads(proc.stdout)
        assert response['type'] == 'result', response
        return response['payload']

    listing = manage('list')['result']
    assert len(listing['entries']) == 1 and listing['entries'][0]['name'] == '松林'
    entry_id = listing['entries'][0]['id']
    original = manage('read', id=entry_id)['result']
    assert '[天气] 晴' in original['content']
    update = {'id': entry_id, 'version': original['version'], 'content': original['content'].replace('晴', '雨')}
    saved = manage('save', **update)['result']
    assert not saved['warnings'] and saved['rev'] > original['rev']
    assert '已被其他任务修改' in manage('save', **update)['error']
    assert '[天气] 雨' in manage('read', id=entry_id)['result']['content']
    assert '未知知识库操作' in manage('share_pull')['error']


@pytest.mark.skipif(not native.configured('finesub-0.10.0'), reason='Requires pinned standalone FineSub')
def test_standalone_ingest_dry_run_only_renders_a_prompt(tmp_path):
    src = Path(os.environ['REVIEW_FS10_SRC']).resolve()
    root = tmp_path / 'isolated'
    material = tmp_path / 'material.txt'
    material.write_text('合成资料：蓝杉的生日在十月。', encoding='utf-8')
    native.verify('finesub-0.10.0', {'common/蓝杉.md': {'content': '# 蓝杉\n合成角色示例\n## 档案\n- [本名] 蓝杉\n'}},
                  src=src, target=root)
    env = {k: v for k, v in os.environ.items() if k.upper() in ('PATH', 'SYSTEMROOT', 'WINDIR')}
    env.update({k: str(tmp_path) for k in ('HOME', 'USERPROFILE', 'APPDATA', 'LOCALAPPDATA', 'TMP', 'TEMP')})
    env.update(FINESUB_KNOWLEDGE_ROOT=str(root), PYTHONPATH=str(src), PYTHONUTF8='1', PYTHONNOUSERSITE='1')
    cli = [sys.executable, '-B', '-m', 'finesub.llm.knowledge', '--root', str(root), 'ingest', '--subject']
    for subject, ok in (('蓝杉', True), ('不存在的条目', False)):
        cmd = [*cli, subject, '--material', str(material)]
        result = subprocess.run(cmd, cwd=tmp_path, env=env, capture_output=True, timeout=30, encoding='utf-8')
        assert (result.returncode == 0) is ok, result.stderr
        if ok:
            assert 'dry-run: ingest prompt rendered' in result.stdout
        else:
            assert 'create it with ' in result.stderr
    assert '十月' not in (root / 'rendered/common/蓝杉.md').read_text(encoding='utf-8')


@pytest.mark.parametrize('profile', grammar.MODERN)
def test_modern_verify_cli_checks_the_distributed_index(tmp_path, profile):
    if not native.configured(profile):
        pytest.skip('Set REVIEW_FS09_SRC / REVIEW_FS10_SRC')
    src = Path(os.environ[native.SOURCES[profile]]).resolve()
    root = Path(__file__).resolve().parents[2]
    files, report = compat.build_files({'common/作品.md': COMMON}, profile)
    assert not report['errors']
    archive = tmp_path / 'release.zip'
    cmd = [sys.executable, '-B', '-X', 'utf8', str(root / 'scripts/verify_finesub.py'),
           '--finesub-src', str(src), '--archive', str(archive)]
    archive.write_bytes(compat.make_zip(files))
    verified = subprocess.run(cmd, cwd=tmp_path, capture_output=True, encoding='utf-8', timeout=30)
    assert verified.returncode == 0, verified.stderr
    assert json.loads(verified.stdout)['finesub_version'] == profile.removeprefix('finesub-')
    archive.write_bytes(compat.make_zip({**files, 'common/index.md': 'stale synthetic index'}))
    mismatch = subprocess.run(cmd, cwd=tmp_path, capture_output=True, encoding='utf-8', timeout=30)
    assert mismatch.returncode and '索引不匹配' in mismatch.stderr


@pytest.mark.parametrize('key', ['FINESUB_REFERENCE_SRC', 'FINESUB6_REFERENCE_SRC', 'REVIEW_FS09_SRC', 'REVIEW_FS10_SRC'])
def test_unpatched_compat_tool_refuses_before_opening_inputs(tmp_path, key):
    if not os.getenv(key):
        pytest.skip('Requires a specific unpatched src')
    script = Path(__file__).resolve().parents[2] / 'scripts/apply_compat_release.py'
    cmd = [sys.executable, '-B', '-X', 'utf8', str(script), '--finesub-src', os.environ[key], '--apply',
           '--knowledge-root', str(tmp_path / 'no-root'), '--archive', str(tmp_path / 'no-input.zip')]
    blocked = subprocess.run(cmd, cwd=tmp_path, capture_output=True, encoding='utf-8', timeout=30)
    assert blocked.returncode and '未安装' in blocked.stderr
    assert not list(tmp_path.iterdir())
