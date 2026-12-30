"""Opt-in package and signed-snapshot staging for standalone FineSub 0.10 only.

A directory owned by this helper contains immutable native stores and a small
atomic selection file. It never rewrites a live or personal knowledge root.
--remote is an explicit, read-only pull of a PUBLIC snapshot. A signature
authenticates data, it does not give the endpoint access control. This tool
never uses a default remote, registers, pushes, publishes or loads private keys.
"""
import argparse
from contextlib import ExitStack
import json
import os
from pathlib import Path
import re
import shutil
import sys
import tempfile
import uuid
from urllib.parse import urlsplit

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / 'backend'))
from app import compat, native, node_markdown

PROFILE = 'finesub-0.10.0'
POINTER = 'team-current.json'
PINNED = {
    'finesub/llm/knowledge/share/client.py': 'e87e9a11559d98187ce47c06fadeba43505e347d674215b5c889108f4b3557b6',
    'finesub_bootstrap/locks.py': '1c05788e2735e8e05534fe36c2d836dc764ecbd16e46d8ce5b809823f0e535bc',
    'finesub/llm/knowledge/share/signing.py': '14a80fea99f37bae77a22f0c30031f5bc0271d3f9246db74162b0e63672acfbb',
    'finesub/llm/knowledge/share/sync.py': 'e988dea08e13cecacaeeb34ea19333a04669418f6ffd40e85fae8618bc1f15ab',
    'finesub/llm/knowledge/share/exchange.py': '95b10faf5bc7fad796a77a3f0a3065a9dab437708cfe172e3ae03ead1989aa24',
}


def regular(path):
    if path.is_symlink() or getattr(path, 'is_junction', lambda: False)():
        raise ValueError('不接受链接或联接点')
    return path


def inventory(folder):
    regular(folder)
    if not (folder / 'knowledge.sqlite').is_file():
        raise ValueError('缺少原生知识库')
    files = {}
    for parent, dirs, filenames in os.walk(folder):
        for name in dirs + filenames:
            path = regular(Path(parent) / name)
            if path.is_file():
                files[path.relative_to(folder).as_posix()] = compat.digest(path.read_bytes())
    return compat.digest(json.dumps(files, sort_keys=True))


def read_state(root):
    if not regular(root).exists():
        return {}
    if (root / 'knowledge.sqlite').exists():
        raise ValueError('请使用新的团队目录，禁止选择个人知识库')
    pointer = regular(root / POINTER)
    if not pointer.is_file():
        if any(root.iterdir()):
            raise ValueError('首次使用必须选择空目录')
        return {}
    state = json.loads(pointer.read_text(encoding='utf-8'))
    if state.get('format') != 'finesub-review-team-1':
        raise ValueError('未知的团队目录格式')
    return state


def locate(root, record):
    name = record['folder']
    if not re.fullmatch('version-[0-9a-f]{32}', name):
        raise ValueError('团队版本路径不合法')
    folder = regular(root / name)
    if inventory(folder) != record['inventory']:
        raise ValueError('团队库存在本地更改或任务占用，请先保留并人工合并')
    return folder


def package(raw, expected, src, stage):
    if not expected or compat.digest(raw) != expected.lower():
        raise ValueError('请核对发布页 SHA-256，文件不匹配')
    records = compat.package_records(raw, PROFILE)
    return native.verify(PROFILE, records, src=src, target=stage)


def fetch_signed(url, key, previous):
    # This URL is chosen on the local CLI, never by a web request or an upload.
    from finesub.llm.knowledge.share import client
    from finesub.llm.knowledge.share.exchange import CORPUS_ID_RE

    parts = urlsplit(url)
    if (not key or not parts.hostname or parts.username is not None or parts.password is not None or
            parts.query or parts.fragment or '\\' in url or any(c.isspace() for c in url) or
            not (parts.scheme == 'https' or (parts.scheme == 'http' and parts.hostname == '127.0.0.1'))):
        raise ValueError('请提供可信公钥和无凭据的 HTTPS 共享库地址，本机仅允许 127.0.0.1')
    if previous and (previous['mode'] != 'snapshot' or previous['key'] != key or
                     previous.get('remote') not in (None, '', url)):
        raise ValueError('共享库模式、地址或公钥发生变化，请独立核实后另选目录')
    identity = client.fetch_identity(url).get('corpus_id', '')
    if not CORPUS_ID_RE.fullmatch(identity) or previous and previous['corpus'] != identity:
        raise ValueError('共享库身份不一致')
    chain = previous.get('chain_hash', '') if previous else ''
    data = client.fetch_snapshot(url, known_chain_hash=chain)
    if data is client.UNCHANGED:
        if not chain:
            raise ValueError('缺少本地锚点，无法核对版本')
        return None
    if data.get('corpus_id') != identity:
        raise ValueError('快照与服务声明的共享库身份不一致')
    return json.dumps(data, ensure_ascii=False, sort_keys=True, separators=(',', ':')).encode()


def signed(raw, key, previous, active, stage, remote=''):
    from finesub.llm.knowledge.node.repo import KnowledgeRepo
    from finesub.llm.knowledge.share.sync import apply_snapshot
    from finesub.llm.knowledge.share.signing import verify_signature

    if not key:
        raise ValueError('需要维护者通过可信渠道提供的公钥')
    data = json.loads(raw)
    verify_signature(data, key)
    corpus = data.get('corpus_id')
    if not corpus or previous and (previous['corpus'] != corpus or previous['key'] != key):
        raise ValueError('共享库身份或公钥不一致，拒绝切换')
    if active:
        shutil.copytree(active, stage)
    repo = KnowledgeRepo.open(stage, auto_import=False)
    try:
        report = apply_snapshot(repo.store, data, remote=corpus, trusted_key=key, label=remote)
        if report.unsettled() or report.diverged_moves:
            raise ValueError('有未合并字段或移动冲突，请使用原生 conflicts 人工处理')
        repo.refresh_rendered()
        return {'corpus': corpus, 'key': key, 'server_rev': report.server_rev,
                'chain_hash': data['chain_hash'], 'remote': remote or (previous or {}).get('remote', ''),
                'verification': 'native-signed-snapshot', 'subjects': len(repo.subjects())}
    finally:
        KnowledgeRepo.forget(stage)


def activate(root, current, previous):
    record = {'format': 'finesub-review-team-1', 'current': current, 'previous': previous}
    tmp = tempfile.NamedTemporaryFile(mode='w', encoding='utf-8', dir=root, delete=False)
    try:
        with tmp:
            json.dump(record, tmp, ensure_ascii=False, indent=2)
            tmp.flush()
            os.fsync(tmp.fileno())
        os.replace(tmp.name, root / POINTER)
    finally:
        Path(tmp.name).unlink(missing_ok=True)


def run(args):
    root = args.team_dir.absolute()
    if args.status:
        state = read_state(root)
        return {'current': str(locate(root, state['current'])), **state['current']} if state else {'current': None}
    src = args.finesub_src.resolve() if args.finesub_src else None
    if not src or native.identify(src)['profile'] != PROFILE:
        raise ValueError('只支持固定版本 FineSub 0.10.0 源码 src')
    for name, digest in PINNED.items():
        if compat.digest((src / name).read_bytes().replace(b'\r\n', b'\n')) != digest:
            raise ValueError('任务锁或原生共享模块不匹配')
    sys.path.insert(0, str(src))
    from finesub_bootstrap.locks import active_lock_path, holding_activity_barrier, holding_lock
    from finesub.llm.knowledge.base import knowledge_lock_path

    remote = args.remote.rstrip('/') if args.remote else ''
    if args.remote is not None:
        observed = read_state(root).get('current')
        # Network waits do not hold the launcher task barrier.
        raw = fetch_signed(remote, args.trusted_key, observed)
    with ExitStack() as stack:
        if args.apply:
            if not all(p and p.is_dir() for p in (args.user_data, args.tasks)):
                raise ValueError('应用须指定 FineSub 启动器实际使用的 --user-data 与 --tasks 目录')
            stack.enter_context(holding_activity_barrier(
                args.user_data.resolve(), legacy_active_lock=active_lock_path(args.tasks.resolve()), timeout=0))
            stack.enter_context(holding_lock(root.with_name(root.name + '.team.lock'), timeout=0))
        state = read_state(root)
        previous = state.get('current')
        active = locate(root, previous) if previous else None
        if args.apply and active:
            stack.enter_context(holding_lock(knowledge_lock_path(active), timeout=0))
            locate(root, previous)
        if remote:
            if observed != previous:
                raise ValueError('拉取期间本地版本已改变，请重试')
            if raw is None:
                return {'unchanged': True, 'current': str(active), 'server_rev': previous['server_rev'],
                        'dry_run': not args.apply}
        if args.rollback:
            if not state.get('previous') or previous['mode'] != 'package':
                raise ValueError('没有可回退的独立包。签名库须由上游发布新的修正版本')
            backup = locate(root, state['previous'])
            if args.apply:
                stack.enter_context(holding_lock(knowledge_lock_path(backup), timeout=0))
                activate(root, state['previous'], previous)
            return {'dry_run': not args.apply, 'rollback': str(backup)}
        mode = 'snapshot' if args.snapshot or remote else 'package'
        if previous and previous['mode'] != mode:
            raise ValueError('独立包和签名共享库需分别存放')
        if not remote:
            path = args.snapshot or args.package
            with path.open('rb') as handle:
                raw = handle.read(compat.MAX_TOTAL + 1)
        if len(raw) > compat.MAX_TOTAL:
            raise ValueError('输入超过 30 MB')
        # First use must leave even the target directory uncreated on failed verification.
        new_root = args.apply and not root.exists()
        stage_parent = (root.parent if new_root else root) if args.apply else None
        tmp = stack.enter_context(tempfile.TemporaryDirectory(prefix='team-stage-', dir=stage_parent))
        stage = Path(tmp) / 'library'
        report = (signed(raw, args.trusted_key, previous, active, stage, remote) if mode == 'snapshot'
                  else package(raw, args.sha256, src, stage))
        if active:
            locate(root, previous)  # old version must still be pristine
        stamp = compat.digest(raw)
        if previous and (previous['sha256'] == stamp or
                         mode == 'snapshot' and previous.get('chain_hash') == report['chain_hash']):
            return {'unchanged': True, 'current': str(active), 'dry_run': not args.apply}
        if args.apply:
            name = 'version-' + uuid.uuid4().hex
            item = {'mode': mode, 'folder': name, 'inventory': inventory(stage), 'sha256': stamp, **report}
            if new_root:
                root.mkdir()
            stage.rename(root / name)
            try:
                activate(root, item, previous)
            except OSError:
                # Restore the unpublished directory to the private staging area.
                # On a first import a stray version would make the root unusable.
                (root / name).rename(stage)
                raise
            return {'current': str(root / name), 'backup': str(active) if active else None, **report}
        return {'dry_run': True, **report}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--team-dir', type=Path, required=True)
    parser.add_argument('--finesub-src', type=Path)
    parser.add_argument('--user-data', type=Path)
    parser.add_argument('--tasks', type=Path)
    parser.add_argument('--trusted-key', default='')
    parser.add_argument('--sha256')
    parser.add_argument('--apply', action='store_true', help='Activate only after dry-run and with the standalone task barrier')
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument('--package', type=Path)
    mode.add_argument('--snapshot', type=Path)
    mode.add_argument('--remote', help='Explicit public FineSub share URL. No built-in default or membership auth.')
    mode.add_argument('--rollback', action='store_true')
    mode.add_argument('--status', action='store_true')
    try:
        print(json.dumps(run(parser.parse_args()), ensure_ascii=False))
    except Exception as exc:
        raise SystemExit(f'未切换：{exc}') from exc


if __name__ == '__main__':
    main()
