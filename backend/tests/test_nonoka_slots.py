"""End-to-end verification of Nonoka precompiled bundle release, slot switching, glossary preservation, and read-only SQLite extraction."""
import json
import os
from pathlib import Path
import runpy
import shutil
import sqlite3
import subprocess
import sys
import tempfile
import zipfile

import pytest

from app import compat, native, node_markdown
from test_workflow import approve, client, isolated_database, latest, publish, upload

ROOT = Path(__file__).resolve().parents[2]
NONOKA_PKG = ROOT / 'test-results' / 'native-team' / 'nonoka' / 'engines' / 'finesub-knowledge'
NONOKA_SRC = Path(os.getenv('REVIEW_FS09_SRC') or (NONOKA_PKG / 'src'))


def _has_nonoka_fixture():
    return (NONOKA_SRC.parent / 'UPSTREAM.json').is_file() and (NONOKA_SRC.parent / 'adapter').is_dir()


def test_default_slots_dir_follows_desktop_migration(tmp_path, monkeypatch):
    monkeypatch.syspath_prepend(str(ROOT / 'scripts'))
    import nonoka_slots as slots

    monkeypatch.setenv('APPDATA', str(tmp_path))
    old = tmp_path / 'FineSub Review'
    new = tmp_path / 'FineSub Knowledge Hub'
    assert slots.default_slots_dir() == new / 'nonoka-slots'
    assert not new.exists() and not old.exists()

    old.mkdir()
    assert slots.default_slots_dir() == old / 'nonoka-slots'
    assert not new.exists()
    old.rename(new)
    assert slots.default_slots_dir() == new / 'nonoka-slots'
    old.mkdir()
    assert slots.default_slots_dir() == new / 'nonoka-slots'

    monkeypatch.delenv('APPDATA')
    assert slots.default_slots_dir() == Path.home() / '.local' / 'share' / 'finesub-review' / 'nonoka-slots'


def _run_slots(nonoka_dir, slots_dir, *args, ok=True):
    proc = subprocess.run(
        [sys.executable, '-B', '-X', 'utf8', str(ROOT / 'scripts' / 'nonoka_slots.py'),
         '--nonoka-dir', str(nonoka_dir), '--slots-dir', str(slots_dir), *map(str, args)],
        capture_output=True, text=True, encoding='utf-8', timeout=45)
    assert (proc.returncode == 0) is ok, proc.stderr + proc.stdout
    return json.loads(proc.stdout) if ok else proc.stderr


def _nonoka_manage(nonoka_dir, tmp_path, action, **fields):
    adapter = NONOKA_SRC.parent / 'adapter'
    run = tmp_path / 'nonoka-run'
    run.mkdir(exist_ok=True)
    env = {k: v for k, v in os.environ.items() if k.upper() in ('PATH', 'SYSTEMROOT', 'WINDIR')}
    env.update({k: str(tmp_path) for k in ('HOME', 'USERPROFILE', 'APPDATA', 'LOCALAPPDATA', 'TMP', 'TEMP')})
    context = {'paths': {'run': str(run), 'state_file': str(run / 'state.json'), 'knowledge_root': str(nonoka_dir)}}
    frames = [{'context': context}, {'op': 'manage', 'request': {'action': action, **fields}}]
    proc = subprocess.run(
        [sys.executable, '-B', '-I', '-X', 'utf8', '-c',
         'import runpy, sys; sys.path[:0] = sys.argv[1:]; '
         'runpy.run_module("finesub_knowledge_host", run_name="__main__")', str(adapter), str(NONOKA_SRC)],
        cwd=tmp_path, env=env, input=''.join(json.dumps(frame) + '\n' for frame in frames),
        capture_output=True, timeout=30, encoding='utf-8')
    assert proc.returncode == 0, proc.stderr
    response = json.loads(proc.stdout)
    assert response['type'] == 'result', response
    return response['payload']


@pytest.mark.skipif(not _has_nonoka_fixture(), reason='Requires local Nonoka 0.10.0 finesub-knowledge fixture')
def test_nonoka_bundle_publish_slot_switch_glossary_guard_and_extract(tmp_path, monkeypatch):
    monkeypatch.setenv('REVIEW_FS09_SRC', str(NONOKA_SRC))
    admin_c, member_c = client(), client('member')
    assert admin_c.put('/api/settings', json={'name': '美香字幕组', 'profile': 'finesub-0.9.0'}).is_success

    team_doc = '# 晴海\n团队共用的合成角色。\n## 档案\n- [本名] 晴海\n## 背景\n- [天气] 晴\n'
    upload(admin_c, {'common/晴海.md': team_doc})
    entry = latest(admin_c)
    approve(admin_c, entry)
    rid = publish(admin_c, [entry])

    row = member_c.get('/api/releases').json()[0]
    assert row['report']['nonoka_ready'] is True
    bundle_sha = row['report']['nonoka_bundle_sha256']
    resp = member_c.get(f'/api/releases/{rid}/nonoka-bundle')
    assert resp.status_code == 200
    assert compat.digest(resp.content) == bundle_sha
    bundle_path = tmp_path / 'team-nonoka.zip'
    bundle_path.write_bytes(resp.content)

    # Prepare an existing Nonoka knowledge directory with personal entry + official glossary file.
    nonoka_dir = tmp_path / 'NonokaX' / 'engines' / 'finesub-knowledge' / 'knowledge'
    nonoka_dir.parent.mkdir(parents=True, exist_ok=True)
    slots_dir = tmp_path / 'slots'
    personal_doc = '# 私人追番\n个人私密条目。\n## 档案\n- [本名] 私人追番\n- [中之人] 隐私测试\n'
    native.verify('finesub-0.9.0', {'common/私人追番.md': {'content': personal_doc}}, src=NONOKA_SRC, target=nonoka_dir, compact_store=True)
    glossary_file = nonoka_dir / 'glossary' / 'genshin.json'
    glossary_file.parent.mkdir(parents=True, exist_ok=True)
    glossary_file.write_text('{"game":"genshin"}', encoding='utf-8')

    # Dry run does not mutate Nonoka directory.
    dry = _run_slots(nonoka_dir, slots_dir, 'apply-bundle', '--bundle', bundle_path, '--sha256', bundle_sha)
    assert dry['dry_run'] is True and dry['will_backup_personal'] is True
    assert _nonoka_manage(nonoka_dir, tmp_path, 'list')['result']['entries'][0]['name'] == '私人追番'

    # Wrong SHA-256 fails closed.
    err = _run_slots(nonoka_dir, slots_dir, 'apply-bundle', '--bundle', bundle_path, '--sha256', '0' * 64, '--apply', ok=False)
    assert 'SHA-256' in err

    # Active running PID blocks switching (fail-closed).
    run_dir = nonoka_dir.with_name('knowledge.run')
    run_dir.mkdir(parents=True, exist_ok=True)
    (run_dir / f'{os.getpid()}.json').write_text(json.dumps({'pid': os.getpid()}), encoding='utf-8')
    blocked = _run_slots(nonoka_dir, slots_dir, 'apply-bundle', '--bundle', bundle_path, '--sha256', bundle_sha, '--apply', ok=False)
    assert '正在运行' in blocked
    (run_dir / f'{os.getpid()}.json').unlink()

    # Apply team bundle -> backs up personal, swaps sqlite+rendered, preserves glossary/.
    applied = _run_slots(nonoka_dir, slots_dir, 'apply-bundle', '--bundle', bundle_path, '--sha256', bundle_sha, '--apply')
    assert applied['active'] == 'team-default' and applied['previous'] == 'personal'
    assert glossary_file.read_text(encoding='utf-8') == '{"game":"genshin"}'

    # Real Nonoka v0.10.0 finesub_knowledge_host reads and edits the team store cleanly.
    listing = _nonoka_manage(nonoka_dir, tmp_path, 'list')['result']
    assert [e['name'] for e in listing['entries']] == ['晴海']
    eid = listing['entries'][0]['id']
    cur = _nonoka_manage(nonoka_dir, tmp_path, 'read', id=eid)['result']
    assert '[天气] 晴' in cur['content']
    saved = _nonoka_manage(nonoka_dir, tmp_path, 'save', id=eid, version=cur['version'],
                           content=cur['content'].replace('晴', '阴'))['result']
    assert not saved['warnings']

    # Status detects newly learned local edits in Nonoka before switching.
    st = _run_slots(nonoka_dir, slots_dir, 'status')
    assert st['has_unsaved_edits'] is True and st['glossary_files'] == 1

    # Switching back to personal auto-saves team edits and restores personal library + keeps glossary.
    sw = _run_slots(nonoka_dir, slots_dir, 'switch', '--slot', 'personal', '--apply')
    assert sw['active'] == 'personal' and sw['saved_previous_edits'] is True
    assert [e['name'] for e in _nonoka_manage(nonoka_dir, tmp_path, 'list')['result']['entries']] == ['私人追番']
    assert glossary_file.read_text(encoding='utf-8') == '{"game":"genshin"}'

    # Switching back to team-default keeps the previously learned edit ('阴').
    _run_slots(nonoka_dir, slots_dir, 'rollback', '--apply')
    reloaded = _nonoka_manage(nonoka_dir, tmp_path, 'read', id=eid)['result']
    assert '[天气] 阴' in reloaded['content']

    # Read-only extract-source from personal slot strips private [中之人] lines by default and never touches source.
    extract_out = tmp_path / 'personal-extract.zip'
    ex = _run_slots(nonoka_dir, slots_dir, 'extract-source',
                    '--source', slots_dir / 'personal' / 'live' / 'knowledge.sqlite',
                    '--out', extract_out, '--finesub-src', NONOKA_SRC, '--include-local')
    assert ex['method'] == 'native-sqlite-backup' and ex['exported_count'] == 1
    with zipfile.ZipFile(extract_out) as z:
        assert '[中之人]' in z.read('rendered/common/私人追番.md').decode('utf-8')

    # Explicitly selecting a Markdown folder cannot infer native visibility.
    extract_sanitized = tmp_path / 'personal-sanitized.zip'
    ex2 = _run_slots(nonoka_dir, slots_dir, 'extract-source',
                     '--source', slots_dir / 'personal' / 'live' / 'rendered',
                     '--out', extract_sanitized)
    assert ex2['skipped_private_lines'] == 1
    with zipfile.ZipFile(extract_sanitized) as z:
        assert '[中之人]' not in z.read('rendered/common/私人追番.md').decode('utf-8')

    # Diff extraction against team bundle only exports modified entries.
    diff_out = tmp_path / 'team-diff.zip'
    ex3 = _run_slots(nonoka_dir, slots_dir, 'extract-source',
                     '--source', nonoka_dir, '--finesub-src', NONOKA_SRC, '--include-local', '--out', diff_out, '--diff-against', bundle_path)
    assert ex3['exported_count'] == 1 and ex3['skipped_unchanged'] == 0

    # A second installation into the same team must keep locally learned edits.
    again = _run_slots(nonoka_dir, slots_dir, 'apply-bundle', '--bundle', bundle_path, '--sha256', bundle_sha, '--apply')
    assert again['previous'] == 'team-default' and again['active'] != again['previous']
    _run_slots(nonoka_dir, slots_dir, 'rollback', '--apply')
    assert '[天气] 阴' in _nonoka_manage(nonoka_dir, tmp_path, 'read', id=eid)['result']['content']


def test_slot_swap_rolls_back_on_rendered_rename_failure(tmp_path, monkeypatch):
    monkeypatch.syspath_prepend(str(ROOT / 'scripts'))
    import nonoka_slots as slots
    source, target = tmp_path / 'new', tmp_path / 'old #1'
    for folder in (source, target):
        (folder / 'rendered').mkdir(parents=True)
        (folder / 'rendered/test.md').write_text(folder.name, encoding='utf-8')
        db = sqlite3.connect(folder / 'knowledge.sqlite')
        db.execute('CREATE TABLE item (name TEXT)')
        db.execute('INSERT INTO item VALUES (?)', (folder.name,))
        db.commit()
        db.close()
    before = slots.inventory_knowledge(target)
    rename = slots._rename_payload

    def fail_on_rendered(src, dst):
        if src.name == 'rendered' and dst == target / 'rendered':
            raise PermissionError('busy')
        rename(src, dst)

    monkeypatch.setattr(slots, '_rename_payload', fail_on_rendered)
    with pytest.raises(PermissionError, match='busy'):
        slots.copy_knowledge_payload(source, target)
    assert slots.inventory_knowledge(target) == before
    monkeypatch.setattr(slots, '_rename_payload', rename)
    slots.copy_knowledge_payload(target, source)
    assert (source / 'rendered/test.md').read_text(encoding='utf-8') == 'old #1'


def test_desktop_import_validates_export_before_converting(tmp_path, monkeypatch):
    importer = runpy.run_path(str(ROOT / 'desktop/nonoka_import.py'))
    monkeypatch.chdir(tmp_path)
    for profile in node_markdown.NODE_PROFILES:
        assert importer['validate_profile'](node_markdown.release_profile(profile)) == profile
    files = {'common/index.md': '', 'streamer/index.md': '', 'common/A.md': '# A\n文本。\n'}

    def read(extra=None, **overrides):
        raw = compat.make_zip({**files, **(extra or {})})
        (tmp_path / 'release.zip').write_bytes(raw)
        return importer['read_release']({'subjects': 1, 'sha256': compat.digest(raw), **overrides})

    assert read(profile='legacy-preserve')[1] == {'common/A.md': '# A\n文本。\n'}
    with pytest.raises(ValueError, match='SHA-256'):
        read(sha256='0' * 64)
    with pytest.raises(ValueError, match='版本与发布记录'):
        read(profile='finesub-0.10.0')
    meta = node_markdown.release_profile('finesub-0.10.0')
    with pytest.raises(ValueError, match='引擎来源'):
        read({'finesub-review-profile.json': json.dumps({**meta, 'engine_reference': 'other'})})
    with pytest.raises(ValueError, match='专用兼容工具'):
        read({'finesub-review-compat.json': '{}'})
    with pytest.raises(ValueError, match='重复'):
        read({'common/a.md': '# a\n'})
    for path in ('common/../evil.md', '/common/A.md', 'common/CON.md', 'translation/good-example.md'):
        with pytest.raises(ValueError, match='无法完整导入'):
            read({path: 'unexpected'})
    assert not (tmp_path / 'knowledge').exists()


def test_desktop_extraction_rejects_unrelated_or_unsafe_databases(tmp_path):
    snapshot = runpy.run_path(str(ROOT / 'desktop/nonoka_import.py'))['snapshot_database']
    source = tmp_path / '其他 #1.sqlite'
    db = sqlite3.connect(source)
    try:
        db.execute('CREATE TABLE data (k TEXT)')
        db.commit()
        with pytest.raises(ValueError, match='请选择'):
            snapshot(source, tmp_path / 'unrelated')
        db.execute('CREATE VIEW derived AS SELECT * FROM data')
        db.commit()
        with pytest.raises(ValueError, match='不支持'):
            snapshot(source, tmp_path / 'view')
        db.execute('DROP VIEW derived')
        db.execute('CREATE TRIGGER change AFTER INSERT ON data BEGIN DELETE FROM data; END')
        db.commit()
        with pytest.raises(ValueError, match='不支持'):
            snapshot(source, tmp_path / 'trigger')
    finally:
        db.close()


@pytest.mark.skipif(not _has_nonoka_fixture(), reason='Requires the pinned Nonoka host')
def test_desktop_extract_reads_committed_wal_and_respects_native_visibility(tmp_path):
    live = tmp_path / 'source'
    content = '# 晴海\n天气记录。\n## 档案\n- [本名] 晴海\n- [备注] 私人笔记\n'
    native.verify('finesub-0.9.0', {'common/晴海.md': {'content': content}},
                  src=NONOKA_SRC, target=live, compact_store=True)
    source = tmp_path / '他人的知识库 #1.sqlite'
    shutil.copyfile(live / 'knowledge.sqlite', source)
    adapter = ROOT / 'desktop/nonoka_import.py'
    with tempfile.TemporaryDirectory(dir=ROOT / 'test-results') as resources:
        package = Path(resources) / 'installed/nonoka_x/engines/finesub-knowledge'
        shutil.copytree(NONOKA_SRC.parent, package, ignore=shutil.ignore_patterns('__pycache__'))

        def extract(name, include=False):
            work = tmp_path / name
            work.mkdir()
            env = {k: v for k, v in os.environ.items() if k.upper() in ('PATH', 'SYSTEMROOT', 'WINDIR')}
            env.update({k: str(work) for k in ('HOME', 'APPDATA', 'LOCALAPPDATA', 'USERPROFILE', 'TMP', 'TEMP')})
            opts = {'operation': 'extract', 'source': str(source), 'includeLocal': include}
            result = subprocess.run([sys.executable, '-B', '-I', '-X', 'utf8', str(adapter), resources],
                                    cwd=work, env=env, input=json.dumps(opts),
                                    capture_output=True, encoding='utf-8', timeout=60)
            assert result.returncode == 0, result.stdout + result.stderr
            return json.loads((work / 'documents.json').read_text(encoding='utf-8'))

        private = extract('private')
        assert private['documents'] == [] and private['skippedSubjects'] == 1
        db = sqlite3.connect(source)
        try:
            assert db.execute('PRAGMA journal_mode=WAL').fetchone() == ('wal',)
            db.execute('PRAGMA wal_autocheckpoint=0')
            db.execute("UPDATE node_versions SET visibility='shareable' "
                       "WHERE local_id IN (SELECT local_id FROM nodes WHERE kind='subject')")
            db.commit()
            wal = Path(str(source) + '-wal')
            before = [compat.digest(p.read_bytes()) for p in (source, wal)]
            # The new public subject is committed. This pending child update must not be visible.
            db.execute("UPDATE node_versions SET visibility='shareable' WHERE visibility='local'")
            mixed = extract('mixed')
            assert mixed['schema'] == 6 and mixed['skippedSubjects'] == 0 and mixed['skippedNodes'] > 0
            assert len(mixed['documents']) == 1 and '晴海' in mixed['documents'][0]['body']
            assert '私人笔记' not in json.dumps(mixed, ensure_ascii=False)
            full = extract('opt-in', include=True)
            assert full['skippedNodes'] == 0 and '私人笔记' in full['documents'][0]['body']
            assert [compat.digest(p.read_bytes()) for p in (source, wal)] == before
        finally:
            db.rollback()
            db.close()


@pytest.mark.skipif(not _has_nonoka_fixture(), reason='Requires the pinned Nonoka host')
@pytest.mark.parametrize('profile', ['legacy-preserve', 'finesub-0.9.0', 'finesub-0.10.0'])
def test_desktop_converts_earlier_releases_in_an_isolated_store(tmp_path, profile):
    from test_node_knowledge import COMMON, STREAMER, STYLE
    from test_workflow import document
    docs = {'common/作品.md': COMMON, 'streamer/主播.md': STREAMER, 'style/团队风格.md': STYLE}
    if profile == 'legacy-preserve':
        docs.update({f'common/词条{i}.md': document(f'词条{i}').replace('辛苦柑', f'别名{i}') for i in range(17)})
    files, report = compat.build_files(docs, profile)
    assert not report['errors']
    if profile == 'legacy-preserve':
        assert len(files) == 22
    raw = compat.make_zip(files)
    (tmp_path / 'release.zip').write_bytes(raw)
    info = dict(subjects=len(docs), profile=profile, releaseName='合成版本', releaseId='test', sha256=compat.digest(raw),
                teamName='测试团队', teamSlug='test')
    env = {k: v for k, v in os.environ.items() if k.upper() in ('PATH', 'SYSTEMROOT', 'WINDIR')}
    env.update({key: str(tmp_path) for key in ('HOME', 'APPDATA', 'LOCALAPPDATA', 'USERPROFILE', 'TMP', 'TEMP')})
    # Use a short fixture path: pytest's nested Windows paths can exceed MAX_PATH.
    (ROOT / 'test-results').mkdir(exist_ok=True)
    with tempfile.TemporaryDirectory(dir=ROOT / 'test-results') as resources:
        package = Path(resources) / 'installed/nonoka_x/engines/finesub-knowledge'
        shutil.copytree(NONOKA_SRC.parent, package, ignore=shutil.ignore_patterns('__pycache__'))
        result = subprocess.run([sys.executable, '-B', '-I', '-X', 'utf8',
                                 str(ROOT / 'desktop/nonoka_import.py'), resources],
                                cwd=tmp_path, env=env, input=json.dumps(info),
                                capture_output=True, encoding='utf-8', timeout=60)
    assert not result.returncode, result.stdout + result.stderr
    bundle = tmp_path / 'nonoka.zip'
    with zipfile.ZipFile(bundle) as archive:
        manifest = json.loads(archive.read('finesub-review-team-manifest.json'))
        assert manifest['subjects'] == len(docs) and manifest['release']['sha256'] == info['sha256']
        assert all(compat.digest(archive.read(name)) == digest for name, digest in manifest['files'].items())
    live = tmp_path / 'live'
    _run_slots(live, tmp_path / 'slots', 'apply-bundle', '--bundle', bundle,
               '--sha256', compat.digest(bundle.read_bytes()), '--apply')
    listing = _nonoka_manage(live, tmp_path, 'list')['result']['entries']
    assert {e['category'] + '/' + e['name'] + '.md' for e in listing} == docs.keys()
    ids = {e['name']: e['id'] for e in listing}
    for name, phrase in [('作品', '主人公：描述含|竖线。'), ('主播', '开场问候'), ('团队风格', '多人台词')]:
        content = _nonoka_manage(live, tmp_path, 'read', id=ids[name])['result']['content']
        assert phrase in content
        if name == '作品':
            assert content.count('- [别名] 作品别称') == 1
    # FineSub stores extracted misheard terms in the matching index, not the visible description.
    db = sqlite3.connect((live / 'knowledge.sqlite').resolve().as_uri() + '?mode=ro', uri=True)
    try:
        assert db.execute("SELECT 1 FROM items JOIN item_versions USING (item_id) "
                          "WHERE field='misheard' AND valid_to_rev IS NULL AND value=?", ('ヒロ',)).fetchone()
    finally:
        db.close()


def test_unversioned_inventory_matches_desktop_and_python(tmp_path, monkeypatch):
    monkeypatch.syspath_prepend(str(ROOT / 'scripts'))
    import nonoka_slots as slots

    fixture = json.loads((ROOT / 'desktop/testdata/slot_inventory.json').read_text(encoding='utf-8'))
    root = tmp_path / 'knowledge'
    (root / 'rendered/empty').mkdir(parents=True)
    assert slots.inventory_knowledge(root) == slots.sha256_bytes(b'{}')
    for name, text in fixture['files'].items():
        p = root / name
        p.parent.mkdir(parents=True, exist_ok=True)
        p.write_bytes(text.encode())
    assert slots.inventory_knowledge(root) == fixture['go']
    for key in ('go', 'python'):
        state_dir = tmp_path / key
        entry = {'inventory': fixture[key], 'kind': 'personal'}
        state = {'format': slots.STATE_FORMAT, 'active': 'personal', 'slots': {'personal': entry}}
        slots.write_state(state_dir, state)
        assert not slots.cmd_status(root, state_dir)['has_unsaved_edits']
        assert slots.read_state(state_dir) == state
        assert not slots._save_back_active_slot(root, state_dir, state)
        assert entry['inventory'] == fixture['go'] and entry['inventory_version'] == 1
        assert not (state_dir / 'personal').exists()
    (root / 'knowledge.sqlite').write_bytes(b'changed')
    assert slots.cmd_status(root, state_dir)['has_unsaved_edits']


def test_missing_engine_never_substitutes_rendered_for_sqlite(tmp_path, monkeypatch):
    for var in ('REVIEW_FS09_SRC', 'REVIEW_FS10_SRC'):
        monkeypatch.delenv(var, raising=False)
    root, slots = tmp_path / 'local', tmp_path / 'slots'
    md = root / 'rendered/common/角色.md'
    md.parent.mkdir(parents=True)
    md.write_text('# 角色\n普通资料。\n<!-- 旧资料\n不能分享 -->\n## 档案\n- [ 真实姓名 ] 不可外发\n- [本名] 角色\n', encoding='utf-8')
    (root / 'knowledge.sqlite').write_bytes(b'broken')
    output = tmp_path / 'filtered.zip'
    assert '--finesub-src' in _run_slots(root, slots, 'extract-source', '--source', root, '--out', output, ok=False)
    assert not output.exists()
    result = _run_slots(root, slots, 'extract-source', '--source', root / 'rendered', '--out', output)
    assert '可见性' in result['warning'] and result['entries'] == ['common/角色.md']
    with zipfile.ZipFile(output) as z:
        text = z.read('rendered/common/角色.md').decode()
        assert '本名' in text and '不能分享' not in text and '不可外发' not in text


@pytest.mark.parametrize('profile', native.SOURCES)
def test_cli_native_filter_never_leaks_hidden_rows_or_falls_back(tmp_path, monkeypatch, profile):
    if not native.configured(profile):
        pytest.skip('Requires the matching pinned engine')
    src = Path(os.environ[native.SOURCES[profile]])
    root, slots = tmp_path / 'local', tmp_path / 'slots'
    name = 'common/月湾.md'
    content = '# 月湾\n合成游戏。\n## 档案\n- [本名] 月湾\n## 角色\n- ルミナ|露米娜|Lumina|领航员。\n'
    native.verify(profile, {
        name: {'content': content, 'kind': '游戏'},
        'common/月湾·私密.md': {'content': '# 月湾·私密\n隐藏关系。\n## 档案\n- [本名] 月湾·私密\n', 'kind': '游戏'},
    }, src=src, target=root, compact_store=True)
    hidden = root / 'rendered/common/隐藏.md'
    hidden.write_text('# 隐藏\n禁止回退。', encoding='utf-8')
    output = tmp_path / 'filtered.zip'
    args = ('extract-source', '--source', root, '--out', output, '--finesub-src', src)
    result = _run_slots(root, slots, *args)
    assert result['exported_count'] == 0 and result['skipped_local_subjects'] == 2
    with zipfile.ZipFile(output) as z:
        assert z.namelist() == ['source-manifest.json']
    db = sqlite3.connect(root / 'knowledge.sqlite')
    try:
        db.execute("UPDATE node_versions SET visibility=CASE WHEN local_id IN "
                   "(SELECT local_id FROM nodes WHERE kind='term') THEN 'local' ELSE 'shareable' END")
        subjects = dict(db.execute("SELECT json_extract(payload, '$.surface'), local_id FROM node_versions "
                                   "WHERE valid_to_rev IS NULL AND local_id IN "
                                   "(SELECT local_id FROM nodes WHERE kind='subject')"))
        public, private = subjects['月湾'], subjects['月湾·私密']
        db.execute("UPDATE node_versions SET visibility='local' WHERE local_id=?", (private,))
        rev = db.execute("SELECT max(rev) FROM revisions").fetchone()[0]
        db.execute("INSERT INTO links (link_id, created_rev) VALUES ('fixture', ?)", (rev,))
        db.execute("INSERT INTO link_versions (link_id, valid_from_rev, source_id, rel, target_id) "
                   "VALUES ('fixture', ?, ?, 'part_of', ?)", (rev, private, public))
        db.execute("INSERT INTO line_acks (node_id, rev, value, created_at) VALUES (?, ?, '过往标记', CURRENT_TIMESTAMP)",
                   (public, rev))
        db.commit()
    finally:
        db.close()
    result = _run_slots(root, slots, *args)
    assert result['skipped_local_nodes'] >= 1 and result['exported_count'] == 1
    with zipfile.ZipFile(output) as z:
        assert '[本名] 月湾' in z.read('rendered/' + name).decode()
        all_text = ''.join(z.read(path).decode() for path in z.namelist())
        for secret in ['ルミナ', 'Lumina', '领航员', '隐藏', '禁止回退', '私密', '过往标记']:
            assert secret not in all_text
    monkeypatch.syspath_prepend(str(ROOT / 'scripts'))
    import nonoka_slots
    model_paths = set()
    nonoka_slots.cmd_extract_source(root, output, finesub_src=src, include_local=True, model_paths=model_paths)
    assert model_paths == set()
    with zipfile.ZipFile(output) as z:
        assert 'Lumina' in z.read('rendered/' + name).decode()
