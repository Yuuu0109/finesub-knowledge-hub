"""Standalone CLI integration with fresh data, native activity leases and synthetic keys."""
import json
import os
from pathlib import Path
import subprocess
import sys

import pytest
from app import compat
from fastapi.testclient import TestClient
from sqlalchemy import select

from app.db import Audit, Decision, Entry, Release, Revision, Session
from app.main import app
from app.worker import run_once
from test_workflow import approve, client, isolated_database, latest, publish, upload

ROOT = Path(__file__).resolve().parents[2]
PROFILE = 'finesub-0.10.0'
SRC = os.getenv('REVIEW_FS10_SRC')
pytestmark = pytest.mark.skipif(not SRC, reason='Requires the pinned standalone src')


def tool(tmp_path, *args, success=True, blocked=False):
    env = {k: v for k, v in os.environ.items() if k.upper() in ('PATH', 'SYSTEMROOT', 'WINDIR', 'TEMP', 'TMP')}
    env.update(HOME=str(tmp_path), USERPROFILE=str(tmp_path), APPDATA=str(tmp_path), LOCALAPPDATA=str(tmp_path))
    for name in ('user-data', 'tasks'):
        (tmp_path / name).mkdir(exist_ok=True)
    command = [sys.executable, '-B', '-I', '-X', 'utf8', str(ROOT / 'scripts/team_library.py'),
               '--finesub-src', SRC, '--team-dir', str(tmp_path / 'team'),
               '--user-data', str(tmp_path / 'user-data'), '--tasks', str(tmp_path / 'tasks'), *map(str, args)]
    result = subprocess.run(command, capture_output=True, timeout=35, cwd=tmp_path, env=env, encoding='utf-8')
    if blocked:
        assert result.returncode == 2 and json.loads(result.stdout)['blocked'], result.stderr + result.stdout
    else:
        assert (result.returncode == 0) is success, result.stderr + result.stdout
    return json.loads(result.stdout) if success else result.stderr


def test_package_publish_download_stage_lock_and_rollback(tmp_path, monkeypatch):
    monkeypatch.syspath_prepend(SRC)
    from finesub_bootstrap.locks import holding_activity
    a, m = client(), client('member')
    a.put('/api/settings', json={'name': '隔离演示', 'profile': PROFILE})
    text = '# 云岸\n合成场景。\n## 档案\n- [本名] 云岸\n## 背景\n- [天气] 晴\n'

    def build(content):
        upload(a, {'common/云岸.md':content})
        r = latest(a)
        approve(a, r)
        rid = publish(a, [r])
        report = m.get('/api/releases').json()[0]['report']
        package = m.get(f'/api/releases/{rid}/package')
        assert package.status_code == 200, report
        assert report['sha256'] == compat.digest(package.content)
        assert m.get(f'/api/releases/{rid}/download?archive=true').status_code == 403
        path = tmp_path / f'{rid}.zip'
        path.write_bytes(package.content)
        return rid, ['--package', path, '--sha256', report['sha256']]

    first, args = build(text)
    assert tool(tmp_path, *args)['dry_run'] and not (tmp_path / 'team').exists()
    assert 'SHA-256' in tool(tmp_path, *args[:-1], '0'*64, '--apply', success=False)
    one = Path(tool(tmp_path, *args, '--apply')['current'])
    assert '[天气] 晴' in (one / 'rendered/common/云岸.md').read_text(encoding='utf-8')
    assert tool(tmp_path, *args, '--apply')['unchanged']
    second, args = build(text.replace('晴', '雨'))
    with holding_activity(tmp_path / 'user-data'):
        assert '未切换' in tool(tmp_path, *args, '--apply', success=False)
        assert tool(tmp_path, '--status')['current'] == str(one)
    next_version = tool(tmp_path, *args, '--apply')
    assert next_version['backup'] == str(one)
    two = Path(next_version['current'])
    assert '[天气] 雨' in (two / 'rendered/common/云岸.md').read_text(encoding='utf-8')
    assert tool(tmp_path, '--rollback', '--apply')['rollback'] == str(one)
    assert tool(tmp_path, '--status')['current'] == str(one)
    assert a.post('/api/releases', json={'name':'恢复', 'rollback_id':first, 'revision_ids':[latest(a)['id']]}).status_code == 422
    assert TestClient(app).get(f'/api/releases/{first}/package').status_code == 401
    preview = f'/api/releases/{first}/rollback-preview'
    assert m.get(preview).status_code == 403
    plan = a.get(preview).json()
    assert plan['parent_id'] == second and plan['compensating']
    item = plan['items'][0]
    assert item['before'] == text.replace('晴', '雨') and item['after'] == text
    action = {'name': '恢复', 'notes': '已核对', 'rollback_id': first}
    assert a.post('/api/releases', json=action).status_code == 409
    assert a.post('/api/releases', json={**action, 'expected_parent': first}).status_code == 409
    assert a.post('/api/releases', json={**action, 'expected_parent': second}).is_success
    assert run_once()
    row = m.get('/api/releases').json()[0]
    assert row['current'] and row['parent_id'] == second and row['rollback_of'] == first
    assert row['report']['delta'][0]['operation'] == 'changed'
    rid = row['report']['delta'][0]['revision_id']
    assert rid not in (item['prior'], item['desired'])
    with Session.begin() as db:
        revision = db.get(Revision, rid)
        assert revision.parent_id == item['prior'] and revision.content == text
        assert db.get(Release, first).snapshot[item['entry_id']] == item['desired']
        assert db.scalar(select(Decision).where(Decision.revision_id == rid)).reason == '已核对'
        assert db.scalar(select(Audit).where(Audit.target_id == rid, Audit.action == 'release.compensate'))
    assert a.get(preview).status_code == 409  # no effective difference
    (one / 'rendered/common/云岸.md').write_text('本地未合并内容', encoding='utf-8')
    assert '本地更改' in tool(tmp_path, *args, '--apply', success=False)
    with Session.begin() as db:
        db.get(Release, second).artifact = b'corrupt synthetic bytes'
    assert m.get(f'/api/releases/{second}/package').status_code == 409


def test_compensation_restores_deletes_and_preserves_pending_on_failure(monkeypatch):
    from test_contributions import DOC, send, stamps

    a = client()
    a.put('/api/settings', json={'name': '隔离', 'profile': PROFILE})
    upload(a, {'common/彩舟.md': DOC, 'common/小岛.md': DOC.replace('彩舟', '小岛')})
    entries = a.get('/api/entries').json()['items']
    for r in entries:
        approve(a, r)
    first = publish(a, entries)
    opts = {'delete_path': 'common/彩舟.md'}
    preview = send(a, None, first, extra=opts)
    assert send(a, None, first, stamps(preview), extra=opts).is_success
    deleted = next(r for r in a.get('/api/entries').json()['items'] if r['operation'] == 'delete')
    approve(a, deleted)
    second = publish(a, [deleted])
    entry_id = deleted['entry_id']

    def restore(target, base, operation):
        plan = a.get(f'/api/releases/{target}/rollback-preview').json()
        assert plan['parent_id'] == base
        assert len(plan['items']) == 1 and plan['items'][0]['operation'] == operation
        task = a.post('/api/releases', json={'name': '核对撤销', 'rollback_id': target, 'expected_parent': base})
        assert task.is_success, task.text
        assert run_once()
        return a.get('/api/releases').json()[0]

    with monkeypatch.context() as env:
        env.delenv('REVIEW_FS10_SRC')
        assert restore(first, second, 'new')['status'] == 'failed'
    with Session.begin() as db:
        assert db.get(Entry, entry_id).current_revision == deleted['id']
        assert not db.scalar(select(Audit).where(Audit.action == 'release.compensate'))
    restored = restore(first, second, 'new')
    assert restored['current'] and restored['count'] == 2
    removed = restore(second, restored['id'], 'deleted')
    assert removed['current'] and removed['count'] == 1
    with Session.begin() as db:
        final = db.get(Entry, entry_id)
        assert final.current_revision == final.published_revision == removed['report']['delta'][0]['revision_id']
        assert db.get(Revision, final.current_revision).operation == 'delete'
    again = restore(first, removed['id'], 'new')
    assert again['current'] and again['count'] == 2
    updated = DOC.replace('车站', '码头')
    assert send(a, updated, again['id'], stamps(send(a, updated, again['id']))).is_success
    assert a.get(f'/api/releases/{second}/rollback-preview').status_code == 409
    assert a.post('/api/releases', json={'name': '冲突', 'rollback_id': second, 'expected_parent': again['id']}).status_code == 409


def test_native_push_review_signature_and_pull(tmp_path, monkeypatch):
    pytest.importorskip('cryptography')
    monkeypatch.syspath_prepend(SRC)
    from finesub.llm.knowledge.node.repo import KnowledgeRepo
    from finesub.llm.knowledge.share.server import ShareService
    from finesub.llm.knowledge.share.signing import generate_key_file, load_private_key
    from finesub.llm.knowledge.share.exchange import build_push_bundle, strip_local_maps
    from app import native

    key_path = tmp_path / 'fixture.key'
    pub = generate_key_file(key_path)
    service = ShareService(tmp_path / 'server', maintainer_token='synthetic', signing_key=load_private_key(key_path))
    root = tmp_path / 'contributor'
    native.verify(PROFILE, {'common/蓝杉.md': {'content': '# 蓝杉\n合成人物\n## 档案\n- [本名] 蓝杉\n'}}, target=root)
    repo = KnowledgeRepo.open(root, auto_import=False)
    try:
        subject = repo.subjects()[0]
        with repo.store.begin('user') as txn:
            txn.update_node(subject.local_id, visibility='shareable')
        bundle = strip_local_maps(build_push_bundle(repo.store, [subject.local_id]))
        token = service.register()['token']
        queue_id = service.push(token, bundle)['queue_id']
        item = service.lease('synthetic')['items'][0]
        service.verdict('synthetic', queue_id=queue_id, lease_token=item['lease_token'],
                        expected_version=item['verdict_version'], verdict='approve', override='isolated synthetic fixture')
        snapshot = service.snapshot()
    finally:
        KnowledgeRepo.forget(root)
        service.close()
    file = tmp_path / 'signed.json'
    file.write_text(json.dumps(snapshot), encoding='utf-8')
    flags = ['--snapshot', file, '--trusted-key', pub, '--apply']
    assert '未切换' in tool(tmp_path, '--snapshot', file, '--apply', success=False)
    result = tool(tmp_path, *flags)
    assert result['subjects'] == 1 and result['verification'] == 'native-signed-snapshot'
    assert tool(tmp_path, *flags)['unchanged']
    assert '签名库' in tool(tmp_path, '--rollback', '--apply', success=False)
    snapshot['content']['nodes'][0]['payload']['intro'] = '内容不同'
    file.write_text(json.dumps(snapshot), encoding='utf-8')
    assert '未切换' in tool(tmp_path, *flags, success=False)
    assert tool(tmp_path, '--status')['current'] == result['current']


def test_native_http_share_and_conditional_update(tmp_path, monkeypatch):
    """Communicate only with FineSub's official server bound to 127.0.0.1."""
    from threading import Thread
    import secrets

    pytest.importorskip('cryptography')
    monkeypatch.syspath_prepend(SRC)
    from finesub.llm.knowledge.node.repo import KnowledgeRepo
    from finesub.llm.knowledge.share import client as share
    from finesub.llm.knowledge.share.server import serve
    from finesub.llm.knowledge.share.signing import generate_key_file, load_private_key
    from finesub.llm.knowledge.share.exchange import build_push_bundle, strip_local_maps
    from app import native

    key_path = tmp_path / 'test.key'
    pub = generate_key_file(key_path)
    other = generate_key_file(tmp_path / 'other.key')
    maintain = secrets.token_urlsafe(32)
    httpd = serve(tmp_path / 'local-http', port=0, maintainer_token=maintain, signing_key=load_private_key(key_path))
    server = Thread(target=httpd.serve_forever, daemon=True)
    server.start()
    try:
        url = f'http://127.0.0.1:{httpd.server_port}'
        flags = ['--remote', url, '--trusted-key', pub]
        assert '--remote' in tool(tmp_path, '--apply', success=False)
        assert '可信公钥' in tool(tmp_path, '--remote', '/', '--trusted-key', pub, success=False)
        assert '可信公钥' in tool(tmp_path, '--remote', url, success=False)
        assert '可信公钥' in tool(tmp_path, '--remote', url + '?key=test', '--trusted-key', pub, success=False)
        token = share.register(url)
        for index, title in enumerate(('青山', '远海')):
            root = tmp_path / f'contributor-{index}'
            native.verify(PROFILE, {f'common/{title}.md': {
                'content': f'# {title}\n合成名称\n## 档案\n- [本名] {title}\n'}}, target=root)
            repo = KnowledgeRepo.open(root, auto_import=False)
            try:
                subject = repo.subjects()[0]
                with repo.store.begin('user') as txn:
                    txn.update_node(subject.local_id, visibility='shareable')
                bundle = strip_local_maps(build_push_bundle(repo.store, [subject.local_id]))
                queue_id = share.push_bundle(url, bundle, token=token)['queue_id']
                item = share.lease_queue(url, maintainer_token=maintain, queue_id=queue_id)['items'][0]
                share.post_verdict(url, maintainer_token=maintain, queue_id=queue_id,
                                   lease_token=item['lease_token'], expected_version=item['verdict_version'],
                                   verdict='approve', override='isolated synthetic HTTP fixture')
            finally:
                KnowledgeRepo.forget(root)
            if not index:
                # Anonymous GET is allowed by upstream. A valid signature is not access control.
                old = share.fetch_snapshot(url)
                assert old['content']['nodes']
                assert '未切换' in tool(tmp_path, '--remote', url, '--trusted-key', other, '--apply', success=False)
                assert tool(tmp_path, *flags)['dry_run']
                assert not (tmp_path / 'team').exists()
            result = tool(tmp_path, *flags, '--apply')
            assert result['subjects'] == index + 1 and result['remote'] == url
            assert share.fetch_snapshot(url, known_chain_hash=result['chain_hash']) is share.UNCHANGED
            unchanged = tool(tmp_path, *flags)
            assert unchanged['unchanged'] and unchanged['server_rev'] == result['server_rev']
        assert result['server_rev'] > old['server_rev']
        stale = tmp_path / 'old.json'
        stale.write_text(json.dumps(old), encoding='utf-8')
        assert '未切换' in tool(tmp_path, '--snapshot', stale, '--trusted-key', pub, '--apply', success=False)
        assert tool(tmp_path, '--status')['current'] == result['current']
    finally:
        httpd.shutdown()
        httpd.server_close()
        httpd.share_service.close()
        server.join(timeout=5)


@pytest.mark.parametrize('choice', ['incoming', 'local'])
def test_native_prose_conflict_isolated_then_reverified(tmp_path, monkeypatch, choice):
    pytest.importorskip('cryptography')
    monkeypatch.syspath_prepend(SRC)
    from finesub.llm.knowledge.node.repo import KnowledgeRepo
    from finesub.llm.knowledge.share import conflicts
    from finesub.llm.knowledge.share.exchange import build_push_bundle, strip_local_maps
    from finesub.llm.knowledge.share.server import ShareService
    from finesub.llm.knowledge.share.signing import generate_key_file, load_private_key
    from finesub.llm.knowledge.share.sync import apply_snapshot
    from app import native

    key_path = tmp_path / 'signing.key'
    pub = generate_key_file(key_path)
    service = ShareService(tmp_path / 'server', maintainer_token='synthetic', signing_key=load_private_key(key_path))
    source = tmp_path / 'author'
    native.verify(PROFILE, {'common/蓝杉.md': {'content': '# 蓝杉\n原简介\n## 档案\n- [本名] 蓝杉\n'}}, target=source)
    repo = KnowledgeRepo.open(source, auto_import=False)
    file = tmp_path / 'snapshot.json'
    flags = ['--snapshot', file, '--trusted-key', pub]

    def publish_intro(intro):
        subject = repo.subjects()[0]
        with repo.store.begin('user') as txn:
            txn.update_node(subject.local_id, visibility='shareable', payload={**subject.payload, 'intro': intro})
        bundle = strip_local_maps(build_push_bundle(repo.store, [subject.local_id]))
        queue_id = service.push(service.register()['token'], bundle)['queue_id']
        item = service.lease('synthetic', queue_id=queue_id)['items'][0]
        service.verdict('synthetic', queue_id=queue_id, lease_token=item['lease_token'],
                        expected_version=item['verdict_version'], verdict='approve', override='isolated synthetic fixture')
        snapshot = service.snapshot()
        file.write_text(json.dumps(snapshot), encoding='utf-8')
        return snapshot

    try:
        original = publish_intro('原简介')
        active = Path(tool(tmp_path, *flags, '--apply')['current'])
        # A second contributor starts with the published canonical identity.
        KnowledgeRepo.forget(source)
        source = tmp_path / 'editor'
        repo = KnowledgeRepo.open(source, auto_import=False)
        apply_snapshot(repo.store, original, remote=original['corpus_id'], trusted_key=pub)
        updated = publish_intro('新简介')
    finally:
        KnowledgeRepo.forget(source)
        service.close()
    team = tmp_path / 'team'
    before = (team / 'team-current.json').read_bytes()
    preview = tool(tmp_path, *flags)
    assert preview['dry_run'] and preview['blocked'] and not list(team.glob('pending-*'))
    assert before == (team / 'team-current.json').read_bytes()
    assert preview['diverged_moves'] == 0
    row, = preview['conflicts']
    assert (row['kind'], row['field'], row['local'], row['incoming']) == ('prose', 'intro', '原简介', '新简介')
    blocked = tool(tmp_path, *flags, '--apply', blocked=True)
    pending = blocked['folder']
    assert blocked['current'] == str(active)
    assert conflicts.open_conflicts(team / pending) == [row]
    assert tool(tmp_path, *flags, '--apply', blocked=True)['folder'] == pending
    assert tool(tmp_path, '--status')['pending']['folder'] == pending
    assert '不匹配' in tool(tmp_path, '--discard-pending', active.name, '--apply', success=False)
    from finesub_bootstrap.locks import holding_lock
    from finesub.llm.knowledge.base import knowledge_lock_path
    with holding_lock(knowledge_lock_path(team / pending), timeout=0):
        assert '未切换' in tool(tmp_path, '--discard-pending', pending, '--apply', success=False)
        assert tool(tmp_path, '--status')['current'] == str(active)
    assert tool(tmp_path, '--discard-pending', pending)['dry_run'] and (team / pending).is_dir()
    if choice == 'local':
        extra = team / pending / 'manual-edit.md'
        extra.write_text('人工整理', encoding='utf-8')
        status = tool(tmp_path, '--status')
        assert status['current'] == str(active) and status['pending_warning']
        assert '本地更改' in tool(tmp_path, *flags, '--resume', pending, '--apply', success=False)
    cancelled = tool(tmp_path, '--discard-pending', pending, '--apply')
    assert cancelled['current'] == str(active)
    if choice == 'local':
        assert cancelled['cleanup_warning'] and extra.is_file()
    else:
        assert not (team / pending).exists()
    pending = tool(tmp_path, *flags, '--apply', blocked=True)['folder']
    resume = [*flags, '--resume', pending]
    assert '逐项选择' in tool(tmp_path, *resume, '--apply', success=False)
    resume.extend(['--choose', row['conflict_id'] + '=' + choice])
    file.write_text(json.dumps(original), encoding='utf-8')
    assert '原快照' in tool(tmp_path, *resume, '--apply', success=False)
    file.write_text(json.dumps(updated), encoding='utf-8')
    assert tool(tmp_path, *resume)['resolved_fields'] == 1
    assert tool(tmp_path, '--status')['current'] == str(active)
    result = tool(tmp_path, *resume, '--apply')
    target = Path(result['current'])
    assert target != active and result['backup'] == str(active)
    assert not (team / pending).exists() and not conflicts.open_conflicts(target)
    assert '原简介' in (active / 'rendered/common/蓝杉.md').read_text(encoding='utf-8')
    assert ('新简介' if choice == 'incoming' else '原简介') in (target / 'rendered/common/蓝杉.md').read_text(encoding='utf-8')
    assert tool(tmp_path, *flags, '--apply')['unchanged']
    assert 'pending' not in tool(tmp_path, '--status')


def test_diverged_move_never_activates_and_failed_cleanup_preserves_status(tmp_path, monkeypatch):
    monkeypatch.syspath_prepend(SRC)
    monkeypatch.syspath_prepend(str(ROOT / 'scripts'))
    from finesub.llm.knowledge.share import signing, sync
    import team_library

    # A managed root rejects local edits before pulling, so supply the native
    # report here to exercise the extra guard if a move ever reaches the CLI.
    report = sync.PullReport(remote='fixture', server_rev=2, diverged_moves=1)
    monkeypatch.setattr(signing, 'verify_signature', lambda *_: None)
    monkeypatch.setattr(sync, 'apply_snapshot', lambda *a, **kw: report)
    raw = json.dumps({'corpus_id': 'fixture', 'chain_hash': 'synthetic'}).encode()
    folder = 'pending-' + '1' * 32
    blocked = team_library.signed(raw, 'fixture', None, None, tmp_path / folder)
    assert blocked['blocked'] and blocked['diverged_moves'] == 1 and not blocked['conflicts']
    with pytest.raises(ValueError, match='移动分歧'):
        team_library.signed(raw, 'fixture', None, None, tmp_path / 'retry', resume=blocked)
    record = {'inventory': team_library.inventory(tmp_path / folder), 'folder': folder}
    def busy(_):
        raise PermissionError('busy')
    monkeypatch.setattr(team_library.shutil, 'rmtree', busy)
    assert 'busy' in team_library.cleanup_pending(tmp_path, record)['cleanup_warning']
