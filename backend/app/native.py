"""Pinned FineSub validation. Only the operator can choose executable source."""
import hashlib
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import zipfile

from . import node_markdown as grammar

# LF-normalized on the three audited trees. This detects API/rule drift.
# The administrator must install a trusted source tree, never an upload.
NODE_DIGEST = '2166d92bd1557e73b9575307a30ea98900d4aedbf9bb59284dee4629624018a9'
SOURCES = {'finesub-0.9.0': 'REVIEW_FS09_SRC', 'finesub-0.10.0': 'REVIEW_FS10_SRC'}


def identify(src):
    bundle = src.parent / 'UPSTREAM.json'
    if bundle.is_file():
        data = json.loads(bundle.read_text(encoding='utf-8'))
        if data.get('commit') != grammar.MODERN['finesub-0.9.0'] or data.get('engine_version') != '0.9.0':
            raise ValueError('未知 Nonoka 引擎，未写入')
        version, host = '0.9.0', 'nonoka/finesub-knowledge'
    else:
        version, host = (src.parent / 'VERSION').read_text(encoding='utf-8').strip(), 'finesub'
    profile = grammar.profile_for_schema(6, version)
    if profile not in SOURCES:
        raise ValueError('不支持的原生版本')
    h = hashlib.sha256()
    for file in ('apply.py', 'edit.py', 'importer.py', 'proposals.py', 'presets.py', 'repo.py', 'schema.py',
                 'presets/common.toml', 'presets/streamer.toml', 'presets/style.toml'):
        h.update((src / 'finesub/llm/knowledge/node' / file).read_bytes().replace(b'\r\n', b'\n'))
    if h.hexdigest() != NODE_DIGEST:
        raise ValueError('原生模块与固定版本不符，未写入')
    return {'profile': profile, 'engine': host, 'commit': grammar.MODERN[profile], 'schema': 6}


def configured(profile):
    return bool(os.getenv(SOURCES.get(profile, 'REVIEW_UNSUPPORTED'))) and profile in SOURCES


def verify(profile, documents, *, src=None, target=None, proposals=None, compact_store=False):
    """Stage into a brand new store. Never open a user's existing database."""
    if profile not in SOURCES or src is None and not configured(profile):
        raise ValueError(f'需要管理员配置 {SOURCES.get(profile, "已验证的原生引擎")} 才能原生校验')
    src = Path(src or os.environ[SOURCES[profile]]).resolve()
    try:
        engine = identify(src)
    except (OSError, AttributeError, json.JSONDecodeError) as exc:
        raise ValueError('原生引擎目录缺失或版本信息不可读') from exc
    if engine['profile'] != profile:
        raise ValueError('引擎与当前知识库版本不同，未写入')
    with tempfile.TemporaryDirectory(prefix='finesub-stage-') as directory:
        root = Path(target).absolute() if target else Path(directory) / 'isolated'
        if root.exists() or root.is_symlink():
            raise ValueError('仅允许创建新的隔离团队库')
        env = {k: v for k, v in os.environ.items()
               if k.upper() in ('PATH', 'SYSTEMROOT', 'WINDIR', 'TEMP', 'TMP', 'LANG')}
        env.update(HOME=directory, USERPROFILE=directory, FINESUB_KNOWLEDGE_ROOT=str(root))
        try:
            result = subprocess.run(
                [sys.executable, '-B', '-I', '-X', 'utf8', str(Path(__file__).with_name('native_probe.py')),
                 str(src), str(root)], cwd=directory, env=env, capture_output=True, timeout=90,
                input=json.dumps({'documents': documents, 'proposals': proposals,
                                  'compact_store': bool(compact_store)}, ensure_ascii=False).encode(),
                creationflags=getattr(subprocess, 'CREATE_NO_WINDOW', 0))
        except subprocess.TimeoutExpired as exc:
            raise ValueError('原生校验超时，未发布') from exc
        if result.returncode:
            raise ValueError('原生校验进程失败，请检查指定引擎及依赖')
        report = json.loads(result.stdout)
        if 'error' in report:
            raise ValueError('原生校验失败：' + report['error'][:500])
        return {**engine, **report, 'verification': 'native-roundtrip', 'shared_snapshot': False}


def build_nonoka_bundle(profile, documents, *, team_meta=None, release_meta=None, src=None):
    """Validate in an isolated native store and package knowledge.sqlite + rendered/ for Nonoka Sub X."""
    with tempfile.TemporaryDirectory(prefix='finesub-nonoka-bundle-') as directory:
        stage = Path(directory) / 'knowledge'
        report = verify(profile, documents, src=src, target=stage, compact_store=True)
        files = {}
        digests = {}
        for current, _, names in os.walk(stage):
            for name in sorted(names):
                path = Path(current) / name
                rel = path.relative_to(stage).as_posix()
                if rel != 'knowledge.sqlite' and not rel.startswith('rendered/'):
                    continue
                raw = path.read_bytes()
                files[rel] = raw
                digests[rel] = hashlib.sha256(raw).hexdigest()
        if 'knowledge.sqlite' not in files:
            raise ValueError('隔离原生构建未产出 knowledge.sqlite')
        manifest = {
            'format': 'finesub-review-nonoka-bundle-1',
            'profile': profile,
            'engine': report['engine'],
            'commit': report['commit'],
            'schema': report['schema'],
            'subjects': report['subjects'],
            'native_rev': report['native_rev'],
            'team': team_meta or {},
            'release': release_meta or {},
            'files': digests,
        }
        files['finesub-review-team-manifest.json'] = json.dumps(manifest, ensure_ascii=False, indent=2).encode('utf-8')
        buf = io.BytesIO()
        with zipfile.ZipFile(buf, 'w', compression=zipfile.ZIP_DEFLATED) as archive:
            for rel in sorted(files):
                archive.writestr(rel, files[rel])
        return buf.getvalue(), report
