"""End-to-end verification of Nonoka precompiled bundle release, slot switching, glossary preservation, and read-only SQLite extraction."""
import json
import os
from pathlib import Path
import sqlite3
import subprocess
import sys
import zipfile

import pytest

from app import compat, native
from test_workflow import approve, client, isolated_database, latest, publish, upload

ROOT = Path(__file__).resolve().parents[2]
NONOKA_PKG = ROOT / 'test-results' / 'native-team' / 'nonoka' / 'engines' / 'finesub-knowledge'
NONOKA_SRC = Path(os.getenv('REVIEW_FS09_SRC') or (NONOKA_PKG / 'src'))


def _has_nonoka_fixture():
    return (NONOKA_SRC.parent / 'UPSTREAM.json').is_file() and (NONOKA_SRC.parent / 'adapter').is_dir()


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

    # Default extract (without --include-local) removes private [中之人] line from rendered fallback too.
    extract_sanitized = tmp_path / 'personal-sanitized.zip'
    ex2 = _run_slots(nonoka_dir, slots_dir, 'extract-source',
                     '--source', slots_dir / 'personal' / 'live',
                     '--out', extract_sanitized)
    assert ex2['skipped_private_lines'] == 1
    with zipfile.ZipFile(extract_sanitized) as z:
        assert '[中之人]' not in z.read('rendered/common/私人追番.md').decode('utf-8')

    # Diff extraction against team bundle only exports modified entries.
    diff_out = tmp_path / 'team-diff.zip'
    ex3 = _run_slots(nonoka_dir, slots_dir, 'extract-source',
                     '--source', nonoka_dir, '--out', diff_out, '--diff-against', bundle_path)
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
