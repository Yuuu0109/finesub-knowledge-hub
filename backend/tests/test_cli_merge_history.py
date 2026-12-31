"""The CLI keeps the personal store's history, never the team store's."""
from contextlib import closing
import io
import json
import os
from pathlib import Path
import sqlite3
import sys
import zipfile

import pytest

from app import compat, native

ROOT = Path(__file__).resolve().parents[2]
if str(ROOT / 'scripts') not in sys.path:
    sys.path.insert(0, str(ROOT / 'scripts'))
import local_runner


PROFILE = 'finesub-0.10.0'
pytestmark = pytest.mark.skipif(not native.configured(PROFILE), reason='Requires pinned standalone FineSub')


def docs(**entries):
    return {f'common/{name}.md': {'content': f'# {name}\n合成地点。\n## 档案\n- [本名] {name}\n## 背景\n- {line}\n'}
            for name, line in entries.items()}


def add_history(db, key):
    subject = db.execute("SELECT local_id FROM node_versions WHERE valid_to_rev IS NULL "
                         "AND json_extract(payload,'$.surface')='云岸'").fetchone()[0]
    rev = db.execute('SELECT MAX(rev) FROM revisions').fetchone()[0]
    db.execute("""INSERT INTO events
        (dedupe_key,trace_id,kind,opportunity,task_id,subject_id,rev,algo_version)
        VALUES (?,'trace','selected','match','prior',?,?,'test')""", (key, subject, rev))
    db.execute("""INSERT INTO evidence
        (dedupe_key,node_id,field_path,value_hash,verdict,evidence_kind,task_id,algo_version)
        VALUES (?,?,'payload.surface','hash','accepted','test','prior','test')""", (key, subject))
    return subject


def test_cli_uses_same_personal_snapshot_with_wal_and_hidden_subjects(tmp_path):
    src = Path(os.environ['REVIEW_FS10_SRC'])
    personal = tmp_path / 'personal'
    original = docs(**{'云岸': '[活动] 散步', '小岛': '[天气] 雾', '.隐藏': '[天气] 阴'})
    native.verify(PROFILE, original, src=src, target=personal, compact_store=True)
    raw, _ = native.build_nonoka_bundle(PROFILE, docs(云岸='[天气] 晴', 远山='[天气] 雪'), src=src)
    with zipfile.ZipFile(io.BytesIO(raw)) as z:
        files = {name: z.read(name) for name in z.namelist()}
    team_db = tmp_path / 'team.sqlite'
    team_db.write_bytes(files['knowledge.sqlite'])
    with closing(sqlite3.connect(team_db)) as db:
        add_history(db, 'team')
        db.commit()
    files['knowledge.sqlite'] = team_db.read_bytes()
    manifest = json.loads(files[native.BUNDLE_MANIFEST])
    manifest['files']['knowledge.sqlite'] = compat.digest(files['knowledge.sqlite'])
    files[native.BUNDLE_MANIFEST] = json.dumps(manifest)
    team = tmp_path / 'team.zip'
    team.write_bytes(compat.make_zip(files))

    output = tmp_path / 'merged.zip'
    with closing(sqlite3.connect(personal / 'knowledge.sqlite')) as db:
        db.execute('PRAGMA journal_mode=WAL')
        ident = add_history(db, 'personal')
        db.commit()
        prior = db.execute('SELECT * FROM revisions ORDER BY rev').fetchall()
        add_history(db, 'uncommitted')
        report = local_runner.run_local_merge(team, personal, provider=None, finesub_src=src, out_bundle=output)
        assert db.execute('SELECT * FROM revisions ORDER BY rev').fetchall() == prior
        db.rollback()
    assert report['preserved_personal_history'] and report['subjects'] == 4
    assert not report['ai']['unresolved_conflicts']
    with zipfile.ZipFile(output) as z:
        text = z.read('rendered/common/云岸.md').decode()
        assert '[天气] 晴' in text and '[活动] 散步' in text
        assert '[天气] 阴' in z.read('rendered/common/.隐藏.md').decode()
        merged = tmp_path / 'merged.sqlite'
        merged.write_bytes(z.read('knowledge.sqlite'))
    with closing(sqlite3.connect(merged)) as db:
        assert db.execute('PRAGMA integrity_check').fetchone() == ('ok',)
        revisions = db.execute('SELECT * FROM revisions ORDER BY rev').fetchall()
        assert revisions[:len(prior)] == prior and len(revisions) > len(prior)
        assert db.execute('SELECT dedupe_key,subject_id FROM events').fetchall() == [('personal', ident)]
        assert db.execute('SELECT dedupe_key,node_id FROM evidence').fetchall() == [('personal', ident)]
        assert db.execute("SELECT local_id FROM node_versions WHERE valid_to_rev IS NULL "
                          "AND json_extract(payload,'$.surface')='云岸'").fetchall() == [(ident,)]


def test_cli_refuses_dirty_rendered_files_and_unsafe_store_without_fallback(tmp_path):
    src = Path(os.environ['REVIEW_FS10_SRC'])
    personal = tmp_path / 'personal'
    native.verify(PROFILE, docs(云岸='[天气] 晴'), src=src, target=personal, compact_store=True)
    team, output = tmp_path / 'team.zip', tmp_path / 'merged.zip'
    team.write_bytes(native.build_nonoka_bundle(PROFILE, docs(小岛='[天气] 雾'), src=src)[0])
    db_path = personal / 'knowledge.sqlite'
    entry = personal / 'rendered/common/云岸.md'
    original = entry.read_bytes()
    entry.write_bytes(original + '尚未入库的修改'.encode())
    opts = dict(provider=None, finesub_src=src, out_bundle=output)
    with pytest.raises(ValueError, match='未收录的修改'):
        local_runner.run_local_merge(team, db_path, **opts)
    assert not output.exists() and '尚未入库' in entry.read_text(encoding='utf-8')
    entry.write_bytes(original)
    with closing(sqlite3.connect(db_path)) as db:
        db.execute('CREATE VIEW unexpected AS SELECT 1')
    before = db_path.read_bytes()
    with pytest.raises(ValueError, match='只读提取失败'):
        local_runner.run_local_merge(team, db_path, **opts)
    assert not output.exists() and db_path.read_bytes() == before
