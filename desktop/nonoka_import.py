"""Convert releases inside isolated Nonoka stores."""
import hashlib
import json
import os
from pathlib import Path, PureWindowsPath
import re
import sqlite3
import sys
import zipfile


# Same pinned Nonoka engine and LF-normalized modules as backend/app/native.py.
COMMIT = 'c9aa3b2fabbe2be6901adcac7eabac9d660d0468'
NODE_DIGEST = '2166d92bd1557e73b9575307a30ea98900d4aedbf9bb59284dee4629624018a9'
# Keep these in sync with backend/app/node_markdown.release_profile.
PROFILES = {
    'finesub-0.5.1': (5, 'Yuuu0109/nonoka-sub-x@af32b0145f70a98199b246704076c384bfda95ee'),
    'finesub-0.6.0': (6, 'Yuuu0109/nonoka-sub-x@eb642f25e7bc83cb18c4e7a4e0289d410c643fbc'),
    'finesub-0.9.0': (6, 'caca2331/finesub@' + COMMIT),
    'finesub-0.10.0': (6, 'caca2331/finesub@d76cf0f2f4423e0a9ef2f2b40b2b0bc8a469905c'),
}


def engine_source(resources):
    for package in resources.glob('*/nonoka_x/engines/finesub-knowledge'):
        try:
            meta = json.loads((package / 'UPSTREAM.json').read_text(encoding='utf-8'))
            if meta.get('engine_version') != '0.9.0' or meta.get('commit') != COMMIT:
                continue
            node = package / 'src/finesub/llm/knowledge/node'
            digest = hashlib.sha256()
            for name in ('apply.py', 'edit.py', 'importer.py', 'proposals.py', 'presets.py',
                         'repo.py', 'schema.py', 'presets/common.toml', 'presets/streamer.toml',
                         'presets/style.toml'):
                digest.update((node / name).read_bytes().replace(b'\r\n', b'\n'))
            if digest.hexdigest() == NODE_DIGEST:
                return package / 'src'
        except (OSError, ValueError):
            continue
    raise ValueError('未找到已验证的 Nonoka X 内置 FineSub 0.9.0，请先启动对应版本的 Nonoka X')


def validate_profile(meta):
    profile = meta.get('profile') if isinstance(meta, dict) else None
    if not isinstance(profile, str) or profile not in PROFILES:
        raise ValueError('无法识别此知识库包的版本')
    schema, reference = PROFILES[profile]
    if meta != {'schema': 1, 'profile': profile, 'knowledge_schema': schema, 'engine_reference': reference}:
        raise ValueError('发布包的规则、引擎来源或知识库版本不一致')
    return profile


def read_release(info):
    with open('release.zip', 'rb') as source:
        digest = hashlib.sha256()
        for block in iter(lambda: source.read(1024 * 1024), b''):
            digest.update(block)
        if digest.hexdigest() != info['sha256'].lower():
            raise ValueError('待导入的知识库包 SHA-256 与发布记录不符')
        source.seek(0)
        return read_documents(source, info)


def read_documents(source, info):
    docs, seen, total, profile = {}, set(), 0, None
    with zipfile.ZipFile(source) as archive:
        if len(archive.filelist) > 2003:
            raise ValueError('知识库包文件过多')
        for item in archive.filelist:
            name = item.filename
            total += item.file_size
            if item.file_size > 2 * 1024**2 or total > 30 * 1024**2:
                raise ValueError('知识库包解压后超过大小限制')
            if name.casefold() in seen or name != item.orig_filename:
                raise ValueError('知识库包文件名重复或无效')
            seen.add(name.casefold())
            if name == 'finesub-review-profile.json':
                profile = validate_profile(json.loads(archive.read(item)))
                continue
            if name == 'finesub-review-compat.json':
                raise ValueError('此版本需要专用兼容工具')
            if (not re.fullmatch(r'(common|streamer|style)/[^/\\:*?"<>|\x00-\x1f]+\.md', name)
                    or PureWindowsPath(name).is_reserved()):
                raise ValueError(f'无法完整导入 {name}，请使用原生发布版本')
            docs[name] = archive.read(item).decode('utf-8-sig').replace('\r\n', '\n')
    expected = info.get('profile')
    permitted = (profile,) if profile else ('legacy-preserve', 'finesub-code-v17')
    if expected and expected not in permitted:
        raise ValueError('知识库包的版本与发布记录不符')
    if not {'common/index.md', 'streamer/index.md'} <= docs.keys():
        raise ValueError('知识库包缺少分类索引')
    entries = {k: v for k, v in docs.items() if k not in ('common/index.md', 'streamer/index.md')}
    if not entries or len(entries) != info['subjects']:
        raise ValueError('知识库包条目数与发布记录不符')
    for name, body in entries.items():
        if not body or body.splitlines()[0].strip() != '# ' + Path(name).stem:
            raise ValueError(f'{name} 的标题与文件名不符')
    return docs, entries, profile is not None


def uses_node_syntax(body):
    # A legacy-preserve export can contain both archive files and Markdown
    # copied from rendered/. The archive grammar treats the fourth column of
    # a term as its reading, whereas current nodes use it for the description.
    visible = re.sub(r'<!--.*?-->', '', body, flags=re.S)
    profile = re.search(r'^## 档案\s*$(.*?)(?=^## |\Z)', visible, re.M | re.S)
    if profile and re.search(r'^(?:- )?(本名|别名|类型|读音|読み|読み方)[:：]', profile[1], re.M):
        return False
    return bool(re.search(r'^(?:-\s+)?\[[^\[\]\n]+\]', visible, re.M))


def add_node(repo, name, body, kinds):
    from finesub.llm.knowledge.node.edit import edit_subject
    from finesub.llm.knowledge.node.importer import parse_entry_text
    from finesub.llm.knowledge.node.proposals import apply_proposals

    category, filename = name.split('/')
    entry = parse_entry_text(Path(filename), body)
    if entry.recategorized_reason:
        raise ValueError(f'{name} 需要单独迁移分类历史')
    proposal = {'op': 'create_entry', 'category': category, 'entry': entry.h1,
                'entry_type': (kinds.get(entry.h1) or '其他') if category == 'common' else '',
                'intro': entry.intro, 'reason': '导入已发布版本'}
    report = apply_proposals([proposal], repo=repo, allow_categories=(category,),
                             knowledge_read_rev=repo.rev, task_id='review-import')
    if report.skipped or report.rolled_back or report.conflicts or report.parked:
        raise ValueError(f'{name} 创建失败，请使用原生发布版本')
    ident = repo.resolve_in(entry.h1, category).subject_id
    for step in range(3):
        text = body if step < 2 else repo.entry_text(ident)
        edit = edit_subject(repo, repo.store.node(ident), text, refresh=False, on_invalid='reject')
        if edit.rejected or edit.staged or (step and edit.changed):
            raise ValueError(f'{name} 未通过 Nonoka 原生回读校验')


def stage(root, info):
    from finesub.llm.knowledge.base import parse_index_text
    from finesub.llm.knowledge.node.repo import KnowledgeRepo
    from finesub.llm.knowledge.node.schema import SCHEMA_VERSION

    if SCHEMA_VERSION != 6:
        raise ValueError('Nonoka 知识库结构版本不匹配')
    docs, entries, declared_nodes = read_release(info)
    legacy = {name for name, body in entries.items()
              if not declared_nodes and not name.startswith('style/') and not uses_node_syntax(body)}
    indices = {cat: parse_index_text(docs[f'{cat}/index.md']) for cat in ('common', 'streamer')}
    for name in legacy:
        dest = root / name
        dest.parent.mkdir(parents=True, exist_ok=True)
        dest.write_bytes(re.sub(r'([^\n])\n(?=## )', r'\1\n\n', entries[name]).encode())
    # The legacy importer creates a subject for every index-only row. Leave
    # out rows for nodes that will be created through the native editor below.
    for cat, rows in indices.items():
        lines = [row.to_line() for row in rows if f'{cat}/{row.key}.md' in legacy]
        if lines:
            (root / cat / 'index.md').write_bytes(('\n'.join(lines) + '\n').encode())
    repo = KnowledgeRepo.open(root, auto_import=bool(legacy))
    try:
        kinds = {row.key: row.entry_type for row in indices['common']}
        for name, body in sorted(entries.items()):
            if name not in legacy:
                add_node(repo, name, body, kinds)
        subjects = repo.subjects()
        paths = {s.payload['category'] + '/' + s.payload['surface'] + '.md' for s in subjects}
        if len(subjects) != len(entries) or paths != entries.keys():
            raise ValueError('Nonoka 回读条目与发布内容不一致')
        repo.refresh_rendered()
        return repo.rev
    finally:
        KnowledgeRepo.forget(root)


def load_engine(resources):
    sys.path.insert(0, str(engine_source(resources)))
    root = Path.cwd() / 'knowledge'
    os.environ['FINESUB_KNOWLEDGE_ROOT'] = str(root)
    from finesub_bootstrap import _launch
    _launch.bind(Path.cwd())
    return root


def build(resources, info):
    root = load_engine(resources)
    rev = stage(root, info)
    db = root / 'knowledge.sqlite'
    conn = sqlite3.connect(db)
    try:
        if conn.execute('PRAGMA journal_mode=DELETE').fetchone() != ('delete',):
            raise ValueError('知识库日志未写回')
        if conn.execute('PRAGMA integrity_check').fetchone() != ('ok',):
            raise ValueError('知识库完整性校验失败')
    finally:
        conn.close()
    manifest = {'format': 'finesub-review-nonoka-bundle-1', 'profile': 'finesub-0.9.0',
                'engine': 'nonoka/finesub-knowledge', 'commit': COMMIT, 'schema': 6,
                'subjects': info['subjects'], 'native_rev': rev, 'files': {},
                'team': {'slug': info['teamSlug'], 'name': info['teamName']},
                'release': {'id': info['releaseId'], 'name': info['releaseName'], 'sha256': info['sha256']}}
    with zipfile.ZipFile('nonoka.zip', 'x', compression=zipfile.ZIP_DEFLATED) as output:
        for path in [db, *(root / 'rendered').rglob('*')]:
            if path.is_file():
                name = path.relative_to(root).as_posix()
                data = path.read_bytes()
                manifest['files'][name] = hashlib.sha256(data).hexdigest()
                output.writestr(name, data)
        output.writestr('finesub-review-team-manifest.json', json.dumps(manifest))


if __name__ == '__main__':
    try:
        request = json.load(sys.stdin)
        build(Path(sys.argv[1]), request)
    except Exception as exc:
        print(str(exc)[:350] or type(exc).__name__)
        sys.exit(1)
