"""Standalone CLI integration with fresh data, native activity leases and synthetic keys."""
import json
import os
from pathlib import Path
import subprocess
import sys

import pytest
from app import compat
from app.db import Release, Session
from app.worker import run_once
from test_workflow import approve, client, isolated_database, latest, publish, upload

ROOT = Path(__file__).resolve().parents[2]
PROFILE = 'finesub-0.10.0'
SRC = os.getenv('REVIEW_FS10_SRC')
pytestmark = pytest.mark.skipif(not SRC, reason='Requires the pinned standalone src')


def tool(tmp_path, *args, success=True):
    env = {k: v for k, v in os.environ.items() if k.upper() in ('PATH', 'SYSTEMROOT', 'WINDIR', 'TEMP', 'TMP')}
    env.update(HOME=str(tmp_path), USERPROFILE=str(tmp_path), APPDATA=str(tmp_path), LOCALAPPDATA=str(tmp_path))
    for name in ('user-data', 'tasks'):
        (tmp_path / name).mkdir(exist_ok=True)
    command = [sys.executable, '-B', '-I', '-X', 'utf8', str(ROOT / 'scripts/team_library.py'),
               '--finesub-src', SRC, '--team-dir', str(tmp_path / 'team'),
               '--user-data', str(tmp_path / 'user-data'), '--tasks', str(tmp_path / 'tasks'), *map(str, args)]
    result = subprocess.run(command, capture_output=True, timeout=35, cwd=tmp_path, env=env, encoding='utf-8')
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
    assert a.post('/api/releases', json={'name':'恢复', 'rollback_id':first}).is_success
    assert run_once()
    row = m.get('/api/releases').json()[0]
    assert row['current'] and row['parent_id'] == second and row['rollback_of'] == first
    assert row['report']['delta'][0]['operation'] == 'changed'
    (one / 'rendered/common/云岸.md').write_text('本地未合并内容', encoding='utf-8')
    assert '本地更改' in tool(tmp_path, *args, '--apply', success=False)
    with Session.begin() as db:
        db.get(Release, second).artifact = b'corrupt synthetic bytes'
    assert m.get(f'/api/releases/{second}/package').status_code == 409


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
                old = share.fetch_snapshot(url)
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
