"""Pinned FineSub validation. Only the operator can choose executable source."""
from collections import OrderedDict
import copy
import hashlib
import io
import json
import os
from pathlib import Path
import stat
import subprocess
import sys
import tempfile
import threading
import zipfile

from . import compat, node_markdown as grammar

# LF-normalized on the three audited trees. This detects API/rule drift.
# The administrator must install a trusted source tree, never an upload.
NODE_DIGEST = '2166d92bd1557e73b9575307a30ea98900d4aedbf9bb59284dee4629624018a9'
SOURCES = {'finesub-0.9.0': 'REVIEW_FS09_SRC', 'finesub-0.10.0': 'REVIEW_FS10_SRC'}
BUNDLE_MANIFEST = 'finesub-review-team-manifest.json'
BUNDLE_FORMAT = 'finesub-review-nonoka-bundle-1'
MAX_BUNDLE_BYTES = 128 * 1024 * 1024  # Same limit as scripts/nonoka_slots.py.
MAX_MANIFEST_BYTES = 4 * 1024 * 1024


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
    if node_digest(src) != NODE_DIGEST:
        raise ValueError('原生模块与固定版本不符，未写入')
    return {'profile': profile, 'engine': host, 'commit': grammar.MODERN[profile], 'schema': 6}


def node_digest(src):
    h = hashlib.sha256()
    for file in ('apply.py', 'edit.py', 'importer.py', 'proposals.py', 'presets.py', 'repo.py', 'schema.py',
                 'presets/common.toml', 'presets/streamer.toml', 'presets/style.toml'):
        h.update((src / 'finesub/llm/knowledge/node' / file).read_bytes().replace(b'\r\n', b'\n'))
    return h.hexdigest()


def configured(profile):
    return bool(os.getenv(SOURCES.get(profile, 'REVIEW_UNSUPPORTED'))) and profile in SOURCES


def _checked_source(profile, src):
    if profile not in SOURCES or src is None and not configured(profile):
        raise ValueError(f'需要管理员配置 {SOURCES.get(profile, "已验证的原生引擎")} 才能原生校验')
    try:
        src = Path(src or os.environ[SOURCES[profile]]).resolve()
        engine = identify(src)
    except (OSError, AttributeError, json.JSONDecodeError) as exc:
        raise ValueError('原生引擎目录缺失或版本信息不可读') from exc
    if engine['profile'] != profile:
        raise ValueError('引擎与当前知识库版本不同，未写入')
    return src, engine


def projection_scope(profile, src=None):
    """Validate the pinned files even when reusing a projection or a whole queue."""
    src, engine = _checked_source(profile, src)
    # The parser also imports these two modules outside the pinned node tree.
    try:
        helpers = tuple(compat.digest((src / file).read_bytes())
                        for file in ('finesub/text.py', 'finesub/llm/knowledge/base.py'))
    except OSError as exc:
        raise ValueError('原生引擎目录缺失或解析模块不可读') from exc
    return str(src), engine['engine'], engine['commit'], helpers


def _invoke(profile, payload, *, src=None, target=None, parent_store=None):
    """Keep the selected FineSub version, imports and any knowledge IO isolated."""
    src, engine = _checked_source(profile, src)
    with tempfile.TemporaryDirectory(prefix='finesub-stage-') as directory:
        root = Path(target).absolute() if target else Path(directory) / 'isolated'
        if root.exists() or root.is_symlink():
            raise ValueError('仅允许创建新的隔离团队库')
        if parent_store is not None:
            root.mkdir()
            (root / 'knowledge.sqlite').write_bytes(parent_store)
        env = {k: v for k, v in os.environ.items()
               if k.upper() in ('PATH', 'SYSTEMROOT', 'WINDIR', 'TEMP', 'TMP', 'LANG')}
        env.update(HOME=directory, USERPROFILE=directory, FINESUB_KNOWLEDGE_ROOT=str(root))
        try:
            result = subprocess.run(
                [sys.executable, '-B', '-I', '-X', 'utf8', str(Path(__file__).with_name('native_probe.py')),
                 str(src), str(root)], cwd=directory, env=env, capture_output=True, timeout=90,
                input=json.dumps(payload, ensure_ascii=False).encode(),
                creationflags=getattr(subprocess, 'CREATE_NO_WINDOW', 0))
        except subprocess.TimeoutExpired as exc:
            raise ValueError('原生校验超时，未发布') from exc
        if result.returncode:
            raise ValueError('原生校验进程失败，请检查指定引擎及依赖')
        report = json.loads(result.stdout)
        if 'error' in report:
            raise ValueError('原生校验失败：' + report['error'][:500])
        return {**engine, **report}


_PROJECT_CACHE_LOCK = threading.Lock()
_PROJECT_CACHE: OrderedDict[tuple, dict] = OrderedDict()
_PROJECT_CACHE_MAX = 4096
_REAL_INVOKE = _invoke


def project(profile, entries, *, src=None, use_cache=True):
    """Parse a batch without creating a database, never executing an uploaded engine.

    Keys are (category, original text). Only pure parser output is cached.
    Every request receives its own mutable copy.
    """
    if profile not in SOURCES or (src is None and not configured(profile)):
        return {}
    unique = dict.fromkeys((cat, content) for cat, content in entries
                           if cat in grammar.CATEGORIES and content)
    if not unique:
        return {}
    result = {}
    missing = []
    cache_keys = {}
    if use_cache and _invoke is _REAL_INVOKE:
        scope = projection_scope(profile, src)
        src = scope[0]
        cache_keys = {key: (profile, scope, key[0], compat.digest(key[1])) for key in unique}
        with _PROJECT_CACHE_LOCK:
            for key, cache_key in cache_keys.items():
                cached = _PROJECT_CACHE.get(cache_key)
                if cached is not None:
                    _PROJECT_CACHE.move_to_end(cache_key)
                    result[key] = cached
                else:
                    missing.append(key)
        # Entries are never modified in place. Avoid serializing all teams
        # behind one request's deep copy of a large batch.
        result = {key: copy.deepcopy(value) for key, value in result.items()}
    else:
        missing = list(unique)
    if missing:
        report = _invoke(profile, {'entries': missing}, src=src)
        fresh = dict(zip(missing, report['projections'], strict=True))
        for (cat, content), view in fresh.items():
            # FineSub removes guidance before numbering lines. Evidence cites
            # positions in the source, not the shorter parsed projection.
            if 'error' not in view:
                lines = grammar.clean_lines(content)
                if view['intro']:
                    view['intro_line'] = next((number for number, line in lines[1:] if line.strip()), 2)
                for row in view['rows']:
                    if not 1 <= row['line'] <= len(lines):
                        raise ValueError('原生解析行号与来源不一致，请核对文件换行和注释')
                    row['line'] = lines[row['line'] - 1][0]
            result[(cat, content)] = view
        if cache_keys:
            copies = {cache_keys[key]: copy.deepcopy(view) for key, view in fresh.items()}
            with _PROJECT_CACHE_LOCK:
                for cache_key, view in copies.items():
                    _PROJECT_CACHE[cache_key] = view
                    _PROJECT_CACHE.move_to_end(cache_key)
                    while len(_PROJECT_CACHE) > _PROJECT_CACHE_MAX:
                        _PROJECT_CACHE.popitem(last=False)
    return result


def verify(profile, documents, *, src=None, target=None, proposals=None, compact_store=False,
           package_indexes=None):
    """Stage into a brand new store. Never open a user's existing database."""
    result = _invoke(profile, {'documents': documents, 'proposals': proposals,
                               'compact_store': bool(compact_store), 'package_indexes': package_indexes},
                     src=src, target=target)
    return {**result, 'verification': 'native-roundtrip', 'shared_snapshot': False}


def _published_store(parent, profile, team_id, release_id):
    """Trust only the server's own release record. Never extract ZIP paths to disk."""
    if (parent.status != 'ready' or parent.team_id != team_id or parent.id != release_id
            or parent.profile != profile or profile not in SOURCES):
        raise ValueError('上一版团队、发布状态或原生版本不匹配，无法继承历史')
    report = parent.report
    raw = parent.nonoka_bundle
    if (not report.get('nonoka_ready') or not raw or len(raw) > MAX_BUNDLE_BYTES
            or len(raw) != report.get('nonoka_bundle_size')
            or compat.digest(raw) != report.get('nonoka_bundle_sha256')):
        raise ValueError('上一版 Nonoka 团队包缺失或 SHA-256 校验失败，请先恢复原包')
    with zipfile.ZipFile(io.BytesIO(raw)) as archive:
        items = archive.infolist()
        names = {info.filename for info in items}
        if (not {BUNDLE_MANIFEST, 'knowledge.sqlite'} <= names
                or len({name.casefold() for name in names}) != len(items)
                or sum(info.file_size for info in items) > MAX_BUNDLE_BYTES
                or archive.getinfo(BUNDLE_MANIFEST).file_size > MAX_MANIFEST_BYTES):
            raise ValueError('上一版团队包缺少必要文件、存在重名或超过大小限制')
        for info in items:
            name = info.filename
            if (info.is_dir() or stat.S_ISLNK(info.external_attr >> 16)
                    or info.orig_filename != name or compat.safe_path(name) != name
                    or name not in (BUNDLE_MANIFEST, 'knowledge.sqlite') and not name.startswith('rendered/')):
                raise ValueError('上一版团队包包含非法路径')
        manifest = json.loads(archive.read(BUNDLE_MANIFEST))
        native = report['native']
        if (manifest.get('format') != BUNDLE_FORMAT or manifest.get('profile') != profile
                or manifest.get('schema') != 6 or manifest.get('commit') != grammar.MODERN[profile]
                or native.get('verification') != 'native-roundtrip'
                or manifest.get('subjects') != len(parent.snapshot)
                or manifest['team'].get('id') != team_id or manifest['release'].get('id') != release_id
                or manifest['release'].get('parent_id') != parent.parent_id
                or manifest['release'].get('unresolved_merge')
                or any(manifest[key] != native[key] for key in
                       ('profile', 'schema', 'commit', 'engine', 'native_rev', 'subjects'))):
            raise ValueError('上一版团队包的版本或发布信息不匹配')
        digests = manifest.get('files')
        if not isinstance(digests, dict) or set(digests) != names - {BUNDLE_MANIFEST}:
            raise ValueError('上一版团队包与文件清单不符')
        store = archive.read('knowledge.sqlite')
        for path, expected in digests.items():
            if compat.digest(store if path == 'knowledge.sqlite' else archive.read(path)) != expected:
                raise ValueError(f'上一版团队包文件校验失败：{path}')
        if not store.startswith(b'SQLite format 3\x00'):
            raise ValueError('上一版原生知识库文件无效')
        return store


def build_nonoka_bundle(profile, documents, *, team_meta=None, release_meta=None, src=None, package_indexes=None,
                        parent=None, previous=None, personal_snapshot=None, before_pack=None):
    """Validate in an isolated native store and package knowledge.sqlite + rendered/ for Nonoka Sub X."""
    with tempfile.TemporaryDirectory(prefix='finesub-nonoka-bundle-') as directory:
        stage = Path(directory) / 'knowledge'
        if personal_snapshot is not None:
            if (parent is not None or previous is not None or not (release_meta or {}).get('merged_local')
                    or personal_snapshot['profile'] != profile or src is None):
                raise ValueError('个人知识库快照仅可用于同版本的本机合并')
            report = _invoke(profile, {'documents': documents, 'proposals': None, 'compact_store': True,
                                       'local_sources': personal_snapshot['sources'],
                                       'parent_rev': personal_snapshot['rev']},
                             src=src, target=stage, parent_store=personal_snapshot['store'])
            report.update(verification='native-roundtrip', shared_snapshot=False, inherited_from='personal')
        elif parent is None and previous is None:
            report = verify(profile, documents, src=src, target=stage, compact_store=True, package_indexes=package_indexes)
        else:
            if parent is None or previous is None:
                raise ValueError('继承原生历史需要上一版团队包和发布快照')
            try:
                store = _published_store(parent, profile, team_meta['id'], release_meta['parent_id'])
            except (AttributeError, KeyError, TypeError, zipfile.BadZipFile, json.JSONDecodeError) as exc:
                raise ValueError('上一版团队包或清单损坏，请先恢复原包') from exc
            report = _invoke(profile, {'documents': documents, 'proposals': None, 'compact_store': True,
                                       'package_indexes': package_indexes, 'previous': previous,
                                       'parent_rev': parent.report['native']['native_rev']},
                             src=src, target=stage, parent_store=store)
            report.update(verification='native-roundtrip', shared_snapshot=False, inherited_from=parent.id)
        if before_pack is not None:
            before_pack(stage, report)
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
            'format': BUNDLE_FORMAT,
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
        files[BUNDLE_MANIFEST] = json.dumps(manifest, ensure_ascii=False, indent=2).encode('utf-8')
        if len(files[BUNDLE_MANIFEST]) > MAX_MANIFEST_BYTES or sum(map(len, files.values())) > MAX_BUNDLE_BYTES:
            raise ValueError('原生知识库或清单超过客户端大小限制，未发布')
        buf = io.BytesIO()
        with zipfile.ZipFile(buf, 'w', compression=zipfile.ZIP_DEFLATED) as archive:
            for rel in sorted(files):
                archive.writestr(rel, files[rel])
        if buf.tell() > MAX_BUNDLE_BYTES:
            raise ValueError('原生知识库包超过 128 MB，未发布')
        return buf.getvalue(), report
