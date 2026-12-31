"""Ephemeral browser-test server. Never imports an existing database or secrets."""
import os
import sys
import threading
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
data = Path(os.environ['REVIEW_DATA_DIR']).resolve()
assert data.is_relative_to((ROOT / 'test-results').resolve()) and data.name.startswith('workbench-')
assert not (data / 'review.db').exists(), 'Use a fresh fixture directory'
os.environ['DATABASE_URL'] = f'sqlite:///{data / "review.db"}'
sys.path.insert(0, str(ROOT / 'backend'))

from app.db import AccessGate, DEFAULT_TEAM_ID, Session, TeamAdmin, User, init_db
from app.security import hash_password
from app.worker import run_once
import uvicorn

init_db()
with Session.begin() as db:
    db.add(AccessGate(id=1, passphrase_hash=hash_password(os.environ['REVIEW_TEST_PASSPHRASE'])))
    admin = User(username='review-test-admin', name='审核管理员', role='admin', password=hash_password(os.environ['REVIEW_TEST_PASSWORD']))
    db.add(admin)
    db.flush()
    db.add(TeamAdmin(team_id=DEFAULT_TEAM_ID, user_id=admin.id))

def worker():
    import time
    while True:
        if not run_once():
            time.sleep(.2)

# A disconnected Chromium socket can linger in the Windows event loop.
server = uvicorn.Server(uvicorn.Config(
    'app.main:app', host='127.0.0.1', port=int(os.environ['REVIEW_TEST_PORT']),
    timeout_graceful_shutdown=3, log_level='warning'))


def stop_on_disconnect():
    # The parent owns the pipe. EOF also covers a terminated test runner,
    # including on Windows where a venv launcher may sit between us.
    sys.stdin.buffer.read(1)
    server.should_exit = True


threading.Thread(target=worker, daemon=True).start()
threading.Thread(target=stop_on_disconnect, daemon=True).start()
server.run()
