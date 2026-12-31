"""Safe Nonoka Sub X knowledge slot manager and read-only SQLite source extractor.

Manages isolated knowledge slots (`personal`, `team-<slug>`, `merged-<slug>`)
for Nonoka Sub X's fixed `%APPDATA%\\Nonoka X\\engines\\finesub-knowledge\\knowledge\\`
directory without touching `glossary/`, while enforcing process/lock guards,
automatic personal backup, and automatic save-back of newly learned local edits.
"""
from __future__ import annotations

import argparse
from contextlib import ExitStack, contextmanager
import ctypes
import hashlib
import io
import json
import os
from pathlib import Path
import re
import shutil
import sqlite3
import subprocess
import sys
import tempfile
import time
import zipfile

STATE_FORMAT = 'finesub-review-nonoka-slots-1'
BUNDLE_FORMAT = 'finesub-review-nonoka-bundle-1'
STATE_FILE = 'slots-state.json'
SLOT_NAME_RE = re.compile(r'^[a-z0-9][a-z0-9._-]{0,63}$')
MAX_BUNDLE_BYTES = 128 * 1024 * 1024
PRIVATE_FIELD = re.compile(r'^\s*(?:[-*+]\s*)?\[\s*(?:中之人|真实姓名|隐私)\s*\]')
INVENTORY_VERSION = 1


def default_nonoka_knowledge_dir() -> Path:
    appdata = os.getenv('APPDATA')
    if appdata:
        return Path(appdata) / 'Nonoka X' / 'engines' / 'finesub-knowledge' / 'knowledge'
    return Path.home() / '.config' / 'Nonoka X' / 'engines' / 'finesub-knowledge' / 'knowledge'


def default_slots_dir() -> Path:
    appdata = os.getenv('APPDATA')
    if appdata:
        profile = Path(appdata) / 'FineSub Knowledge Hub'
        legacy = Path(appdata) / 'FineSub Review'
        # Let the desktop move the whole profile before creating a second one.
        if legacy.is_dir() and not profile.exists():
            return legacy / 'nonoka-slots'
        return profile / 'nonoka-slots'
    return Path.home() / '.local' / 'share' / 'finesub-review' / 'nonoka-slots'


def sha256_bytes(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def ensure_regular(path: Path) -> Path:
    if path.is_symlink() or getattr(path, 'is_junction', lambda: False)():
        raise ValueError(f'拒绝符号链接或联接点：{path}')
    return path


def _pid_alive(pid: int) -> bool:
    if pid <= 0:
        return False
    if os.name == 'nt':
        PROCESS_QUERY_LIMITED_INFORMATION = 0x1000
        STILL_ACTIVE = 259
        handle = ctypes.windll.kernel32.OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION, False, pid)
        if not handle:
            return False
        try:
            code = ctypes.c_ulong()
            if not ctypes.windll.kernel32.GetExitCodeProcess(handle, ctypes.byref(code)):
                return False
            return code.value == STILL_ACTIVE
        finally:
            ctypes.windll.kernel32.CloseHandle(handle)
    try:
        os.kill(pid, 0)
        return True
    except ProcessLookupError:
        return False
    except PermissionError:
        return True


def check_nonoka_idle(nonoka_dir: Path) -> None:
    """Fail closed if Nonoka's knowledge host is running or holding locks."""
    run_dir = nonoka_dir.with_name(nonoka_dir.name + '.run')
    if run_dir.is_dir():
        for entry in run_dir.iterdir():
            if entry.suffix != '.json':
                continue
            pids = set()
            if entry.stem.isdigit():
                pids.add(int(entry.stem))
            try:
                data = json.loads(entry.read_text(encoding='utf-8'))
                for key in ('pid', 'owner'):
                    if isinstance(data.get(key), int):
                        pids.add(data[key])
            except (OSError, json.JSONDecodeError):
                pass
            for pid in sorted(pids):
                if _pid_alive(pid):
                    raise ValueError(f'检测到 Nonoka 知识库进程正在运行（PID {pid}），请先完全退出 Nonoka 后再切换')
    db_path = nonoka_dir / 'knowledge.sqlite'
    if db_path.is_file():
        conn = sqlite3.connect(str(db_path), timeout=0)
        try:
            conn.execute('BEGIN IMMEDIATE')
            conn.rollback()
        except sqlite3.OperationalError as exc:
            raise ValueError('Nonoka 知识库数据库正被占用，请先关闭 Nonoka 后重试') from exc
        finally:
            conn.close()


@contextmanager
def hold_lock_file(lock_path: Path):
    lock_path.parent.mkdir(parents=True, exist_ok=True)
    handle = open(lock_path, 'a+b')
    locked = False
    try:
        if os.name == 'nt':
            import msvcrt
            try:
                handle.seek(0)
                msvcrt.locking(handle.fileno(), msvcrt.LK_NBLCK, 1)
                locked = True
            except OSError as exc:
                raise ValueError(f'知识库写锁被占用（{lock_path.name}），请先关闭 Nonoka 或等待其他任务结束') from exc
        else:
            import fcntl
            try:
                fcntl.flock(handle.fileno(), fcntl.LOCK_EX | fcntl.LOCK_NB)
                locked = True
            except OSError as exc:
                raise ValueError(f'知识库写锁被占用（{lock_path.name}），请先关闭 Nonoka 或等待其他任务结束') from exc
        yield
    finally:
        if locked:
            if os.name == 'nt':
                import msvcrt
                handle.seek(0)
                msvcrt.locking(handle.fileno(), msvcrt.LK_UNLCK, 1)
            else:
                import fcntl
                fcntl.flock(handle.fileno(), fcntl.LOCK_UN)
        handle.close()


def sqlite_online_copy(src_db: Path, dst_db: Path) -> None:
    """Copy a SQLite database safely using SQLite's online backup API (never mutates source)."""
    dst_db.parent.mkdir(parents=True, exist_ok=True)
    if dst_db.exists():
        dst_db.unlink()
    src = sqlite3.connect(src_db.resolve().as_uri() + '?mode=ro', uri=True, timeout=5)
    try:
        dst = sqlite3.connect(str(dst_db))
        try:
            src.backup(dst)
            dst.execute('PRAGMA journal_mode=DELETE')
            check = dst.execute('PRAGMA integrity_check').fetchone()
            if not check or check[0] != 'ok':
                raise ValueError(f'SQLite 备份完整性校验失败：{check}')
        finally:
            dst.close()
    finally:
        src.close()


def _inventory_files(folder: Path) -> dict[str, str]:
    """Digest knowledge.sqlite and rendered/ only (never hashes glossary/)."""
    ensure_regular(folder)
    files: dict[str, str] = {}
    db_file = folder / 'knowledge.sqlite'
    if db_file.is_file():
        ensure_regular(db_file)
        files['knowledge.sqlite'] = sha256_bytes(db_file.read_bytes())
    rendered = folder / 'rendered'
    if rendered.is_dir():
        ensure_regular(rendered)
        for parent, dirs, names in os.walk(rendered):
            for name in sorted(dirs) + sorted(names):
                path = ensure_regular(Path(parent) / name)
                if path.is_file():
                    files[path.relative_to(folder).as_posix()] = sha256_bytes(path.read_bytes())
    return files


def _inventory_digest(files: dict[str, str]) -> str:
    # Keep the desktop's encoding/json format so pre-Hub desktops can still
    # use this file. The keys can be arbitrary UTF-8 relative paths.
    encoded = json.dumps(files, ensure_ascii=False, sort_keys=True, separators=(',', ':'))
    for char in '<>&\u2028\u2029':
        encoded = encoded.replace(char, f'\\u{ord(char):04x}')
    return sha256_bytes(encoded.encode('utf-8'))


def inventory_knowledge(folder: Path) -> str:
    return _inventory_digest(_inventory_files(folder))


def _matches_inventory(folder: Path, slot: dict, *, migrate: bool = False) -> bool:
    files = _inventory_files(folder)
    actual = _inventory_digest(files)
    version = slot.get('inventory_version', 0)
    if version not in (0, INVENTORY_VERSION):
        raise ValueError('无法识别知识库清单版本，请升级客户端')
    if slot.get('inventory') != actual:
        if version or slot.get('inventory') != sha256_bytes(json.dumps(files, sort_keys=True).encode('utf-8')):
            return False
    # Migrate only on writes and only after checking the exact live payload.
    if migrate and not version:
        slot.update(inventory=actual, inventory_version=INVENTORY_VERSION)
    return True


def _rename_payload(src: Path, dst: Path) -> None:
    """On Windows a newly copied directory can briefly reject a rename."""
    for delay in (.015, .03, .06, .12, .24, .48):
        try:
            src.rename(dst)
            return
        except PermissionError:
            if os.name != 'nt':
                raise
            time.sleep(delay)
    src.rename(dst)


def copy_knowledge_payload(src_dir: Path, dst_dir: Path) -> None:
    """Stage the DB and rendered/ together. Never touch glossary/."""
    ensure_regular(dst_dir).mkdir(parents=True, exist_ok=True)
    db = ensure_regular(src_dir / 'knowledge.sqlite')
    if not db.is_file():
        raise ValueError('源知识库缺少 knowledge.sqlite')
    stage = Path(tempfile.mkdtemp(prefix='.nonoka-swap-', dir=dst_dir))
    moves = []
    keep = False
    try:
        sqlite_online_copy(db, stage / 'knowledge.sqlite')
        rendered = ensure_regular(src_dir / 'rendered')
        if rendered.is_dir():
            shutil.copytree(rendered, stage / 'rendered')
        for name in ('rendered', 'knowledge.sqlite-wal', 'knowledge.sqlite-shm', 'knowledge.sqlite-journal', 'knowledge.sqlite'):
            current = ensure_regular(dst_dir / name)
            if current.exists():
                previous = stage / ('old-' + name)
                _rename_payload(current, previous)
                moves.append((previous, current))
        for name in ('knowledge.sqlite', 'rendered'):
            if (stage / name).exists():
                _rename_payload(stage / name, dst_dir / name)
                moves.append((dst_dir / name, stage / name))
    except BaseException:
        try:
            for src, dst in reversed(moves):
                _rename_payload(src, dst)
        except OSError as exc:
            keep = True
            raise ValueError(f'恢复失败，已保留备份 {stage}') from exc
        raise
    finally:
        if not keep:
            shutil.rmtree(stage, ignore_errors=True)


def read_state(slots_dir: Path) -> dict:
    pointer = slots_dir / STATE_FILE
    if not pointer.is_file():
        return {'format': STATE_FORMAT, 'active': None, 'previous': None, 'slots': {}}
    data = json.loads(pointer.read_text(encoding='utf-8'))
    if data.get('format') != STATE_FORMAT:
        raise ValueError('未知的 Nonoka 槽位状态格式')
    return data


def write_state(slots_dir: Path, state: dict) -> None:
    slots_dir.mkdir(parents=True, exist_ok=True)
    tmp = tempfile.NamedTemporaryFile(mode='w', encoding='utf-8', dir=slots_dir, delete=False)
    try:
        with tmp:
            json.dump(state, tmp, ensure_ascii=False, indent=2)
            tmp.flush()
            os.fsync(tmp.fileno())
        os.replace(tmp.name, slots_dir / STATE_FILE)
    finally:
        Path(tmp.name).unlink(missing_ok=True)


def verify_nonoka_bundle(bundle_path: Path, expected_sha256: str = '') -> tuple[dict, bytes]:
    with bundle_path.open('rb') as bundle:
        raw = bundle.read(MAX_BUNDLE_BYTES + 1)
    if len(raw) > MAX_BUNDLE_BYTES:
        raise ValueError('知识库包超过 128 MB 上限')
    actual_sha = sha256_bytes(raw)
    if expected_sha256 and actual_sha != expected_sha256.lower():
        raise ValueError('文件 SHA-256 与发布页记录不匹配，已拒绝导入')
    with zipfile.ZipFile(io.BytesIO(raw)) as z:
        if sum(i.file_size for i in z.infolist()) > MAX_BUNDLE_BYTES:
            raise ValueError('解压后内容超过 128 MB 上限')
        names = [i.filename for i in z.infolist() if not i.is_dir()]
        if 'finesub-review-team-manifest.json' not in names or 'knowledge.sqlite' not in names:
            raise ValueError('不是有效的 Nonoka 预编译团队包（缺少 manifest 或 knowledge.sqlite）')
        if z.getinfo('finesub-review-team-manifest.json').file_size > 4 * 1024 * 1024:
            raise ValueError('团队包清单超过 4 MB 上限')
        manifest = json.loads(z.read('finesub-review-team-manifest.json').decode('utf-8'))
        if manifest.get('format') != BUNDLE_FORMAT:
            raise ValueError('未知的 Nonoka 团队包格式')
        if (manifest.get('release') or {}).get('unresolved_merge'):
            raise ValueError('合并草稿仍有待确认的冲突，请核对后重新合并')
        declared = manifest.get('files') or {}
        if (not isinstance(declared, dict) or len(names) != len(set(names)) or 'knowledge.sqlite' not in declared or
                set(names) != set(declared) | {'finesub-review-team-manifest.json'}):
            raise ValueError('团队包的文件与清单不一致')
        for rel, digest in declared.items():
            if (rel != 'knowledge.sqlite' and not rel.startswith('rendered/') or
                    '\\' in rel or ':' in rel or any(part in ('', '.', '..') for part in rel.split('/'))):
                raise ValueError(f'压缩包包含非法路径：{rel}')
            if sha256_bytes(z.read(rel)) != digest:
                raise ValueError(f'压缩包内部文件校验失败：{rel}')
    manifest['bundle_sha256'] = actual_sha
    return manifest, raw


def unpack_verified_bundle(raw: bytes, target_dir: Path) -> None:
    target_dir.mkdir(parents=True, exist_ok=True)
    with zipfile.ZipFile(io.BytesIO(raw)) as z:
        for info in z.infolist():
            if info.is_dir():
                continue
            rel = info.filename.replace('\\', '/')
            if rel == 'finesub-review-team-manifest.json':
                dest = target_dir / rel
            elif rel == 'knowledge.sqlite' or rel.startswith('rendered/'):
                dest = target_dir / rel
            else:
                continue
            resolved = dest.resolve()
            if target_dir.resolve() not in resolved.parents and resolved != target_dir.resolve():
                raise ValueError(f'非法路径逃逸：{rel}')
            dest.parent.mkdir(parents=True, exist_ok=True)
            dest.write_bytes(z.read(info))
    # Verify sqlite integrity after extraction
    conn = sqlite3.connect((target_dir / 'knowledge.sqlite').resolve().as_uri() + '?mode=ro', uri=True)
    try:
        check = conn.execute('PRAGMA integrity_check').fetchone()
        if not check or check[0] != 'ok':
            raise ValueError(f'解压后的 knowledge.sqlite 损坏：{check}')
    finally:
        conn.close()


def _save_back_active_slot(nonoka_dir: Path, slots_dir: Path, state: dict) -> bool:
    """Preserve any new knowledge learned in Nonoka before switching away."""
    active = state.get('active')
    if not active or active not in state.get('slots', {}):
        # First-time onboarding: snapshot pre-existing Nonoka personal library if present.
        if (nonoka_dir / 'knowledge.sqlite').is_file() and 'personal' not in state.get('slots', {}):
            personal_dir = slots_dir / 'personal' / 'live'
            copy_knowledge_payload(nonoka_dir, personal_dir)
            inv = inventory_knowledge(personal_dir)
            state.setdefault('slots', {})['personal'] = {
                'kind': 'personal',
                'label': '个人知识库',
                'path': str(personal_dir),
                'inventory': inv, 'inventory_version': INVENTORY_VERSION,
                'updated_at': time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime()),
            }
            state['active'] = 'personal'
            return True
        return False
    slot = state['slots'][active]
    if not (nonoka_dir / 'knowledge.sqlite').is_file():
        return False
    if not _matches_inventory(nonoka_dir, slot, migrate=True):
        live_dir = slots_dir / active / 'live'
        copy_knowledge_payload(nonoka_dir, live_dir)
        slot['path'] = str(live_dir)
        slot.update(inventory=inventory_knowledge(live_dir), inventory_version=INVENTORY_VERSION)
        slot['dirty_saved_at'] = time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime())
        return True
    return False


def cmd_status(nonoka_dir: Path, slots_dir: Path) -> dict:
    state = read_state(slots_dir)
    active = state.get('active')
    has_live_db = (nonoka_dir / 'knowledge.sqlite').is_file()
    active_slot = state.get('slots', {}).get(active) if active else None
    has_unsaved_edits = bool(active_slot and has_live_db and not _matches_inventory(nonoka_dir, active_slot))
    glossary_dir = nonoka_dir / 'glossary'
    glossary_count = sum(1 for p in glossary_dir.rglob('*') if p.is_file()) if glossary_dir.is_dir() else 0
    return {
        'nonoka_dir': str(nonoka_dir),
        'slots_dir': str(slots_dir),
        'active': active,
        'previous': state.get('previous'),
        'has_live_db': has_live_db,
        'has_unsaved_edits': has_unsaved_edits,
        'glossary_files': glossary_count,
        'slots': state.get('slots', {}),
    }


def cmd_apply_bundle(nonoka_dir: Path, slots_dir: Path, bundle_path: Path, expected_sha256: str,
                     slot_name: str = '', apply: bool = False) -> dict:
    manifest, raw = verify_nonoka_bundle(bundle_path, expected_sha256)
    team_slug = (manifest.get('team') or {}).get('slug') or 'default'
    chosen_slot = slot_name or f'team-{team_slug}'
    if not SLOT_NAME_RE.fullmatch(chosen_slot) or chosen_slot == 'personal':
        raise ValueError(f'无效槽位名：{chosen_slot}')
    with ExitStack() as stack:
        if apply:
            stack.enter_context(hold_lock_file(nonoka_dir.with_name(nonoka_dir.name + '.lock')))
            stack.enter_context(hold_lock_file(slots_dir / '.slots.lock'))
            check_nonoka_idle(nonoka_dir)
        state = read_state(slots_dir)
        if not apply:
            return {
                'dry_run': True,
                'slot': chosen_slot,
                'manifest': manifest,
                'will_backup_personal': (nonoka_dir / 'knowledge.sqlite').is_file() and 'personal' not in state.get('slots', {}),
            }
        saved_previous = _save_back_active_slot(nonoka_dir, slots_dir, state)
        prev_active = state.get('active')
        if state['slots'].get(chosen_slot, {}).get('dirty_saved_at'):
            chosen_slot = f'{chosen_slot[:43]}-{time.time_ns()}'
        base_dir = slots_dir / chosen_slot / 'base'
        live_dir = slots_dir / chosen_slot / 'live'
        if base_dir.exists():
            shutil.rmtree(base_dir)
        unpack_verified_bundle(raw, base_dir)
        copy_knowledge_payload(base_dir, live_dir)
        copy_knowledge_payload(live_dir, nonoka_dir)
        inv = inventory_knowledge(nonoka_dir)
        local_label = state['slots'].get(chosen_slot, {}).get('local_label')
        state.setdefault('slots', {})[chosen_slot] = {
            'kind': 'merged' if chosen_slot.startswith('merged-') else 'team',
            'label': (manifest.get('team') or {}).get('name') or chosen_slot,
            **({'local_label': local_label} if local_label else {}),
            'path': str(live_dir),
            'base_path': str(base_dir),
            'bundle_sha256': manifest['bundle_sha256'],
            'release': manifest.get('release') or {},
            'team': manifest.get('team') or {},
            'profile': manifest.get('profile', ''),
            'subjects': manifest.get('subjects', 0),
            'inventory': inv, 'inventory_version': INVENTORY_VERSION,
            'updated_at': time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime()),
        }
        if prev_active and prev_active != chosen_slot:
            state['previous'] = prev_active
        state['active'] = chosen_slot
        write_state(slots_dir, state)
        return {
            'dry_run': False,
            'active': chosen_slot,
            'previous': state.get('previous'),
            'saved_previous_edits': saved_previous,
            'bundle_sha256': manifest['bundle_sha256'],
            'subjects': manifest.get('subjects', 0),
        }


def cmd_switch(nonoka_dir: Path, slots_dir: Path, target_slot: str, apply: bool = False) -> dict:
    with ExitStack() as stack:
        if apply:
            stack.enter_context(hold_lock_file(nonoka_dir.with_name(nonoka_dir.name + '.lock')))
            stack.enter_context(hold_lock_file(slots_dir / '.slots.lock'))
            check_nonoka_idle(nonoka_dir)
        state = read_state(slots_dir)
        slots = state.get('slots', {})
        if target_slot not in slots:
            raise ValueError(f'槽位不存在：{target_slot}')
        slot_path = Path(slots[target_slot]['path'])
        if not (slot_path / 'knowledge.sqlite').is_file():
            raise ValueError(f'槽位数据缺失：{slot_path}')
        if not apply:
            return {'dry_run': True, 'from': state.get('active'), 'to': target_slot}
        saved = _save_back_active_slot(nonoka_dir, slots_dir, state)
        prev = state.get('active')
        copy_knowledge_payload(slot_path, nonoka_dir)
        slots[target_slot].update(inventory=inventory_knowledge(nonoka_dir), inventory_version=INVENTORY_VERSION)
        if prev and prev != target_slot:
            state['previous'] = prev
        state['active'] = target_slot
        write_state(slots_dir, state)
        return {'dry_run': False, 'active': target_slot, 'previous': state.get('previous'), 'saved_previous_edits': saved}


def cmd_rollback(nonoka_dir: Path, slots_dir: Path, apply: bool = False) -> dict:
    state = read_state(slots_dir)
    prev = state.get('previous')
    if not prev:
        raise ValueError('没有可回退的上一个槽位')
    return cmd_switch(nonoka_dir, slots_dir, prev, apply=apply)


def _strip_private_lines(content: str, include_local: bool) -> tuple[str, int]:
    # Human edit history, check notes and related entries can occur inside
    # inline or multiline comments. Do not copy them into either projection.
    content = re.sub(r'<!--.*?-->', '', content, flags=re.S)
    if '<!--' in content:
        raise ValueError('知识文件中有未闭合的注释')
    lines = content.splitlines()
    kept = [line.rstrip() for line in lines if include_local or not PRIVATE_FIELD.match(line)]
    return '\n'.join(kept).strip() + '\n', len(lines) - len(kept)


def _extract_via_native(source: Path, finesub_src: Path, include_local: bool, check_shareable: bool,
                        personal_snapshot: dict | None = None) -> dict:
    """Use the desktop extractor in an isolated interpreter, with an operator-selected engine."""
    probe = """
import json, runpy, sys
from pathlib import Path
project, engine, source = map(Path, sys.argv[1:])
sys.path.insert(0, str(project / 'backend'))
from app.native import identify
profile = identify(engine)['profile']
bridge = runpy.run_path(str(project / 'desktop/nonoka_import.py'))
sys.path.insert(0, str(engine))
root = Path.cwd() / 'knowledge'
options = json.load(sys.stdin)
capture = options.pop('capture')
result = bridge['extract_documents'](root, source, **options)
if capture:
    from finesub.llm.knowledge.node.repo import KnowledgeRepo
    repo = KnowledgeRepo.open(root, auto_import=False)
    try:
        bridge['check_rendered_edits'](repo, source)
        result.update(profile=profile, rev=repo.rev)
    finally:
        KnowledgeRepo.forget(root)
    bridge['finish_database'](root / 'knowledge.sqlite')
print(json.dumps(result, ensure_ascii=False))
"""
    if personal_snapshot is not None:
        # check_rendered_edits copies the projection to the private staging
        # area. Do not follow links or copy unbounded auxiliary files there.
        rendered = ensure_regular(source.parent / 'rendered')
        size = 0
        if rendered.is_dir():
            for parent, dirs, names in os.walk(rendered):
                for name in dirs + names:
                    item = ensure_regular(Path(parent) / name)
                    if not item.is_dir():
                        if not item.is_file():
                            raise ValueError('rendered 中存在特殊文件，无法安全检查手动修改')
                        size += item.stat().st_size
                        if size > MAX_BUNDLE_BYTES:
                            raise ValueError('rendered 文件夹超过大小上限')
    with tempfile.TemporaryDirectory(prefix='extract-probe-') as tmp:
        env = {k: v for k, v in os.environ.items() if k.upper() in ('PATH', 'SYSTEMROOT', 'WINDIR', 'LANG')}
        env.update({k: tmp for k in ('HOME', 'USERPROFILE', 'APPDATA', 'LOCALAPPDATA', 'TEMP', 'TMP')})
        env['FINESUB_KNOWLEDGE_ROOT'] = str(Path(tmp) / 'knowledge')
        proc = subprocess.run(
            [sys.executable, '-B', '-I', '-X', 'utf8', '-c', probe,
             str(Path(__file__).resolve().parents[1]), str(finesub_src.resolve()), str(source.resolve())],
            cwd=tmp, env=env, capture_output=True, text=True, encoding='utf-8', timeout=60,
            input=json.dumps({'include_local': include_local, 'check_shareable': check_shareable,
                              'capture': personal_snapshot is not None}),
            creationflags=getattr(subprocess, 'CREATE_NO_WINDOW', 0),
        )
        if proc.returncode != 0:
            raise ValueError('原生只读提取失败，请检查引擎版本、知识库完整性及 rendered 中尚未收录的修改')
        result = json.loads(proc.stdout)
        if personal_snapshot is not None:
            db = Path(tmp) / 'knowledge/knowledge.sqlite'
            if db.stat().st_size > MAX_BUNDLE_BYTES:
                raise ValueError('个人知识库超过大小上限')
            # Never put these bytes in an upload, model task or JSON response.
            personal_snapshot.update(store=db.read_bytes(), rev=result['rev'], profile=result['profile'])
        return result


def _load_bundle_docs(bundle_zip: Path | io.BytesIO) -> dict[str, str]:
    docs: dict[str, str] = {}
    with zipfile.ZipFile(bundle_zip) as z:
        for name in z.namelist():
            norm = name.replace('\\', '/')
            for prefix in ('rendered/', ''):
                candidate = norm[len(prefix):] if prefix and norm.startswith(prefix) else norm
                if re.fullmatch(r'(common|streamer|style)/[^/]+\.md', candidate) and not candidate.endswith('/index.md'):
                    docs[candidate] = z.read(name).decode('utf-8-sig')
                    break
    return docs


def cmd_extract_source(source: Path, out_zip: Path, *, finesub_src: Path | None = None,
                       include_local: bool = False, diff_against: Path | None = None,
                       label: str = '', model_paths: set[str] | None = None,
                       personal_snapshot: dict | None = None) -> dict:
    """Safely extract read-only sanitized Markdown source bundle from a Nonoka/FineSub knowledge store."""
    ensure_regular(source)
    if personal_snapshot is not None and (not include_local or diff_against is not None):
        raise ValueError('仅本机完整合并可保留个人知识库快照')
    if source.is_file() and source.name == 'knowledge.sqlite':
        source_dir = source.parent
        sqlite_path = source
    elif source.is_dir():
        source_dir = source
        sqlite_path = source / 'knowledge.sqlite'
    else:
        raise ValueError('请提供 knowledge.sqlite 文件或知识库目录')

    docs: dict[str, str] = {}
    kinds: dict[str, str] = {}
    skipped_local_subjects = 0
    skipped_private_lines = 0
    schema_version = 0
    method = 'rendered-fallback'

    skipped_local_nodes = 0
    if ensure_regular(sqlite_path).exists():
        if not sqlite_path.is_file():
            raise ValueError('knowledge.sqlite 不是数据库文件')
        for suffix in ('-wal', '-shm', '-journal'):
            ensure_regular(Path(str(sqlite_path) + suffix))
        if finesub_src is None:
            configured = [os.environ[v] for v in ('REVIEW_FS09_SRC', 'REVIEW_FS10_SRC') if os.environ.get(v)]
            if len(configured) != 1:
                raise ValueError('请用 --finesub-src 指定已验证的原生引擎，不能用 Markdown 代替数据库的可见性检查')
            finesub_src = Path(configured[0])
        extracted = _extract_via_native(sqlite_path, finesub_src, include_local, model_paths is not None,
                                        personal_snapshot)
        schema_version = extracted['schema']
        skipped_local_subjects = extracted['skippedSubjects']
        skipped_local_nodes = extracted['skippedNodes']
        method = 'native-sqlite-backup'
        for doc in extracted['documents']:
            path = doc['path']
            if personal_snapshot is not None:
                # The rendered filename may be a node ID for long titles.
                heading = doc['body'].partition('\n')[0]
                if heading.startswith('# '):
                    path = path.partition('/')[0] + '/' + heading[2:].strip() + '.md'
            if path in docs or not re.fullmatch(r'(common|streamer|style)/[^/\\:\x00-\x1f]+\.md', path):
                raise ValueError('知识库包含重名或无效的条目文件名')
            docs[path] = doc['body']
            if path.startswith('common/') and doc['kind']:
                kinds[path] = doc['kind']
            if model_paths is not None and doc.get('shareable') and not _strip_private_lines(doc['body'], False)[1]:
                model_paths.add(path)
    else:
        # Only an explicitly selected Markdown source can take this branch.
        # An empty native extraction is a real result, never permission to
        # substitute an older full rendering.
        rendered = source_dir if source_dir.name == 'rendered' else source_dir / 'rendered'
        if not ensure_regular(rendered).is_dir():
            raise ValueError('找不到知识库数据库或 rendered/ 投影')
        for category in ('common', 'streamer', 'style'):
            cat_dir = ensure_regular(rendered / category)
            if not cat_dir.is_dir():
                continue
            for md in sorted(cat_dir.glob('*.md')):
                if md.name.casefold() == 'index.md' or md.name.startswith('.'):
                    continue
                docs[f'{category}/{md.name}'] = ensure_regular(md).read_text(encoding='utf-8-sig')

    sanitized: dict[str, str] = {}
    for path, text in sorted(docs.items()):
        cleaned, removed = _strip_private_lines(text, include_local)
        skipped_private_lines += removed
        sanitized[path] = cleaned
    if personal_snapshot:
        # Hidden entries remain in the database. They are not merge input.
        personal_snapshot['has_sources'] = any(not Path(p).name.startswith('.') for p in sanitized)

    skipped_unchanged = 0
    if diff_against is not None:
        base_docs = _load_bundle_docs(diff_against)
        filtered = {}
        for path, text in sanitized.items():
            if base_docs.get(path, '').strip() == text.strip():
                skipped_unchanged += 1
                continue
            filtered[path] = text
        sanitized = filtered

    out_files: dict[str, bytes] = {}
    for path, text in sanitized.items():
        out_files[f'rendered/{path}'] = text.encode('utf-8')
    if kinds:
        index_lines = [f'- {Path(p).stem} [{k}] | {Path(p).stem} |  | ' for p, k in sorted(kinds.items()) if p in sanitized]
        if index_lines:
            out_files['rendered/common/index.md'] = ('\n'.join(index_lines) + '\n').encode('utf-8')

    manifest = {
        'format': 'finesub-review-source-extract-1',
        'label': label or '本机提取',
        'method': method,
        'source_schema': schema_version,
        'include_local': include_local,
        'exported_count': len(sanitized),
        'skipped_local_subjects': skipped_local_subjects,
        'skipped_local_nodes': skipped_local_nodes,
        'skipped_private_lines': skipped_private_lines,
        'skipped_unchanged': skipped_unchanged,
        'extracted_at': time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime()),
    }
    if method == 'rendered-fallback':
        manifest['warning'] = '仅有 Markdown，无法验证节点可见性。请逐项检查后再分享。'
        manifest['entries'] = sorted(sanitized)
    out_files['source-manifest.json'] = json.dumps(manifest, ensure_ascii=False, indent=2).encode('utf-8')
    out_zip.parent.mkdir(parents=True, exist_ok=True)
    with zipfile.ZipFile(out_zip, 'w', compression=zipfile.ZIP_DEFLATED) as z:
        for rel in sorted(out_files):
            z.writestr(rel, out_files[rel])
    return {**manifest, 'output': str(out_zip), 'sha256': sha256_bytes(out_zip.read_bytes())}


def main(argv=None) -> int:
    parser = argparse.ArgumentParser(description='FineSub Knowledge Hub · Nonoka Sub X 知识库切换与提取工具')
    parser.add_argument('--nonoka-dir', type=Path, default=default_nonoka_knowledge_dir())
    parser.add_argument('--slots-dir', type=Path, default=default_slots_dir())
    sub = parser.add_subparsers(dest='command', required=True)

    sub.add_parser('status', help='查看 Nonoka 当前知识库槽位与未保存改动状态')

    ap = sub.add_parser('apply-bundle', help='验证并应用团队服务器导出的 Nonoka 预编译团队包')
    ap.add_argument('--bundle', type=Path, required=True)
    ap.add_argument('--sha256', default='')
    ap.add_argument('--slot', default='')
    ap.add_argument('--apply', action='store_true')

    sw = sub.add_parser('switch', help='在已纳管的槽位间安全切换（personal / team-* / merged-*）')
    sw.add_argument('--slot', required=True)
    sw.add_argument('--apply', action='store_true')

    rb = sub.add_parser('rollback', help='回退到上一个激活槽位')
    rb.add_argument('--apply', action='store_true')

    ex = sub.add_parser('extract-source', help='按节点可见性导出数据库，或从单独的 rendered 目录提取内容')
    ex.add_argument('--source', type=Path, required=True)
    ex.add_argument('--out', type=Path, required=True)
    ex.add_argument('--finesub-src', type=Path, default=None)
    ex.add_argument('--include-local', action='store_true', help='包含仅本地可见的内容，仅用于个人备份或融合')
    ex.add_argument('--diff-against', type=Path, default=None)
    ex.add_argument('--label', default='')

    args = parser.parse_args(argv)
    try:
        if args.command == 'status':
            result = cmd_status(args.nonoka_dir, args.slots_dir)
        elif args.command == 'apply-bundle':
            result = cmd_apply_bundle(args.nonoka_dir, args.slots_dir, args.bundle, args.sha256, args.slot, args.apply)
        elif args.command == 'switch':
            result = cmd_switch(args.nonoka_dir, args.slots_dir, args.slot, args.apply)
        elif args.command == 'rollback':
            result = cmd_rollback(args.nonoka_dir, args.slots_dir, args.apply)
        elif args.command == 'extract-source':
            result = cmd_extract_source(args.source, args.out, finesub_src=args.finesub_src,
                                        include_local=args.include_local, diff_against=args.diff_against,
                                        label=args.label)
        else:
            raise ValueError(f'未知命令：{args.command}')
        print(json.dumps(result, ensure_ascii=False, indent=2))
        return 0
    except Exception as exc:
        print(f'操作未执行：{exc}', file=sys.stderr)
        return 1


if __name__ == '__main__':
    raise SystemExit(main())
