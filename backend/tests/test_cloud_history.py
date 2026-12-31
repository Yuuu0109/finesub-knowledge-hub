"""Publish only approved changes over a trusted, isolated copy of the last release."""
from contextlib import closing
import io
import json
import sqlite3
import zipfile

import pytest

from app import compat, native
from app.db import Entry, Release, Session
from app.worker import run_once
from test_workflow import approve, client, isolated_database, latest, publish, upload

PROFILE = 'finesub-0.10.0'
DOC = '# 云岸\n合成地点。\n## 档案\n- [本名] 云岸\n## 背景\n- [天气] 晴\n'
PATH = 'common/云岸.md'
OTHER = 'common/小岛.md'
pytestmark = pytest.mark.skipif(not native.configured(PROFILE), reason='Requires pinned standalone FineSub')


def unpack(raw):
    with zipfile.ZipFile(io.BytesIO(raw)) as z:
        return {name: z.read(name) for name in z.namelist()}


def seed_learning(tmp_path, bundle):
    """Represent learning already present in the server's own first SQLite release."""
    path = tmp_path / 'seed.sqlite'
    files = unpack(bundle)
    path.write_bytes(files['knowledge.sqlite'])
    with closing(sqlite3.connect(path)) as db:
        ident = db.execute("SELECT local_id FROM nodes WHERE kind='subject' ORDER BY local_id").fetchone()[0]
        rev = db.execute('SELECT MAX(rev) FROM revisions').fetchone()[0]
        db.execute("""INSERT INTO events
            (dedupe_key,trace_id,kind,opportunity,task_id,subject_id,rev,algo_version)
            VALUES ('event','trace','selected','match','prior',?,?,'test')""", (ident, rev))
        db.execute("""INSERT INTO evidence
            (dedupe_key,node_id,field_path,value_hash,verdict,evidence_kind,task_id,algo_version)
            VALUES ('evidence',?,'payload.surface','hash','accepted','test','prior','test')""", (ident,))
        db.commit()
    files['knowledge.sqlite'] = path.read_bytes()
    manifest = json.loads(files[native.BUNDLE_MANIFEST])
    manifest['files']['knowledge.sqlite'] = compat.digest(files['knowledge.sqlite'])
    files[native.BUNDLE_MANIFEST] = json.dumps(manifest)
    return compat.make_zip(files)


def read_release(admin, release_id, tmp_path):
    response = admin.get(f'/api/releases/{release_id}/nonoka-bundle')
    assert response.is_success, response.text
    files = unpack(response.content)
    path = tmp_path / f'{release_id}.sqlite'
    path.write_bytes(files['knowledge.sqlite'])
    with closing(sqlite3.connect(path)) as db:
        assert db.execute('PRAGMA integrity_check').fetchone() == ('ok',)
        assert db.execute('PRAGMA foreign_key_check').fetchone() is None
        history = {
            'subjects': db.execute("SELECT * FROM nodes WHERE kind='subject' ORDER BY local_id").fetchall(),
            'events': db.execute('SELECT * FROM events ORDER BY event_id').fetchall(),
            'evidence': db.execute('SELECT * FROM evidence ORDER BY evidence_id').fetchall(),
            'revisions': db.execute('SELECT * FROM revisions ORDER BY rev').fetchall(),
        }
    return response.content, files, history


def test_publish_then_rollback_append_revisions_and_preserve_learning(tmp_path, monkeypatch):
    admin = client()
    assert admin.put('/api/settings', json={'name': '隔离', 'profile': PROFILE}).is_success
    docs = {PATH: DOC, OTHER: DOC.replace('云岸', '小岛')}
    upload(admin, docs)
    entries = admin.get('/api/entries').json()['items']
    for entry in entries:
        approve(admin, entry)
    original_builder = native.build_nonoka_bundle

    def build_first(*args, **kwargs):
        bundle, report = original_builder(*args, **kwargs)
        return seed_learning(tmp_path, bundle), report

    with monkeypatch.context() as env:
        env.setattr(native, 'build_nonoka_bundle', build_first)
        first = publish(admin, entries)
    old_bundle, _, old = read_release(admin, first, tmp_path)
    assert len(old['events']) == len(old['evidence']) == 1
    upload(admin, {PATH: DOC.replace('晴', '雨'), OTHER: docs[OTHER].replace('晴', '雾')})
    current = {entry['path']: entry for entry in admin.get('/api/entries').json()['items']}
    for entry in current.values():
        approve(admin, entry)
    # An altered queued snapshot must not smuggle in another approved edit.
    queued = publish(admin, [current[PATH]], run=False)
    with Session.begin() as db:
        release = db.get(Release, queued)
        release.snapshot = {e['entry_id']: e['id'] for e in current.values()}
    assert run_once()
    assert admin.get('/api/settings').json()['latest_release'] == first
    with Session.begin() as db:
        failed = db.get(Release, queued)
        assert failed.status == 'failed' and '已选修订' in str(failed.report)
    second = publish(admin, [current[PATH]])
    updated_bundle, files, updated = read_release(admin, second, tmp_path)
    assert '雨' in files['rendered/' + PATH].decode()
    assert '晴' in files['rendered/' + OTHER].decode()
    report = admin.get('/api/releases').json()[0]['report']['native']
    assert report['inherited_from'] == first
    assert report['native_changes'] == dict(created=0, updated=1, retired=0, unchanged=1)

    result = admin.post('/api/releases', json={'name': '恢复', 'rollback_id': first, 'expected_parent': second})
    assert result.is_success and run_once()
    _, restored_files, restored = read_release(admin, result.json()['id'], tmp_path)
    assert '晴' in restored_files['rendered/' + PATH].decode()
    for prior, after in ((old, updated), (updated, restored)):
        for key in ('subjects', 'events', 'evidence'):
            assert prior[key] == after[key]
        assert prior['revisions'] == after['revisions'][:len(prior['revisions'])]
        assert len(prior['revisions']) < len(after['revisions'])
    assert admin.get(f'/api/releases/{first}/nonoka-bundle').content == old_bundle
    assert admin.get(f'/api/releases/{second}/nonoka-bundle').content == updated_bundle


def test_damaged_release_never_falls_back_to_rebuilding():
    admin = client()
    assert admin.put('/api/settings', json={'name': '隔离', 'profile': PROFILE}).is_success
    upload(admin, {PATH: DOC})
    initial = latest(admin)
    approve(admin, initial)
    first = publish(admin, [initial])
    upload(admin, {PATH: DOC.replace('晴', '雨')})
    change = latest(admin)
    approve(admin, change)
    with Session.begin() as db:
        parent = db.get(Release, first)
        original = parent.nonoka_bundle
        parent.nonoka_bundle = original + b'corrupt'
    failed = publish(admin, [change])
    with Session.begin() as db:
        release = db.get(Release, failed)
        assert release.status == 'failed' and 'SHA-256' in str(release.report)
        assert release.nonoka_bundle is None
        assert db.get(Entry, initial['entry_id']).published_revision == initial['id']
        db.get(Release, first).nonoka_bundle = None
    missing = publish(admin, [change])
    with Session.begin() as db:
        assert db.get(Release, missing).status == 'failed'
        parent = db.get(Release, first)
        db.expunge(parent)
    assert admin.get('/api/settings').json()['latest_release'] == first
    parent.nonoka_bundle = original
    assert native._published_store(parent, PROFILE, parent.team_id, first) == unpack(original)['knowledge.sqlite']
    for error in ('path', 'file', 'version', 'team'):
        files = unpack(original)
        manifest = json.loads(files[native.BUNDLE_MANIFEST])
        if error == 'path':
            files['rendered/../unsafe'] = b'unsafe'
        elif error == 'file':
            files['knowledge.sqlite'] += b'corrupt'
        elif error == 'version':
            manifest['schema'] = 5
        else:
            manifest['team']['id'] = 'another-team'
        files[native.BUNDLE_MANIFEST] = json.dumps(manifest)
        parent.nonoka_bundle = compat.make_zip(files)
        parent.report = {**parent.report, 'nonoka_bundle_size': len(parent.nonoka_bundle),
                         'nonoka_bundle_sha256': compat.digest(parent.nonoka_bundle)}
        with pytest.raises(ValueError):
            native._published_store(parent, PROFILE, parent.team_id, first)


@pytest.mark.parametrize('has_digest', [False, True])
def test_earlier_markdown_only_release_has_explicit_history_start(has_digest):
    admin = client()
    assert admin.put('/api/settings', json={'name': '隔离', 'profile': PROFILE}).is_success
    upload(admin, {PATH: DOC})
    initial = latest(admin)
    approve(admin, initial)
    first = publish(admin, [initial])
    with Session.begin() as db:
        parent = db.get(Release, first)
        parent.nonoka_bundle = None
        report = {k: v for k, v in parent.report.items() if not k.startswith('nonoka_')}
        if not has_digest:
            report.pop('sha256')
        parent.report = report
    upload(admin, {PATH: DOC.replace('晴', '雨')})
    change = latest(admin)
    approve(admin, change)
    second = publish(admin, [change])
    row = admin.get('/api/releases').json()[0]
    assert row['current'] and row['id'] == second
    assert '本次开始记录原生修订历史' in str(row['report']['warnings'])
    assert row['report']['native']['native_changes']['created'] == 1
