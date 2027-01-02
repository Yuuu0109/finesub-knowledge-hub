"""Convert releases and read knowledge snapshots inside isolated Nonoka stores."""
from contextlib import closing
import hashlib
import json
import os
from pathlib import Path, PureWindowsPath
import re
import shutil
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


def editor_library_id(repo):
    # No store UUID in schema 5/6. The first revision and its oldest node IDs
    # are immutable, unlike the current revision, file timestamp and DB bytes.
    conn = repo.store.conn
    first = conn.execute('SELECT rev, created_at, kind, task_id, proposal_hash, base_rev, note '
                         'FROM revisions ORDER BY rev LIMIT 1').fetchone()
    nodes = conn.execute('SELECT local_id FROM nodes WHERE created_rev = '
                         '(SELECT min(created_rev) FROM nodes) ORDER BY local_id')
    seed = [tuple(first) if first else None, [row[0] for row in nodes]]
    return hashlib.sha256(json.dumps(seed).encode()).hexdigest()


def editor_summary(subject):
    return {'id': subject.local_id, 'name': subject.payload['surface'],
            'category': subject.payload['category'], 'intro': subject.payload.get('intro', '')}


def editor_entry(repo, ident):
    subject = repo.store.node(ident)
    if not subject or subject.kind != 'subject':
        raise ValueError('词条已不存在，请刷新列表')
    # Keep the full, editable human projection (private lines, empty slots,
    # guidance and previous human versions). Never use the sharing export here.
    content = repo.entry_text(ident)
    return {**editor_summary(subject), 'content': content,
            'version': hashlib.sha256(content.encode()).hexdigest()}


def check_rendered_edits(repo, source):
    from finesub.llm.knowledge.node.presets import MATCHABLE_CATEGORIES, preset_for_category

    rendered = source.parent / 'rendered'
    if not rendered.exists():
        return
    # Preserve additional files as well as the manifest. A native refresh
    # removes untracked Markdown files, even if they are someone's new work.
    copy = repo.root / 'rendered'
    shutil.copytree(rendered, copy)
    tracked = set(repo.rendered_manifest().get('files', {}))
    # The native manifest excludes generated indexes. A refresh rewrites
    # those unconditionally, so compare them before applying the edit.
    for category in MATCHABLE_CATEGORIES:
        rel = f'{category}/index.md'
        tracked.add(rel)
        index = copy / rel
        if index.is_file():
            expected = repo.index_text(category) or preset_for_category(category).index_header + '\n'
            if index.read_text(encoding='utf-8') != expected:
                raise ValueError(f'rendered/{rel} 与知识库不一致，请先保留手动修改并在 Nonoka X 中刷新索引')
    if repo.rendered_dirty_files() or any(
            path.relative_to(copy).as_posix() not in tracked for path in copy.glob('*/*.md')):
        raise ValueError('rendered 文件夹中有尚未收录的修改，请先在 Nonoka X 中处理后再保存')


def editor_changes(before, content):
    from finesub.llm.knowledge.node.importer import ImportFormatError, parse_entry_text, strip_comments
    from finesub.llm.knowledge.node.model import METADATA_SECTION

    path = Path('词条.md')
    old = parse_entry_text(path, before)
    try:
        parsed = parse_entry_text(path, content)
        lines = strip_comments(path, content.splitlines())
    except ImportFormatError as exc:
        raise ValueError('请检查词条格式。首行用「# 标题」，简介最多一行，章节用「## 章节名」。' + str(exc)) from exc
    if not parsed.h1 or any(re.match(r'^#(?:\s|$)', line) for line in lines[1:]):
        raise ValueError('词条只能有一个非空的一级标题，请检查「# 标题」')
    names = {s.name for s in parsed.sections}
    if ('' in names or len(names) != len(parsed.sections)
            or sum(line[3:].strip() == METADATA_SECTION for line in lines if line.startswith('## ')) > 1):
        raise ValueError('章节名称不能为空或重复')
    if parsed.has_metadata and (parsed.updated_date, parsed.recategorized_reason) != (
            old.updated_date, old.recategorized_reason):
        raise ValueError('元数据由 Nonoka X 自动维护，请保留原来的日期和重分类理由')
    changes = []
    if old.h1 != parsed.h1:
        changes.append(f'将「{old.h1}」改名为「{parsed.h1}」')
    for section in old.sections:
        if section.name not in names:
            changes.append(f'删除「{section.name}」章节')
    return changes


def save_editor_entry(repo, info, current):
    from finesub.llm.knowledge.node.edit import EditError, edit_subject

    if info.get('version') != current['version']:
        return {'state': 'conflict', 'entry': current}
    content = info.get('content')
    if not isinstance(content, str) or not content.strip() or len(content.encode()) > 1_000_000:
        raise ValueError('词条内容不能为空，且不能超过 1 MB')
    content = content.replace('\r\n', '\n').replace('\r', '\n')
    if content == current['content']:
        return {'state': 'saved', 'entry': current}
    changes = editor_changes(current['content'], content)
    check_rendered_edits(repo, Path(info['source']))

    def apply(text):
        try:
            report = edit_subject(repo, repo.store.node(current['id']), text,
                                  note='FineSub Knowledge Hub 本机编辑', refresh=False, on_invalid='reject')
        except EditError as exc:
            raise ValueError(f'词条未通过原生校验，请检查名称和正文格式。{exc}') from exc
        if report.rejected or report.staged:
            raise ValueError('原生知识库未接受全部修改，未保存。' + '、'.join(report.rejected or report.staged))
        return report.changed

    # The engine may partially apply an edit before reporting rejected lines.
    # Run validation and confirmation exclusively on this disposable snapshot.
    changed = apply(content)
    if changes and info.get('confirmed') is not True:
        return {'state': 'confirm', 'entry': current, 'changes': changes}
    if not changed:
        raise ValueError('没有可写入的正文改动。说明注释、空行和排版会自动生成')
    saved = editor_entry(repo, current['id'])
    if saved['version'] == current['version'] or apply(saved['content']) or repo.refresh_rendered().dirty:
        raise ValueError('原生知识库回读不一致，未保存')
    return {'state': 'saved', 'entry': saved}


def seed_editor_style(ops, parent):
    from finesub.llm.knowledge.node.importer import classify_line
    from finesub.llm.knowledge.node.presets import preset_for_category
    from finesub.llm.knowledge.style import factory_style_lines

    preset = preset_for_category('style')
    try:
        sections = factory_style_lines()
    except (ImportError, OSError) as exc:
        raise ValueError('无法读取 FineSub 出厂风格，请检查 Nonoka X 或取消勾选出厂风格') from exc
    if not sections.get('约定'):
        raise ValueError('未找到 FineSub 出厂风格，请检查 Nonoka X 运行环境')
    # Bind to the new subject directly. append_lines interprets names starting
    # with @ as handles, and its default ordering differs from the editor's.
    for section, lines in sections.items():
        for order, line in enumerate(lines):
            kind, payload = classify_line(line, preset.section(section), preset=preset)
            if kind != 'note':
                raise ValueError(f'FineSub 出厂风格的「{section}」未通过校验')
            ops.append(dict(op='create', kind=kind, payload=payload, parent=parent,
                            section=section, order_key=order))


def generated_editor_text(category, name, intro, body):
    """Accept only the section body. Names, classification and metadata are owned by the editor."""
    from finesub.llm.knowledge.base import _match_normalize
    from finesub.llm.knowledge.node.importer import ImportFormatError, classify_line, parse_entry_text, split_label
    from finesub.llm.knowledge.node.presets import _normalize, preset_for_category

    if not isinstance(body, str) or not body.strip() or len(body.encode()) > 1_000_000:
        raise ValueError('生成的正文不能为空，且不能超过 1 MB')
    body = body.replace('\r\n', '\n').strip()
    forbidden = r'<!--|-->|```|~~~|[\x00-\x08\x0b-\x1f\x7f\x85\u2028\u2029]'
    if not body.startswith('## ') or re.search(forbidden, name + intro + body):
        raise ValueError('正文应从二级标题开始，不能含注释、代码围栏或控制字符')
    header = f'# {name}\n{intro}\n\n'
    try:
        parsed = parse_entry_text(Path('词条.md'), header + body)
    except ImportFormatError as exc:
        raise ValueError('请检查生成的章节格式，不要写入元数据') from exc
    if parsed.has_metadata:
        raise ValueError('元数据由 FineSub 自动维护')

    preset = preset_for_category(category)
    reserved = {'元数据', '最近更新日期', '重分类', '重分类理由', '可见性', 'visibility', 'recategorize',
                'recategorized_reason', 'metadata'}
    sections, seen = {}, set()
    substantive = False
    for section in parsed.sections:
        key = section.name
        spec = preset.section(key)
        if not key or key.startswith('#') or _normalize(key).casefold() in reserved:
            raise ValueError('章节名不能为空，不能修改元数据、分类或可见性')
        if not spec or (spec.name and key != spec.name):
            raise ValueError(f'此分类不支持章节「{key[:32]}」')
        if _normalize(key) in seen:
            raise ValueError(f'章节「{key[:32]}」重复')
        seen.add(_normalize(key))
        rows, labels = [], set()
        sections[key] = rows
        for number, raw, _ in section.lines:
            line = raw.strip().removeprefix('- ').strip()
            if not line:
                continue
            where = f'正文第 {number - 3} 行'
            label, value = split_label(line)
            if (line.startswith(('#', '- ', '* ', '+ ')) or line == '-' or not value.strip()
                    or re.match(r'^(?:本名|别名)\s*[:：]', line)
                    or (line.startswith('[') and (not label or not line.startswith(f'[{label}]')))
                    or _normalize(label).casefold() in reserved
                    or _normalize(re.split(r'[:：=]', line, 1)[0]).casefold() in reserved):
                raise ValueError(f'{where} 格式不正确，请只填写有内容的知识行')
            if label:
                field = spec.label(label)
                if field and field.name != label:
                    raise ValueError(f'{where} 请使用原生标记 [{field.name}]')
                if _match_normalize(label) in labels:
                    raise ValueError(f'{where} 标记重复')
                labels.add(_match_normalize(label))
            if label in ('本名', '别名') and (key != '档案' or label == '别名' and category == 'style'):
                raise ValueError(f'{where} 的身份字段不适用于此章节')
            if category == 'style' and key != '档案' and label:
                field = preset.section('档案').label(label)
                if field and field.values:
                    raise ValueError(f'{where} 的风格档位应写在「档案」')
            if label == '本名':
                if value.strip() != name and not re.match(re.escape(name) + r'\s*[/／]\s*\S', value.strip()):
                    raise ValueError('档案中的本名必须与词条名称一致')
            elif label == '别名' and '|' in value:
                raise ValueError(f'{where} 别名请用顿号分隔')
            else:
                substantive = True
            kind, payload = classify_line(line, spec, preset=preset)
            if kind == 'invalid':
                if 'term' in spec.body_kinds:
                    raise ValueError(f'{where} 请按「原名|中文定名|别名|描述」填写术语')
                raise ValueError(f'{where} {payload["error"]}')
            if spec.max_body_chars and len(line) > spec.max_body_chars:
                raise ValueError(f'{where} 含标记最多 {spec.max_body_chars} 字')
            rows.append('- ' + line)
        if spec.max_lines and len(rows) > spec.max_lines:
            raise ValueError(f'「{key}」最多 {spec.max_lines} 行')
    if not substantive:
        raise ValueError('请至少提供一条本名之外的知识')
    profile = sections.setdefault('档案', [])
    if not any(row.startswith('- [本名]') for row in profile):
        profile.insert(0, '- [本名] ' + name)
    # edit_subject treats missing sections as deletions. Preserve the complete
    # template, inserting custom common sections before its staging section.
    order = list(preset.section_names())
    order[-1:-1] = [key for key in sections if key not in order]
    return header + '\n\n'.join('\n'.join(['## ' + key, *sections.get(key, [])]) for key in order) + '\n'


def generated_editor_rows(text):
    """Compare material lines across the engine's alias formatting and empty-slot projection."""
    from finesub.llm.knowledge.node.edit import _bare_line
    from finesub.llm.knowledge.node.importer import EMPTY_SLOT_RE, parse_entry_text, split_label

    rows = []
    for section in parse_entry_text(Path('词条.md'), text).sections:
        for _, raw, _ in section.lines:
            line = _bare_line(raw).strip()
            if line and not EMPTY_SLOT_RE.match(line):
                label, value = split_label(line)
                value = '、'.join(part.strip() for part in re.split('[、,，]', value))
                rows.append((section.name, label or '', '|'.join(part.strip() for part in value.split('|'))))
    return sorted(rows)


def apply_generated_text(repo, ident, text):
    from finesub.llm.knowledge.node.edit import EditError, edit_subject
    from finesub.llm.knowledge.node.render import subject_aliases

    try:
        report = edit_subject(repo, repo.store.node(ident), text, note='FineSub Knowledge Hub 确认生成的词条正文',
                              refresh=False, on_invalid='reject')
    except EditError as exc:
        if '没有对应' in str(exc):
            raise ValueError('正例和反例的标记必须在约定中存在') from exc
        raise ValueError('正文未通过 FineSub 校验，请检查标记、术语行和别名') from exc
    if not report.changed or report.rejected or report.staged:
        raise ValueError('FineSub 未完整接受生成的正文')
    if generated_editor_rows(text) != generated_editor_rows(repo.entry_text(ident)):
        raise ValueError('生成的正文未完整保留，请检查别名、术语格式和重复行')
    subject = repo.store.node(ident)
    for other in [*subject.payload.get('native_names', []), *subject_aliases(repo.store, ident)]:
        if repo.resolve_in(other, subject.payload['category'], exclude=ident):
            raise ValueError('档案中的译名或别名与已有词条冲突')


def create_editor_entry(repo, info):
    from finesub.llm.knowledge.node.apply import apply_envelope
    from finesub.llm.knowledge.node.edit import edit_subject
    from finesub.llm.knowledge.node.envelope import Envelope
    from finesub.llm.knowledge.node.model import entry_name_problem
    from finesub.llm.knowledge.node.proposals import COMMON_ENTRY_TYPES, intro_problem, translate_model_proposals

    category, kind = info.get('category'), info.get('kind', '')
    name, intro = info.get('name'), info.get('intro')
    seed = info.get('seedStyle', False)
    if category not in ('common', 'streamer', 'style') or info.get('content'):
        raise ValueError('请选择分类并使用原生模板新建词条')
    if category == 'common' and kind == '':
        kind = '其他'
    if kind not in (COMMON_ENTRY_TYPES if category == 'common' else ('',)):
        raise ValueError('请检查通用知识的条目类型')
    if not isinstance(seed, bool) or (seed and category != 'style'):
        raise ValueError('只有翻译风格可以使用出厂风格')
    if not isinstance(name, str) or entry_name_problem(name):
        raise ValueError('名称应为 1 到 100 个字符，不能含竖线、控制符或以分类路径开头')
    if (not isinstance(intro, str) or intro_problem(intro) or intro.strip().startswith('<!--')
            or len(intro.splitlines()) != 1 or '\x00' in intro):
        raise ValueError('请填写一行简介，不能以 # 或注释开头')
    generated = None
    if 'body' in info:
        if seed:
            raise ValueError('生成的正文不能与出厂风格同时写入')
        generated = generated_editor_text(category, name, intro.strip(), info['body'])

    # Use FineSub's create_entry for the native identity row, section order
    # and namespace checks. Apply as a user edit, not as transcript evidence.
    proposal = dict(op='create_entry', category=category, entry=name, intro=intro.strip(),
                    entry_type=kind, reason='用户在本机编辑器中手动新建词条')
    ops, report, drafts, bindings = translate_model_proposals(
        [proposal], repo=repo, knowledge_read_rev=repo.rev, allow_categories=(category,), bindings=[])
    if report.skipped or len(drafts) != 1:
        if repo.resolve_in(name, category):
            raise ValueError('名称与已有词条的名称或别名重复，请换一个名称')
        raise ValueError('未通过 FineSub 新建词条校验，请检查名称和简介')
    handle = next(iter(drafts))
    for op in ops:
        op.pop('_meta', None)
    if seed:
        seed_editor_style(ops, handle)
    if info['operation'] != 'editor_preview_create':
        check_rendered_edits(repo, Path(info['source']))
    envelope = Envelope(task_id='knowledge-edit', assignment_id='hub', context_epoch=0,
                        knowledge_read_rev=repo.rev, ops=ops, handle_bindings=bindings,
                        draft_bindings=list(drafts))
    result = apply_envelope(repo.store, envelope, revision_kind='user', note='FineSub Knowledge Hub 本机新建')
    if (not result.rev or result.rolled_back or result.rejected_ops or result.parked
            or result.conflicts or handle not in result.created):
        raise ValueError('原生知识库未接受新词条，未保存')
    if generated:
        apply_generated_text(repo, result.created[handle], generated)
    saved = editor_entry(repo, result.created[handle])
    subject = repo.store.node(saved['id'])
    if len(saved['content'].encode()) > 1_000_000:
        raise ValueError('词条内容超过 1 MB，请缩短简介')
    check = edit_subject(repo, subject, saved['content'], refresh=False, on_invalid='reject')
    if (saved['name'] != name or saved['category'] != category or saved['intro'] != intro.strip()
            or subject.visibility != 'local'
            or subject.payload.get('entry_type') != kind or check.changed or check.rejected
            or check.staged or repo.refresh_rendered().dirty):
        raise ValueError('新词条回读不一致，未保存')
    # The first entry gives a previously empty database its persistent ID.
    return {'state': 'saved', 'entry': saved, 'savedLibraryId': editor_library_id(repo)}


def editor(resources, info):
    root = load_engine(resources)
    from finesub.llm.knowledge.node.repo import KnowledgeRepo
    from finesub.llm.knowledge.node.schema import SCHEMA_VERSION

    operation = info['operation']
    if operation == 'editor_preview_create':
        if root.exists() or 'source' in info or 'body' not in info:
            raise ValueError('预览仅允许在全新临时库中校验生成的正文')
        schema = SCHEMA_VERSION
    else:
        schema = snapshot_database(Path(info['source']), root)
    read_only = '请先使用 Nonoka X 升级知识库，再编辑词条' if schema != SCHEMA_VERSION else ''
    if operation in ('editor_save', 'editor_create') and read_only:
        raise ValueError(read_only)
    repo = KnowledgeRepo.open(root, auto_import=False)
    try:
        library_id = editor_library_id(repo)
        if operation == 'editor_list':
            result = {'entries': [editor_summary(s) for s in repo.subjects()]}
            if read_only:
                result['readOnlyReason'] = read_only
        elif operation in ('editor_create', 'editor_preview_create'):
            result = create_editor_entry(repo, info)
        else:
            current = editor_entry(repo, info['id'])
            result = current if operation == 'editor_read' else save_editor_entry(repo, info, current)
    finally:
        KnowledgeRepo.forget(root)
    if result.get('state') == 'saved' and result['entry']['version'] != info.get('version'):
        finish_database(root / 'knowledge.sqlite')
    result['libraryId'] = library_id
    Path('editor.json').write_text(json.dumps(result, ensure_ascii=False), encoding='utf-8')


def _file_sig(path):
    try:
        st = os.stat(path)
        return (st.st_mtime_ns, st.st_size)
    except OSError:
        return None


def editor_daemon(resources):
    sys.path.insert(0, str(engine_source(resources)))
    from finesub_bootstrap import _launch
    _launch.bind(Path.cwd())
    from finesub.llm.knowledge.node.repo import KnowledgeRepo
    from finesub.llm.knowledge.node.schema import SCHEMA_VERSION

    root = cached = None
    counter = 0

    def drop_cached():
        nonlocal root, cached
        if root is not None:
            try:
                KnowledgeRepo.forget(root)
            except Exception:
                pass
            try:
                shutil.rmtree(root)
            except FileNotFoundError:
                pass
            root = cached = None

    try:
        for raw in sys.stdin:
            raw = raw.strip()
            if not raw:
                continue
            try:
                info = json.loads(raw)
                operation = info.get('operation')
                if operation not in ('editor_list', 'editor_read'):
                    raise ValueError('不支持的常驻编辑操作')
                source = Path(info['source'])
                sig = (_file_sig(source), _file_sig(str(source) + '-wal'))
                if cached is None or cached['source'] != str(source) or cached['sig'] != sig:
                    drop_cached()
                    counter += 1
                    # Track the directory before validation or opening the repo can fail.
                    root = Path.cwd() / f'snap-{counter}'
                    schema = snapshot_database(source, root)
                    read_only = '请先使用 Nonoka X 升级知识库，再编辑词条' if schema != SCHEMA_VERSION else ''
                    os.environ['FINESUB_KNOWLEDGE_ROOT'] = str(root)
                    repo = KnowledgeRepo.open(root, auto_import=False)
                    cached = {
                        'source': str(source),
                        'sig': sig,
                        'repo': repo,
                        'library_id': editor_library_id(repo),
                        'read_only': read_only,
                    }
                if operation == 'editor_list':
                    result = {'entries': [editor_summary(s) for s in cached['repo'].subjects()]}
                    if cached['read_only']:
                        result['readOnlyReason'] = cached['read_only']
                else:
                    result = editor_entry(cached['repo'], info['id'])
                result['libraryId'] = cached['library_id']
                sys.stdout.write(json.dumps({'ok': True, 'result': result}, ensure_ascii=False) + '\n')
                sys.stdout.flush()
            except Exception as exc:
                drop_cached()
                msg = str(exc)[:350] or type(exc).__name__
                sys.stdout.write(json.dumps({'ok': False, 'error': msg}, ensure_ascii=False) + '\n')
                sys.stdout.flush()
    finally:
        drop_cached()


def finish_database(db):
    with closing(sqlite3.connect(db)) as conn:
        if conn.execute('PRAGMA journal_mode=DELETE').fetchone() != ('delete',):
            raise ValueError('知识库日志未写回')
        if conn.execute('PRAGMA integrity_check').fetchone() != ('ok',):
            raise ValueError('知识库完整性校验失败')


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
    package_database(root, info, rev)


def package_database(root, info, rev):
    db = root / 'knowledge.sqlite'
    finish_database(db)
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
    if len(sys.argv) >= 3 and sys.argv[2] == '--editor-daemon':
        try:
            editor_daemon(Path(sys.argv[1]))
        except Exception as exc:
            print(str(exc)[:350] or type(exc).__name__)
            sys.exit(1)
        sys.exit(0)
    try:
        request = json.load(sys.stdin)
        if request.get('operation') in ('editor_list', 'editor_read', 'editor_save', 'editor_create',
                                        'editor_preview_create'):
            editor(Path(sys.argv[1]), request)
        elif request.get('operation') in ('push_list', 'push_bind'):
            sys.path.insert(0, str(Path.cwd()))
            from share_bridge import run
            run(Path(sys.argv[1]), request)
        elif request.get('operation') in ('merge_snapshot', 'merge_plan', 'merge_apply'):
            # Only the application's private staging directory contains executable modules.
            sys.path.insert(0, str(Path.cwd()))
            from local_merge import run
            run(Path(sys.argv[1]), request)
        elif request.get('operation') == 'extract':
            try:
                extract(Path(sys.argv[1]), request)
            except sqlite3.DatabaseError as exc:
                raise ValueError('无法读取知识库，请检查文件是否完整或被占用') from exc
        else:
            build(Path(sys.argv[1]), request)
    except Exception as exc:
        print(str(exc)[:350] or type(exc).__name__)
        sys.exit(1)
