"""Admission boundary for FineSub 0.10 push graphs, independent of team storage."""
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile

from . import compat, native


PROFILE = 'finesub-0.10.0'
# caca2331/finesub d76cf0f2. Includes the share protocol, graph writer,
# renderer and presets, not just the node files checked by native.identify.
KNOWLEDGE_DIGEST = '7c28a54b7e8c862042f2d493e6b79a3637f6c97ee2922290ec9436160eca2ed0'


def _knowledge_digest(src):
    files = {src / f for f in ('finesub/__init__.py', 'finesub/text.py', 'finesub/llm/__init__.py')}
    files.update(p for p in (src / 'finesub/llm/knowledge').rglob('*') if p.suffix in ('.py', '.toml'))
    digest = hashlib.sha256()
    for file in sorted(files, key=lambda p: p.relative_to(src).as_posix()):
        digest.update(file.relative_to(src).as_posix().encode() + b'\0')
        digest.update(file.read_bytes().replace(b'\r\n', b'\n') + b'\0')
    return digest.hexdigest()


def engine_source() -> Path:
    """Only the server operator can configure a source, never a contributor."""
    if not native.configured(PROFILE):
        raise ValueError('结构化投稿需要管理员配置 REVIEW_FS10_SRC')
    try:
        src = Path(os.environ[native.SOURCES[PROFILE]]).resolve(strict=True)
        if native.identify(src)['profile'] != PROFILE or _knowledge_digest(src) != KNOWLEDGE_DIGEST:
            raise ValueError('FineSub 官方共享模块与固定的 0.10.0 版本不符')
    except (OSError, AttributeError, json.JSONDecodeError) as exc:
        raise ValueError('无法读取服务端的 FineSub 0.10.0 共享模块') from exc
    return src


def project_bundles(bundles: list[dict]) -> dict[str, dict]:
    """Return the native projection and its complete, sanitized graph per path."""
    if not isinstance(bundles, list) or not 1 <= len(bundles) <= compat.MAX_FILES:
        raise ValueError('一次可提交 1–2000 个结构化词条')
    try:
        raw = json.dumps(bundles, ensure_ascii=False, allow_nan=False, separators=(',', ':')).encode()
    except (ValueError, TypeError, RecursionError) as exc:
        raise ValueError('结构化投稿必须是有效的 JSON 数据') from exc
    if len(raw) > compat.MAX_TOTAL:
        raise ValueError('结构化投稿合计不能超过 30 MB')
    src = engine_source()
    with tempfile.TemporaryDirectory(prefix='finesub-push-') as directory:
        root = Path(directory)
        env = {k: v for k, v in os.environ.items() if k.upper() in ('PATH', 'SYSTEMROOT', 'WINDIR', 'LANG')}
        env.update({k: directory for k in ('HOME', 'USERPROFILE', 'APPDATA', 'LOCALAPPDATA', 'TMP', 'TEMP')})
        env['FINESUB_KNOWLEDGE_ROOT'] = str(root / 'isolated')
        try:
            result = subprocess.run(
                [sys.executable, '-I', '-B', '-X', 'utf8', '-X', f'pycache_prefix={root / "cache"}',
                 str(Path(__file__).with_name('push_probe.py')), str(src)],
                input=raw, capture_output=True, cwd=directory, env=env, timeout=120,
                creationflags=getattr(subprocess, 'CREATE_NO_WINDOW', 0))
        except (OSError, subprocess.TimeoutExpired) as exc:
            raise ValueError('无法完成 FineSub 结构化投稿预演，请稍后重试') from exc
    if result.returncode:
        raise ValueError('FineSub 结构化投稿预演失败，请检查服务端原生环境')
    report = json.loads(result.stdout)
    if 'error' in report:
        raise ValueError(report['error'])
    documents = report['documents']
    if len(documents) != len(bundles):
        raise ValueError('结构化投稿的词条数量不一致')
    for path, item in documents.items():
        if compat.safe_path(path) != path:
            raise ValueError('结构化投稿的词条名称无效')
        _, errors = compat.validate(path, item['content'], PROFILE)
        if errors:
            raise ValueError(f'结构化投稿未通过正文校验：{errors[0]}')
    return documents
