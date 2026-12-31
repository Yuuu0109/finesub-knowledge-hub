"""Convert releases and read knowledge snapshots inside isolated Nonoka stores."""
from contextlib import closing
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


def snapshot_database(source, root):
    # Never open the original with KnowledgeRepo: it can migrate a store on open.
    # SQLite backup includes committed WAL records and excludes uncommitted work.
    root.mkdir()
    with closing(sqlite3.connect(root / 'knowledge.sqlite')) as copy:
        copy.execute('PRAGMA trusted_schema=OFF')
        with closing(sqlite3.connect(source.as_uri() + '?mode=ro', uri=True, timeout=5)) as original:
            original.execute('PRAGMA trusted_schema=OFF')
            original.execute('PRAGMA query_only=ON')
            original.backup(copy)
        # Inspect the exact snapshot the engine will open, even if the live store changes.
        if copy.execute("SELECT 1 FROM sqlite_schema WHERE type IN ('trigger','view') "
                        "OR upper(sql) LIKE 'CREATE VIRTUAL TABLE%'").fetchone():
            raise ValueError('此知识库包含不支持的内容，请改选导出的文件夹')
        tables = {r[0] for r in copy.execute("SELECT name FROM sqlite_schema WHERE type='table'")}
        if not {'meta', 'nodes', 'node_versions', 'revisions', 'membership_versions'} <= tables:
            raise ValueError('请选择 FineSub 或 Nonoka 的知识库文件')
        version = copy.execute("SELECT value FROM meta WHERE key='schema_version'").fetchone()
        if not version or str(version[0]) not in ('5', '6'):
            raise ValueError('暂不支持这个版本，请改选已导出的 rendered 文件夹')
        copy.execute('PRAGMA journal_mode=DELETE')
        if copy.execute('PRAGMA integrity_check').fetchone() != ('ok',):
            raise ValueError('知识库文件不完整，请检查后重试')
    return int(version[0])


class ShareableStore:
    """Apply native visibility to related entries and child lines before rendering."""
    def __init__(self, store):
        self.store = store
        self.skipped = set()

    def __getattr__(self, name):
        return getattr(self.store, name)

    def node(self, *args, **kwargs):
        node = self.store.node(*args, **kwargs)
        if node and (node.visibility != 'shareable' or node.payload.get('visibility') in ('local', 'local_only')):
            if node.kind != 'subject':
                self.skipped.add(node.local_id)
            return None
        return node


def extract_documents(root, source, include_local, check_shareable=False):
    """Read an isolated snapshot for both the desktop and the standalone CLI."""
    schema = snapshot_database(source, root)
    from finesub.llm.knowledge.node.repo import KnowledgeRepo, rendered_file_name
    from finesub.llm.knowledge.node.render import render_subject

    repo = KnowledgeRepo.open(root, auto_import=False)
    result = {'schema': schema, 'documents': [], 'skippedSubjects': 0, 'skippedNodes': 0}
    try:
        public = ShareableStore(repo.store)
        store = repo.store if include_local else public
        size = 0
        for subject in repo.subjects():
            if not include_local and public.node(subject.local_id) is None:
                result['skippedSubjects'] += 1
                continue
            category = subject.payload['category']
            if category not in ('common', 'streamer', 'style'):
                raise ValueError('发现不支持的知识分类，请先核对原库')
            # Omit historical human marks and full-preview guidance.
            text = render_subject(store, subject.local_id, mode='human', preview='partial')
            size += len(text.encode('utf-8'))
            if size > 30 * 1024 * 1024 or len(result['documents']) >= 1999:
                raise ValueError('知识库过大，请分批提取')
            doc = {'path': category + '/' + rendered_file_name(subject),
                   'body': text, 'kind': subject.payload.get('entry_type') or ''}
            if check_shareable:
                # Compare both projections of the same snapshot. A mixed entry
                # must stay local as a whole, including its title and aliases.
                doc['shareable'] = public.node(subject.local_id) is not None and text == render_subject(
                    public, subject.local_id, mode='human', preview='partial')
            result['documents'].append(doc)
        result['skippedNodes'] = len(public.skipped)
    finally:
        KnowledgeRepo.forget(root)
    return result


def extract(resources, info):
    result = extract_documents(load_engine(resources), Path(info['source']), info['includeLocal'])
    Path('documents.json').write_text(json.dumps(result, ensure_ascii=False), encoding='utf-8')


def build(resources, info):
    root = load_engine(resources)
    if info.get('operation') == 'snapshot':
        # Replace from the full database, including local visibility and history.
        snapshot_database(Path(info['source']), root)
        from finesub.llm.knowledge.node.repo import KnowledgeRepo
        repo = KnowledgeRepo.open(root, auto_import=False)
        try:
            info['subjects'] = len(repo.subjects())
            repo.refresh_rendered()
            rev = repo.rev
        finally:
            KnowledgeRepo.forget(root)
    else:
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
                'release': {} if 'source' in info else
                           {'id': info['releaseId'], 'name': info['releaseName'], 'sha256': info['sha256']}}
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
        if request.get('operation') == 'extract':
            try:
                extract(Path(sys.argv[1]), request)
            except sqlite3.DatabaseError as exc:
                raise ValueError('无法读取知识库，请检查文件是否完整或被占用') from exc
        else:
            build(Path(sys.argv[1]), request)
    except Exception as exc:
        print(str(exc)[:350] or type(exc).__name__)
        sys.exit(1)
