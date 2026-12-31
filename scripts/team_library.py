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
    'finesub/llm/knowledge/share/conflicts.py': 'b6913fd451e3d01f0cc31eb0b062b0d478af9c8aa69baf8b24a37acd0cfdcec0',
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
    def fail(exc):
        raise exc

    for parent, dirs, filenames in os.walk(folder, onerror=fail):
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


def locate(root, record, *, pending=False):
    name = record['folder']
    if not re.fullmatch(('pending-' if pending else 'version-') + '[0-9a-f]{32}', name):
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


def decide(repo, rows, choices):
    """Apply only the selected values from a freshly verified native pull."""
    from finesub.llm.knowledge.share import conflicts

    decisions = {}
    for choice in choices:
        identity, _, side = choice.partition('=')
        if side not in ('local', 'incoming') or identity in decisions:
            raise ValueError('每个冲突仅能指定一次 ID=local 或 ID=incoming')
        decisions[identity] = side
    if set(decisions) != set(rows):
        raise ValueError('请逐项选择所有待处理字段，核对冲突 ID')
    payloads = {}
    for identity, row in rows.items():
        if decisions[identity] == 'local':
            continue
        node = repo.store.node(row['local_id'])
        if not node or node.payload.get(row['field']) != row['local']:
            raise ValueError('待处理字段已变化')
        payload = payloads.setdefault(node.local_id, dict(node.payload))
        if row['incoming'] is None:
            payload.pop(row['field'], None)
        else:
            payload[row['field']] = row['incoming']
    applied = None
    if payloads:
        with repo.store.begin('user', note='FineSub Knowledge Hub: resolve pull conflicts') as txn:
            for local_id, payload in payloads.items():
                txn.update_node(local_id, payload=payload)
            applied = txn.rev
    for identity, side in decisions.items():
        keep = side == 'local'
        conflicts.record_verdict(repo.root, identity,
            status=conflicts.DISMISSED if keep else conflicts.RESOLVED,
            reason=f'Explicit selection: {side}', applied_rev=None if keep else applied)


def signed(raw, key, previous, active, stage, remote='', *, resume=None, choices=()):
    from finesub.llm.knowledge.node.repo import KnowledgeRepo
    from finesub.llm.knowledge.share import conflicts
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
        details = {}
        # Native dismissals stay dismissed across pulls. Only open rows need a
        # decision. A move disagreement cannot be settled by a field choice.
        conflicts.record_conflicts(repo.root, report.unsettled())
        rows = {row['conflict_id']: row for row in conflicts.open_conflicts(repo.root, remote=corpus)}
        if resume:
            if report.diverged_moves or resume['diverged_moves']:
                raise ValueError('移动分歧须由上游修正，不能直接切换')
            if not rows or list(rows.values()) != resume['conflicts']:
                raise ValueError('待处理字段与预览不一致，请重新核对')
            decide(repo, rows, choices)
            if conflicts.open_conflicts(repo.root, remote=corpus):
                raise ValueError('存在未解决的冲突')
            details['resolved_fields'] = len(rows)
        elif rows or report.diverged_moves:
            details = {'blocked': True, 'conflicts': list(rows.values()), 'diverged_moves': report.diverged_moves}
        repo.refresh_rendered()
        return {**details, 'corpus': corpus, 'key': key, 'server_rev': report.server_rev,
                'chain_hash': data['chain_hash'], 'remote': remote or (previous or {}).get('remote', ''),
                'verification': 'native-signed-snapshot', 'subjects': len(repo.subjects())}
    finally:
        KnowledgeRepo.forget(stage)


def activate(root, current, previous, pending=None):
    record = {'format': 'finesub-review-team-1', 'current': current, 'previous': previous}
    if pending:
        record['pending'] = pending
    tmp = tempfile.NamedTemporaryFile(mode='w', encoding='utf-8', dir=root, delete=False)
    try:
        with tmp:
            json.dump(record, tmp, ensure_ascii=False, indent=2)
            tmp.flush()
            os.fsync(tmp.fileno())
        os.replace(tmp.name, root / POINTER)
    finally:
        Path(tmp.name).unlink(missing_ok=True)


def cleanup_pending(root, pending):
    # The pointer has already been committed. A cleanup error must never
    # report that the switch failed, nor remove a user's modified folder.
    try:
        saved = locate(root, pending, pending=True)
        shutil.rmtree(saved)
    except (ValueError, OSError) as exc:
        return {'cleanup_warning': f'未完成待处理副本清理，请单独核对 {pending["folder"]}：{exc}'}
    return {}


def run(args):
    root = args.team_dir.absolute()
    if (args.resume and not (args.snapshot or args.remote)) or (args.choose and not args.resume):
        raise ValueError('--resume 和 --choose 必须配合原快照或原共享库使用')
    if args.status:
        state = read_state(root)
        if not state:
            return {'current': None}
        status = {'current': str(locate(root, state['current'])), **state['current']}
        if state.get('pending'):
            status['pending'] = state['pending']
            try:
                locate(root, state['pending'], pending=True)
            except (OSError, ValueError) as exc:
                status['pending_warning'] = f'待处理副本不可用，请取消后重新拉取：{exc}'
        return status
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
        pending = state.get('pending')
        pending_id = args.discard_pending or args.resume
        if pending_id is not None:
            if (not pending or not re.fullmatch('pending-[0-9a-f]{32}', pending_id)
                    or pending_id != pending['folder'] or pending['base'] != previous['folder']):
                raise ValueError('待处理副本或基准版本不匹配')
            if args.apply:
                # Lock the known sibling path, even if the copy itself has
                # disappeared or been replaced by a link since the pull.
                stack.enter_context(holding_lock(root / (pending_id + '.lock'), timeout=0))
            if args.discard_pending:
                result = {'current': str(active), 'discard_pending': pending_id, 'dry_run': not args.apply}
                if args.apply:
                    activate(root, previous, state.get('previous'))
                    result.update(cleanup_pending(root, pending))
                return result
            locate(root, pending, pending=True)
        if remote:
            if observed != previous:
                raise ValueError('拉取期间本地版本已改变，请重试')
            if raw is None:
                if pending_id:
                    raise ValueError('远端未提供待处理的原快照')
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
        stamp = compat.digest(raw)
        if pending:
            if (pending['sha256'] != stamp or pending['key'] != args.trusted_key or
                    pending['source'] != remote):
                raise ValueError('已有待处理副本，请核对原快照、地址和公钥，或先取消')
            if not args.resume:
                locate(root, pending, pending=True)
                return {'current': str(active), 'dry_run': not args.apply, **pending}
        # First use must leave even the target directory uncreated on failed verification.
        new_root = args.apply and not root.exists()
        stage_parent = (root.parent if new_root else root) if args.apply else None
        tmp = stack.enter_context(tempfile.TemporaryDirectory(prefix='team-stage-', dir=stage_parent))
        stage = Path(tmp) / 'library'
        report = (signed(raw, args.trusted_key, previous, active, stage, remote,
                         resume=pending, choices=args.choose) if mode == 'snapshot'
                  else package(raw, args.sha256, src, stage))
        if active:
            locate(root, previous)  # old version must still be pristine
        if report.get('blocked'):
            if not args.apply or not active:
                return {'current': str(active) if active else None, 'dry_run': not args.apply, **report}
            name = 'pending-' + uuid.uuid4().hex
            item = {'folder': name, 'inventory': inventory(stage), 'sha256': stamp, 'base': previous['folder'],
                    'source': remote, **report}
            stage.rename(root / name)
            try:
                activate(root, previous, state.get('previous'), item)
            except OSError:
                (root / name).rename(stage)
                raise
            return {'current': str(active), 'dry_run': False, **item}
        if previous and (previous['sha256'] == stamp or
                         mode == 'snapshot' and previous.get('chain_hash') == report['chain_hash']):
            return {'unchanged': True, 'current': str(active), 'dry_run': not args.apply}
        if args.apply:
            name = 'version-' + uuid.uuid4().hex
            item = {'mode': mode, 'folder': name, 'inventory': inventory(stage), 'sha256': stamp, **report}
            if pending:
                locate(root, pending, pending=True)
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
            if pending:
                report.update(cleanup_pending(root, pending))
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
    parser.add_argument('--resume', help='Re-verify this pending folder against the same snapshot and current library')
    parser.add_argument('--choose', action='append', default=[], metavar='ID=local|incoming')
    parser.add_argument('--apply', action='store_true', help='Activate only after dry-run and with the standalone task barrier')
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument('--package', type=Path)
    mode.add_argument('--snapshot', type=Path)
    mode.add_argument('--remote', help='Explicit public FineSub share URL. No built-in default or membership auth.')
    mode.add_argument('--rollback', action='store_true')
    mode.add_argument('--discard-pending', metavar='FOLDER', help='Cancel the named pending pull without switching')
    mode.add_argument('--status', action='store_true')
    try:
        # An unpadded base64url public key may begin with "-" or "--".
        argv = sys.argv[1:]
        for i in reversed(range(len(argv) - 1)):
            if argv[i] == '--trusted-key' and re.fullmatch(r'[A-Za-z0-9_-]{43}', argv[i + 1]):
                argv[i:i + 2] = ['--trusted-key=' + argv[i + 1]]
        result = run(parser.parse_args(argv))
        print(json.dumps(result, ensure_ascii=False))
        # Preserve the failure signal for scripts expecting --apply to switch
        # or confirm the current version. The JSON explains how to proceed.
        if result.get('blocked') and not result['dry_run']:
            raise SystemExit(2)
    except Exception as exc:
        raise SystemExit(f'未切换：{exc}') from exc


if __name__ == '__main__':
    main()
