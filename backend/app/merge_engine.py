"""Deterministic multi-source knowledge merge engine and zero-trust AI proposal validator.

Shared by both:
1. Cloud team aggregation (`MergeSession`: N contributor libraries -> team review queue);
2. Local personal fusion (`scripts/local_runner.py`: team package + personal Nonoka store -> merged slot).

Core invariant: NEVER infer a deletion from missing files or missing lines in an incoming source.
"""
from __future__ import annotations

from collections import defaultdict
import csv
import io
import json
from pathlib import PurePosixPath
import re
import unicodedata
import zipfile

from . import compat, delta, native, node_markdown

PUNCT_RE = re.compile(r'[\s!！?？·・._\-—~～()（）「」『』《》【】\[\]:：;；,，、/／\\"\'`]+')
ALLOWED_AI_OPS = frozenset({'append_row', 'update_row', 'set_intro', 'conflict_choice'})
TABLE_TITLE_ALIASES = frozenset({'角色名', '名称', '名字', '姓名', '条目', '条目名', '标题', 'name', 'title', 'entry'})
TABLE_CATEGORY_ALIASES = frozenset({'分类', '类别', 'category'})
TABLE_KIND_ALIASES = frozenset({'类型', '子类型', 'kind', 'type'})
TABLE_INTRO_ALIASES = frozenset({'简介', '概述', '介绍', 'intro', 'summary'})
TABLE_SECTION_ALIASES = frozenset({'章节', 'section'})
TABLE_TERM_SRC = frozenset({'原文', '源语言', '日文', '英文', 'source', 'term'})
TABLE_TERM_ZH = frozenset({'译名', '中文定名', '定名', '中文', 'translation', 'zh'})
TABLE_TERM_ALIAS = frozenset({'术语别名', '别名', 'aliases', 'alias'})
TABLE_TERM_DESC = frozenset({'说明', '描述', '备注', 'description', 'note'})


def _t2s(text: str) -> str:
    try:
        from opencc import OpenCC  # type: ignore
        if 'cc' not in _t2s_cache:
            _t2s_cache['cc'] = OpenCC('t2s')
        return _t2s_cache['cc'].convert(text)
    except Exception:
        return text


_t2s_cache: dict = {}


def exact_key(name: str) -> str:
    return node_markdown.match_key(_t2s(name or ''))


def fuzzy_key(name: str) -> str:
    base = unicodedata.normalize('NFKC', _t2s(name or '')).casefold()
    return PUNCT_RE.sub('', base)


def _split_aliases(raw: str) -> list[str]:
    return [x.strip() for x in re.split(r'[,、，/／;；]+', raw or '') if x.strip()]


def _extract_rows_with_lines(content: str, *, view=None, category=None) -> tuple[str, list[dict]]:
    """Parse markdown into (intro, [{line, section, kind, key, body}])."""
    if view and 'error' not in view:
        return view['intro'], view['rows']
    try:
        cleaned = node_markdown.clean_lines(content)
    except ValueError:
        cleaned = list(enumerate(content.splitlines(), 1))
    section = '简介'
    intro = ''
    rows = []
    for lineno, line in cleaned:
        stripped = line.strip()
        if not stripped:
            continue
        if lineno == 1 and line.startswith('# '):
            continue
        if line.startswith('# ') and not rows and not intro and section == '简介':
            continue
        if line.startswith('## '):
            section = line[3:].strip()
            continue
        body = re.sub(r'^\s*[-*]\s+', '', line, count=1).strip()
        if not body or re.fullmatch(r'\[[^\[\]]+\]', body):
            continue
        if section == '元数据' and re.match(r'^最近更新日期\s*[:：]', body):
            continue
        if section == '简介':
            if not intro:
                intro = body
            else:
                rows.append({'line': lineno, 'section': '背景', 'kind': 'note', 'key': '', 'body': body})
            continue
        sec, kind, k = delta.key(section, body)
        if category == 'style' and kind == 'term':
            # Offline compatibility preview. Native style sections contain
            # prose, even when an example has several pipe-separated voices.
            kind, k = 'note', ''
        rows.append({'line': lineno, 'section': sec, 'kind': kind, 'key': k, 'body': body})
    return intro, rows


def _sanitize_title(raw: str) -> str:
    value = re.sub(r'[\\/:*?"<>|\r\n#]+', ' ', (raw or '').strip()).strip(' .')
    return value[:120] or '未命名条目'


def _parse_table_bytes(filename: str, data: bytes, default_category: str) -> list[dict]:
    """Parse CSV/TSV spreadsheet rows into structured candidate documents with row provenance."""
    from . import materials

    text = compat.text_decode(data)
    dialect = 'excel-tab' if filename.lower().endswith('.tsv') or '\t' in text.splitlines()[0] else 'excel'
    reader = csv.reader(io.StringIO(text), dialect=dialect)
    raw_rows = list(reader)
    if len(raw_rows) < 2:
        raise ValueError('表格至少需要包含表头与一行数据')
    headers = [h.strip() for h in raw_rows[0]]
    lower_headers = [h.casefold() for h in headers]

    def find_col(aliases: frozenset[str]) -> int | None:
        for idx, h in enumerate(lower_headers):
            if h in aliases:
                return idx
        return None

    title_idx = find_col(TABLE_TITLE_ALIASES)
    if title_idx is None:
        title_idx = 0
    cat_idx = find_col(TABLE_CATEGORY_ALIASES)
    kind_idx = find_col(TABLE_KIND_ALIASES)
    intro_idx = find_col(TABLE_INTRO_ALIASES)
    sec_idx = find_col(TABLE_SECTION_ALIASES)
    src_idx = find_col(TABLE_TERM_SRC)
    zh_idx = find_col(TABLE_TERM_ZH)
    alias_idx = find_col(TABLE_TERM_ALIAS)
    desc_idx = find_col(TABLE_TERM_DESC)

    grouped: dict[tuple[str, str], dict] = {}
    for row_no, cols in enumerate(raw_rows[1:], 2):
        if not any(c.strip() for c in cols):
            continue
        def cell(idx: int | None) -> str:
            return cols[idx].strip() if idx is not None and idx < len(cols) else ''

        title = _sanitize_title(cell(title_idx))
        cat = cell(cat_idx).lower() if cat_idx is not None else default_category
        if cat not in node_markdown.CATEGORIES:
            cat = default_category if default_category in node_markdown.CATEGORIES else 'common'
        key = (cat, title)
        entry = grouped.setdefault(key, {
            'category': cat, 'title': title, 'kind': cell(kind_idx),
            'intro': cell(intro_idx) or f'{title} · 表格导入',
            'profile_lines': [f'- [本名] {title}'],
            'extra_sections': defaultdict(list),
            'raw_lines': [],
        })
        if cell(kind_idx) and not entry['kind']:
            entry['kind'] = cell(kind_idx)
        if cell(intro_idx):
            entry['intro'] = cell(intro_idx)

        # If spreadsheet provides 4-column term columns, emit structured term rows.
        if src_idx is not None and zh_idx is not None and cell(src_idx) and cell(zh_idx):
            sec = cell(sec_idx) or ('频道用语' if cat == 'streamer' else '术语')
            t_alias = cell(alias_idx)
            t_desc = cell(desc_idx) or f'表格第 {row_no} 行导入'
            term_line = f'- {cell(src_idx)} | {cell(zh_idx)} | {t_alias} | {t_desc}'
            if term_line not in entry['extra_sections'][sec]:
                entry['extra_sections'][sec].append(term_line)
        else:
            for idx, header in enumerate(headers):
                if idx in (title_idx, cat_idx, kind_idx, intro_idx, sec_idx):
                    continue
                val = cell(idx)
                if not val:
                    continue
                mapped = materials.INDEX.get(header.casefold()) or header
                if mapped == '角色名' and val == title:
                    continue
                line = f'- [{mapped}] {val}'
                target_sec = '档案' if mapped in ('本名', '别名', '读音', '生日', '所属', '官方译名', '配音', '关系') else (cell(sec_idx) or '背景')
                if target_sec == '档案':
                    if line not in entry['profile_lines']:
                        entry['profile_lines'].append(line)
                elif line not in entry['extra_sections'][target_sec]:
                    entry['extra_sections'][target_sec].append(line)

    docs = []
    for (cat, title), item in grouped.items():
        parts = [f'# {title}', item['intro'], '', '## 档案', *item['profile_lines']]
        for sec, lines in item['extra_sections'].items():
            parts.extend(['', f'## {sec}', *lines])
        content = '\n'.join(parts).strip() + '\n'
        docs.append({
            'category': cat,
            'raw_path': f'{cat}/{title}.md',
            'title': title,
            'kind': item['kind'] or ('其他' if cat == 'common' else ''),
            'aliases': compat.metadata(f'{cat}/{title}.md', content)['aliases'],
            'raw_content': content,
            'unstructured': False,
        })
    return docs


def parse_source_upload(filename: str, data: bytes, *, default_category: str = 'common',
                        profile: str = 'finesub-0.9.0', src=None) -> tuple[list[dict], dict]:
    """Parse any supported external source (ZIP / Markdown / raw notes / CSV / TSV) without hard-rejecting raw notes."""
    safe = compat.safe_path(filename)
    lower = safe.lower()
    if len(data) > compat.MAX_TOTAL:
        raise ValueError('上传来源超过 30 MB 上限')

    meta = {'source_kind': 'raw_markdown', 'source_profile': '', 'manifest': {}, 'notices': []}
    raw_docs: list[dict] = []

    if lower.endswith(('.csv', '.tsv')):
        meta['source_kind'] = 'table_import'
        raw_docs = _parse_table_bytes(safe, data, default_category)
    elif lower.endswith('.zip'):
        with zipfile.ZipFile(io.BytesIO(data)) as z:
            members = z.infolist()
            if len(members) > compat.MAX_FILES or sum(x.file_size for x in members) > compat.MAX_TOTAL:
                raise ValueError('压缩包超过 2000 个文件或解压后超过 30 MB')
            files: list[tuple[str, bytes | None]] = []
            seen = set()
            for item in members:
                if item.is_dir():
                    continue
                path = compat.safe_path(item.filename)
                if any(p.startswith('.') or p == '__MACOSX' for p in path.split('/')):
                    continue
                if path.casefold() in seen:
                    continue
                seen.add(path.casefold())
                if item.file_size > compat.MAX_FILE:
                    meta['notices'].append(f'跳过超大文件：{path}')
                    continue
                if path in ('source-manifest.json', 'finesub-review-profile.json', 'finesub-review-team-manifest.json'):
                    try:
                        parsed_manifest = json.loads(compat.text_decode(z.read(item)))
                        meta['manifest'][path] = parsed_manifest
                        if path == 'source-manifest.json':
                            meta['source_kind'] = 'nonoka_sqlite_extract'
                        elif path == 'finesub-review-team-manifest.json':
                            meta['source_kind'] = 'team_package'
                            meta['source_profile'] = parsed_manifest.get('profile', '')
                        elif path == 'finesub-review-profile.json':
                            meta['source_profile'] = parsed_manifest.get('profile', '')
                    except (ValueError, json.JSONDecodeError):
                        pass
                    continue
                if path.lower().endswith(('.md', '.csv', '.tsv')):
                    files.append((path, z.read(item)))
                elif path.endswith('knowledge.sqlite'):
                    files.append((path, None))

        md_files = [(p, d) for p, d in files if d is None or p.lower().endswith('.md')]
        table_files = [(p, d) for p, d in files if d is not None and p.lower().endswith(('.csv', '.tsv'))]
        try:
            selected, notices = compat.select_sources(md_files)
            meta['notices'].extend(notices)
        except ValueError as exc:
            raise ValueError(f'{exc}。请先用本机桌面端或 scripts/nonoka_slots.py extract-source 提取脱敏包') from exc
        if meta['source_kind'] == 'raw_markdown' and any('rendered' in p.split('/') for p, _ in selected):
            meta['source_kind'] = 'finesub_rendered'
        kinds = compat.index_types(selected)
        for path, raw in selected:
            if raw is None or not path.lower().endswith('.md'):
                continue
            text = compat.text_decode(raw).replace('\r\n', '\n')
            try:
                target = compat.knowledge_path(path)
                if target.startswith('translation/') or target.endswith('/index.md'):
                    continue
                cat = target.split('/')[0]
                title = PurePosixPath(target).stem
                unstructured = False
            except ValueError:
                cat = default_category if default_category in node_markdown.CATEGORIES else 'common'
                title = _sanitize_title(PurePosixPath(path).stem)
                target = f'{cat}/{title}.md'
                unstructured = True
            raw_docs.append({
                'category': cat, 'raw_path': target, 'title': title,
                'kind': kinds.get(target, ''), 'raw_content': text, 'unstructured': unstructured,
            })
        for path, raw in table_files:
            raw_docs.extend(_parse_table_bytes(path, raw, default_category))
    elif lower.endswith(('.md', '.txt')):
        text = compat.text_decode(data).replace('\r\n', '\n')
        cat = default_category if default_category in node_markdown.CATEGORIES else 'common'
        title = _sanitize_title(PurePosixPath(safe).stem)
        heading = re.search(r'^#\s+(.+?)\s*$', text, re.M)
        if heading:
            title = _sanitize_title(heading.group(1))
        target = f'{cat}/{title}.md'
        raw_docs.append({
            'category': cat, 'raw_path': target, 'title': title,
            'kind': '', 'raw_content': text, 'unstructured': not lower.endswith('.md'),
        })
    else:
        raise ValueError('支持 ZIP（rendered/提取包/团队包）、Markdown、TXT 笔记及 CSV/TSV 表格')

    enriched = []
    views = native.project(profile, ((d['category'], d['raw_content']) for d in raw_docs), src=src)
    for doc in raw_docs:
        content = doc['raw_content']
        view = views.get((doc['category'], content))
        if profile in node_markdown.NODE_PROFILES:
            # Remove private guidance, keeping line numbers stable for quotes.
            visible = dict(node_markdown.clean_lines(content))
            content = '\n'.join(visible.get(n, '') for n in range(1, max(visible, default=0) + 1)) + '\n'
        meta_info = compat.metadata(doc['raw_path'], content)
        _, val_errors = compat.validate(doc['raw_path'], content, profile)
        intro, rows = _extract_rows_with_lines(content, view=view, category=doc['category'])
        if view and view.get('error'):
            val_errors.append(view['error'])
        is_unstructured = bool(doc.get('unstructured')) or (not re.search(r'^##\s+', content, re.M))
        enriched.append({
            'category': doc['category'],
            'raw_path': doc['raw_path'],
            'title': doc['title'],
            'kind': doc.get('kind') or meta_info['kind'] or ('其他' if doc['category'] == 'common' else ''),
            'aliases': doc.get('aliases') or meta_info['aliases'],
            'raw_content': content,
            'parsed_rows': rows,
            'intro': intro,
            'unstructured': is_unstructured,
            'validation_errors': val_errors,
        })
    if not enriched:
        raise ValueError('上传来源中未解析到任何可用知识内容')
    return enriched, meta


def documents_from_material(info: dict, *, default_category: str = 'common') -> list[dict]:
    """Convert extracted public material facts into MergeSourceDoc records grouped by character/group."""
    groups: dict[int, list[dict]] = defaultdict(list)
    for fact in info.get('facts', []):
        groups[int(fact.get('group', 0))].append(fact)
    docs = []
    for group_id, facts in sorted(groups.items()):
        name_fact = next((f for f in facts if f['label'] == '角色名'), None)
        title = _sanitize_title(name_fact['value'] if name_fact else f'公开资料-{group_id}')
        cat = default_category if default_category in node_markdown.CATEGORIES else 'common'
        lines = [f'# {title}', f'{title} · 公开资料', '', '## 公开资料']
        for f in facts:
            lines.append(f"- [{f['label']}] {f['value']}")
        content = '\n'.join(lines) + '\n'
        intro, rows = _extract_rows_with_lines(content)
        docs.append({
            'category': cat,
            'raw_path': f'{cat}/{title}.md',
            'title': title,
            'kind': '其他' if cat == 'common' else '',
            'aliases': ', '.join(f['value'] for f in facts if f['label'] == '别名'),
            'raw_content': content,
            'parsed_rows': rows,
            'intro': intro,
            'unstructured': False,
            'validation_errors': [],
        })
    return docs


def _term_parts(body: str) -> list[str]:
    return [part.strip() for part in body.split('|', 3)]


def _row_key(row):
    key = row.get('token') or (exact_key(row['key']) if row['key'] else row['body'])
    return row['section'], row['kind'], key


def _merge_term_rows(base_row: dict | None, incoming_rows: list[dict]) -> tuple[str | None, list[dict], dict | None]:
    """Deterministically union term aliases when zh translation & desc match; otherwise emit conflict."""
    all_rows = ([base_row] if base_row else []) + incoming_rows
    parsed = [(r, r.get('fields') or _term_parts(r['body'])) for r in all_rows if r['body'].count('|') >= 3]
    if not parsed:
        return None, [], None
    zh_set = {p[1] for _, p in parsed if len(p) >= 2}
    desc_set = {p[3] for _, p in parsed if len(p) >= 4 and p[3]}
    if len(zh_set) == 1 and len(desc_set) <= 1:
        canonical_src = parsed[0][1][0]
        canonical_zh = next(iter(zh_set))
        canonical_desc = next(iter(desc_set), '')
        merged_aliases: list[str] = []
        seen_alias = set()
        for row, parts in parsed:
            aliases = row.get('aliases')
            if aliases is None:
                aliases = [(exact_key(a), a) for a in _split_aliases(parts[2])]
            for ak, a in aliases:
                if ak not in seen_alias:
                    seen_alias.add(ak)
                    merged_aliases.append(a)
        first, fields = parsed[0]
        original = first.get('aliases')
        if original is None:
            original = [(exact_key(a), a) for a in _split_aliases(fields[2])]
        if fields[3] == canonical_desc and seen_alias == {token for token, _ in original}:
            body = first['body']  # do not introduce whitespace-only revisions
        else:
            body = f'{canonical_src} | {canonical_zh} | {"、".join(merged_aliases)} | {canonical_desc}'
        ev_ids = [r['eid'] for r, _ in parsed]
        return body, ev_ids, None
    # Conflicting translation or description
    options = []
    seen_bodies = {}
    for r, _ in parsed:
        if r['body'] in seen_bodies:
            seen_bodies[r['body']]['evidence_ids'].append(r['eid'])
        else:
            opt = {'body': r['body'], 'evidence_ids': [r['eid']]}
            seen_bodies[r['body']] = opt
            options.append(opt)
    conflict = {
        'section': all_rows[0]['section'],
        'kind': 'term',
        'key': parsed[0][1][0],
        'options': options,
    }
    return (base_row['body'] if base_row else parsed[0][0]['body']), [r['eid'] for r, _ in parsed], conflict


def _render_document(title: str, intro: str, section_rows: dict[str, list[str]], section_order: list[str]) -> str:
    lines = [f'# {title}', intro or f'{title}。']
    emitted = set()
    ordered = [s for s in section_order if s in section_rows] + [s for s in section_rows if s not in section_order]
    # Keep 元数据 at the bottom if present
    if '元数据' in ordered:
        ordered = [s for s in ordered if s != '元数据'] + ['元数据']
    for sec in ordered:
        bodies = section_rows.get(sec) or []
        if not bodies or sec in emitted:
            continue
        emitted.add(sec)
        lines.extend(['', f'## {sec}'])
        for body in bodies:
            lines.append(body if body.startswith('- ') else f'- {body}')
    return '\n'.join(lines).strip() + '\n'


def build_merge_units(baseline_docs: dict[str, dict], source_docs: list[dict], profile: str, *,
                      exact_only: bool = False, src=None) -> list[dict]:
    """Run Stage-1 deterministic clustering, union-only merge, conflict detection and 4-bucket classification."""
    # Build lookup indexes from baseline docs
    base_by_path: dict[str, dict] = {}
    exact_to_base: dict[tuple[str, str], str] = {}
    name_to_bases: dict[str, set[str]] = defaultdict(set)
    fuzzy_to_bases: dict[str, set[str]] = defaultdict(set)
    base_terms: dict[str, set[str]] = {}
    # Reparse at index time, as a session can have been uploaded under older
    # grammar or under a different team profile. One isolated call per batch.
    entries = [(p.split('/')[0], d['content']) for p, d in baseline_docs.items()]
    entries.extend((d['category'], d.get('content', d.get('raw_content'))) for d in source_docs)
    views = native.project(profile, entries, src=src)

    for path, info in baseline_docs.items():
        cat = path.split('/')[0]
        title = PurePosixPath(path).stem
        content = info['content']
        view = views.get((cat, content), {})
        if view.get('error') or view.get('title', title) != title:
            raise ValueError(f'基准库 {path} 不能按当前原生规则解析：{view.get("error", "标题和路径不同")}')
        intro, rows = _extract_rows_with_lines(content, view=view, category=cat)
        meta = compat.metadata(path, content)
        aliases = view['aliases'] if view else _split_aliases(meta['aliases'])
        try:
            native_names = view['names'] if view else node_markdown.native_names(content, title)
        except ValueError:
            native_names = []
        base_by_path[path] = {
            'path': path, 'category': cat, 'title': title, 'entry_id': info.get('entry_id'),
            'kind': info.get('kind') or meta['kind'], 'content': content, 'intro': intro, 'rows': rows,
            'intro_line': view.get('intro_line', 2),
        }
        ek = view.get('title_key') or exact_key(title)
        exact_to_base[(cat, ek)] = path
        if cat != 'style':
            names = [title, *native_names, *aliases]
            for n, token in zip(names, view.get('match_keys') or map(exact_key, names), strict=True):
                if n.strip():
                    name_to_bases[token].add(path)
                    fk = fuzzy_key(n)
                    if fk:
                        fuzzy_to_bases[fk].add(path)
            base_terms[path] = {_row_key(r)[2] for r in rows if r['kind'] == 'term' and r['key']}

    # Group source docs into logical entity clusters
    clusters: dict[str, dict] = {}
    fuzzy_to_cluster: dict[str, str] = {}
    exact_to_cluster: dict[tuple[str, str], str] = {}

    def ensure_cluster(cluster_key: str, category: str, target_path: str, base_path: str | None = None) -> dict:
        if cluster_key not in clusters:
            base_info = base_by_path.get(base_path) if base_path else None
            clusters[cluster_key] = {
                'cluster_key': cluster_key,
                'category': category,
                'target_path': target_path,
                'target_entry_id': base_info['entry_id'] if base_info else None,
                'base_paths': [base_path] if base_path else [],
                'source_docs': [],
                'ambiguous_reasons': [],
                'candidate_titles': set([PurePosixPath(target_path).stem]),
            }
        return clusters[cluster_key]

    for doc in source_docs:
        cat = doc['category']
        title = doc['title']
        text = doc.get('content', doc.get('raw_content'))
        view = views.get((cat, text), {})
        if view:
            if view.get('error') or view['title'] != title:
                doc = {**doc, 'unstructured': True}
                view = {}
            else:
                doc = {**doc, 'intro': view['intro'], 'intro_line': view.get('intro_line', 2),
                       'parsed_rows': view['rows']}
        if exact_only:
            # A human may distinguish homonyms. Keep the projected row,
            # quotes, original source path and identity untouched.
            title = doc.get('split_title', title)
            path = f'{cat}/{title}.md'
            base_path = path if path in base_by_path else None
            ck = ('base:' if base_path else 'new:') + path.casefold()
            ensure_cluster(ck, cat, path, base_path)['source_docs'].append(doc)
            continue
        ek = view.get('title_key') or exact_key(title)
        fk = fuzzy_key(title)
        doc_terms = {_row_key(r)[2] for r in doc.get('parsed_rows', []) if r['kind'] == 'term' and r['key']}

        # 1. Exact path / exact category+title match against baseline
        matched_base = exact_to_base.get((cat, ek))
        ambiguous_reason = ''

        # 2. Cross-category or alias/fuzzy match against baseline (non-style)
        if not matched_base and cat != 'style':
            alias_hits = set()
            for token in view.get('match_keys') or map(exact_key, [title, *_split_aliases(doc.get('aliases', ''))]):
                alias_hits |= name_to_bases.get(token, set())
            fuzzy_hits = set(fuzzy_to_bases.get(fk, set())) if fk else set()
            # Term Jaccard recall for very similar subjects
            term_hits = set()
            if len(doc_terms) >= 2:
                for bpath, bterms in base_terms.items():
                    if len(bterms) >= 2:
                        inter = len(doc_terms & bterms)
                        union = len(doc_terms | bterms)
                        if inter >= 2 and union and (inter / union) >= 0.4:
                            term_hits.add(bpath)
            all_hits = alias_hits | fuzzy_hits | term_hits
            if len(all_hits) == 1:
                candidate_base = next(iter(all_hits))
                if candidate_base.split('/')[0] != cat:
                    matched_base = candidate_base
                    ambiguous_reason = f'跨分类重名候选：{doc["raw_path"]} 与总库 {candidate_base}'
                elif candidate_base in alias_hits and exact_key(PurePosixPath(candidate_base).stem) == ek:
                    matched_base = candidate_base
                else:
                    matched_base = candidate_base
                    ambiguous_reason = f'疑似跨名同体：{title} ↔ {PurePosixPath(candidate_base).stem}'
            elif len(all_hits) > 1:
                matched_base = sorted(all_hits)[0]
                ambiguous_reason = f'命中多个总库候选：{"、".join(sorted(all_hits))}'

        if matched_base:
            ck = f'base:{matched_base.casefold()}'
            cluster = ensure_cluster(ck, base_by_path[matched_base]['category'], matched_base, base_path=matched_base)
            if ambiguous_reason:
                cluster['ambiguous_reasons'].append(ambiguous_reason)
                cluster['candidate_titles'].add(title)
            if fk and cat != 'style':
                fuzzy_to_cluster.setdefault(fk, ck)
            exact_to_cluster[(cat, ek)] = ck
            cluster['source_docs'].append(doc)
            continue

        # 3. Match against already-created new-entity clusters (exact or fuzzy)
        existing_ck = exact_to_cluster.get((cat, ek))
        if not existing_ck and cat != 'style' and fk and fk in fuzzy_to_cluster:
            existing_ck = fuzzy_to_cluster[fk]
            ambiguous_reason = f'多源疑似跨名同体：{title} ↔ {PurePosixPath(clusters[existing_ck]["target_path"]).stem}'
        if existing_ck:
            cluster = clusters[existing_ck]
            if ambiguous_reason:
                cluster['ambiguous_reasons'].append(ambiguous_reason)
                cluster['candidate_titles'].add(title)
            cluster['source_docs'].append(doc)
        else:
            target_path = f'{cat}/{title}.md'
            ck = f'new:{target_path.casefold()}'
            cluster = ensure_cluster(ck, cat, target_path)
            exact_to_cluster[(cat, ek)] = ck
            if fk and cat != 'style':
                fuzzy_to_cluster[fk] = ck
            cluster['source_docs'].append(doc)

    # Assemble deterministic draft, evidence pool, conflicts, and bucket per cluster
    units = []
    for ck, cluster in sorted(clusters.items()):
        target_path = cluster['target_path']
        category = cluster['category']
        title = PurePosixPath(target_path).stem
        base_path = cluster['base_paths'][0] if cluster['base_paths'] else None
        base_info = base_by_path.get(base_path) if base_path else None

        evidence_pool: dict[str, dict] = {}
        conflicts: list[dict] = []
        section_order: list[str] = []
        section_items: dict[str, list[dict]] = defaultdict(list)
        line_provenance: list[dict] = []

        # Track intro values
        base_intro = base_info['intro'] if base_info else ''
        intro_candidates: dict[str, list[str]] = defaultdict(list)
        if base_intro:
            line = base_info['intro_line']
            eid = f'B:L{line}'
            evidence_pool[eid] = {
                'source_code': 'B', 'label': '总库当前正式版', 'raw_path': target_path,
                'line': line, 'section': '简介', 'text': base_intro,
            }
            intro_candidates[base_intro].append(eid)

        # Register baseline rows
        base_row_map: dict[tuple[str, str, str], list[dict]] = defaultdict(list)
        if base_info:
            for r in base_info['rows']:
                eid = f'B:L{r["line"]}'
                rec = {**r, 'eid': eid, 'source_code': 'B', 'label': '总库当前正式版', 'raw_path': target_path}
                evidence_pool[eid] = {
                    'source_code': 'B', 'label': '总库当前正式版', 'raw_path': target_path,
                    'line': r['line'], 'section': r['section'], 'text': r['body'],
                }
                if r['section'] not in section_order:
                    section_order.append(r['section'])
                row_key = _row_key(r)
                base_row_map[row_key].append(rec)

        # Register all source doc rows
        inc_row_map: dict[tuple[str, str, str], list[dict]] = defaultdict(list)
        any_unstructured = False
        kind_hint = base_info['kind'] if base_info else ''
        source_summaries = []
        for doc in cluster['source_docs']:
            if doc.get('unstructured'):
                any_unstructured = True
            if not kind_hint and doc.get('kind'):
                kind_hint = doc['kind']
            scode = doc['source_code']
            source_summaries.append({
                'source_id': doc['source_id'], 'code': scode, 'label': doc['label'],
                'raw_path': doc['raw_path'], 'title': doc['title'], 'unstructured': bool(doc.get('unstructured')),
            })
            if doc.get('intro'):
                line = doc.get('intro_line', 2)
                eid = f'{scode}:L{line}'
                idx = 1
                while eid in evidence_pool:
                    idx += 1
                    eid = f'{scode}:L{line}_{idx}'
                evidence_pool[eid] = {
                    'source_id': doc['source_id'], 'source_code': scode, 'label': doc['label'],
                    'raw_path': doc['raw_path'], 'line': line, 'section': '简介', 'text': doc['intro'],
                }
                intro_candidates[doc['intro']].append(eid)
            for r in doc.get('parsed_rows', []):
                eid = f'{scode}:L{r["line"]}'
                idx = 1
                while eid in evidence_pool:
                    idx += 1
                    eid = f'{scode}:L{r["line"]}_{idx}'
                rec = {**r, 'eid': eid, 'source_id': doc['source_id'], 'source_code': scode,
                       'label': doc['label'], 'raw_path': doc['raw_path']}
                evidence_pool[eid] = {
                    'source_id': doc['source_id'], 'source_code': scode, 'label': doc['label'],
                    'raw_path': doc['raw_path'], 'line': r['line'], 'section': r['section'], 'text': r['body'],
                }
                if r['section'] not in section_order:
                    section_order.append(r['section'])
                row_key = _row_key(r)
                inc_row_map[row_key].append(rec)

        # Resolve intro
        chosen_intro = base_intro
        if len(intro_candidates) == 1:
            chosen_intro = next(iter(intro_candidates))
        elif len(intro_candidates) > 1:
            if not chosen_intro:
                chosen_intro = max(intro_candidates.items(), key=lambda kv: (len(kv[1]), len(kv[0])))[0]
            conflicts.append({
                'section': '简介', 'kind': 'intro', 'key': '简介',
                'options': [{'body': text, 'evidence_ids': eids} for text, eids in intro_candidates.items()],
            })

        # Merge rows union-only (baseline rows are ALWAYS preserved)
        all_keys = list(dict.fromkeys([*base_row_map.keys(), *inc_row_map.keys()]))
        rendered_sections: dict[str, list[str]] = defaultdict(list)

        for rkey in all_keys:
            sec, kind, _ = rkey
            b_list = base_row_map.get(rkey, [])
            i_list = inc_row_map.get(rkey, [])
            if views and len(b_list) > 1:
                # Repeated labels or homonyms already in the library cannot
                # safely be collapsed by selecting the first matching row.
                by_body = defaultdict(list)
                for rec in [*b_list, *i_list]:
                    by_body[rec['body']].append(rec['eid'])
                for rec in b_list:
                    rendered_sections[sec].append(rec['body'])
                    line_provenance.append({'section': sec, 'body': rec['body'],
                                            'evidence_ids': by_body[rec['body']], 'synthesis': 'direct'})
                if set(by_body) - {r['body'] for r in b_list}:
                    conflicts.append({'section': sec, 'kind': kind, 'key': rkey[2],
                                      'options': [{'body': b, 'evidence_ids': ids} for b, ids in by_body.items()]})
            elif kind == 'term':
                merged_body, ev_ids, conflict = _merge_term_rows(b_list[0] if b_list else None, i_list)
                if conflict:
                    conflicts.append(conflict)
                if merged_body and merged_body not in rendered_sections[sec]:
                    rendered_sections[sec].append(merged_body)
                    line_provenance.append({
                        'section': sec, 'body': merged_body, 'evidence_ids': ev_ids,
                        'synthesis': 'conflict_default' if conflict else ('consensus' if len(ev_ids) > 1 else 'direct'),
                    })
            elif kind in ('label', 'field'):
                by_body: dict[str, list[str]] = defaultdict(list)
                for rec in [*b_list, *i_list]:
                    by_body[rec['body']].append(rec['eid'])
                if len(by_body) == 1:
                    body, ev_ids = next(iter(by_body.items()))
                    rendered_sections[sec].append(body)
                    line_provenance.append({
                        'section': sec, 'body': body, 'evidence_ids': ev_ids,
                        'synthesis': 'consensus' if len(ev_ids) > 1 else 'direct',
                    })
                else:
                    # Baseline stays in deterministic draft; record explicit conflict for model/human choice.
                    chosen_body = b_list[0]['body'] if b_list else next(iter(by_body))
                    rendered_sections[sec].append(chosen_body)
                    conflicts.append({
                        'section': sec, 'kind': kind, 'key': rkey[2],
                        'options': [{'body': b, 'evidence_ids': eids} for b, eids in by_body.items()],
                    })
                    line_provenance.append({
                        'section': sec, 'body': chosen_body, 'evidence_ids': by_body[chosen_body],
                        'synthesis': 'conflict_default',
                    })
            else:
                # Exact dedup for note rows
                by_body: dict[str, list[str]] = defaultdict(list)
                for rec in [*b_list, *i_list]:
                    by_body[rec['body']].append(rec['eid'])
                for body, ev_ids in by_body.items():
                    if body not in rendered_sections[sec]:
                        rendered_sections[sec].append(body)
                        line_provenance.append({
                            'section': sec, 'body': body, 'evidence_ids': ev_ids,
                            'synthesis': 'consensus' if len(ev_ids) > 1 else 'direct',
                        })

        draft = _render_document(title, chosen_intro, rendered_sections, section_order)
        # Skip units that have zero effective changes against baseline and no ambiguities/conflicts
        if base_info and not cluster['ambiguous_reasons'] and not conflicts and not any_unstructured:
            if views:
                # The baseline rows do not include the renderer's check notes.
                before = [(r['section'], r['body']) for r in base_info['rows']]
                after = [(sec, body) for sec, bodies in rendered_sections.items() for body in bodies]
                unchanged = chosen_intro == base_intro and before == after
            else:
                unchanged = not delta.changes(base_info['content'], draft)
            if unchanged:
                continue

        _, val_errors = compat.validate(target_path, draft, profile, baseline=base_info['content'] if base_info else None)
        if val_errors:
            conflicts.append({'section': '格式校验', 'kind': 'validation', 'key': 'schema', 'errors': val_errors, 'options': []})

        if cluster['ambiguous_reasons']:
            bucket = 'entity_ambiguity'
        elif any_unstructured:
            bucket = 'unstructured_note'
        elif conflicts or val_errors:
            bucket = 'field_conflict'
        elif base_info:
            bucket = 'additive_clean'
        else:
            bucket = 'pure_new'

        needs_ai = bucket in ('entity_ambiguity', 'field_conflict', 'unstructured_note')
        parser_commit = node_markdown.MODERN[profile] if views else None
        stamp = compat.digest(json.dumps([
            profile, parser_commit, ck, target_path, bucket, draft,
            sorted(evidence_pool.keys()), conflicts, cluster['ambiguous_reasons'],
        ], ensure_ascii=False, sort_keys=True))

        units.append({
            'cluster_key': ck,
            'category': category,
            'target_entry_id': cluster['target_entry_id'],
            'target_path': target_path,
            'kind_hint': kind_hint or ('其他' if category == 'common' else ''),
            'bucket': bucket,
            'unit_stamp': stamp,
            'evidence_pool': evidence_pool,
            'conflicts': conflicts,
            'candidates': [{'reasons': cluster['ambiguous_reasons'], 'parser_commit': parser_commit,
                            'titles': sorted(cluster['candidate_titles']),
                            'sources': source_summaries}],
            'line_provenance': line_provenance,
            'deterministic_draft': draft,
            'final_content': draft,
            'ai_status': 'pending' if needs_ai else 'not_needed',
            'status': 'open' if needs_ai else 'ready',
        })
    return units


def split_distinct(unit: dict, baseline_docs: dict, source_docs: list[dict], profile: str, *,
                   src=None, split_titles=None) -> list[dict]:
    """Rebuild only the original sources of this cluster, without another fuzzy match."""
    refs = {(s['source_id'], s['raw_path']) for c in unit['candidates'] for s in c['sources']}
    docs = [d for d in source_docs if (d['source_id'], d['raw_path']) in refs]
    if split_titles is not None:
        if (len(docs) < 2 or len({d['raw_path'] for d in docs}) != 1
                or len(docs) != len(split_titles) or set(split_titles) != {d['source_id'] for d in docs}):
            raise ValueError('请为同一原始路径的每份来源分别指定标题')
        titles = {source: title.strip() for source, title in split_titles.items()}
        if any(not title or _sanitize_title(title) != title for title in titles.values()):
            raise ValueError('拆分标题不能为空，不能含路径字符，长度最多 120 字')
        if len({exact_key(title) for title in titles.values()}) != len(docs):
            raise ValueError('拆分标题不能重名')
        docs = [dict(d, split_title=titles[d['source_id']]) for d in docs]
    paths = {f'{d["category"]}/{d.get("split_title", d["title"])}.md' for d in docs}
    if split_titles is not None and (paths & baseline_docs.keys()) - {docs[0]['raw_path']}:
        raise ValueError('拆分标题不能覆盖其他已发布条目')
    if len({p.casefold() for p in paths | {unit['target_path']}}) < 2:
        return []  # Identical names cannot be separated safely without a human.
    bases = {path: baseline_docs[path] for path in paths if path in baseline_docs}
    return build_merge_units(bases, docs, profile, exact_only=True, src=src)


def reconcile_absorptions(target_path, content, absorb_paths, baseline_docs, evidence_pool, provenance, *,
                          prefer_target=False, profile=None, src=None):
    """Union published facts before deleting aliases. Conflicting values require a human choice."""
    category = target_path.split('/')[0]
    entries = [(category, content)] + [(category, baseline_docs[p]['content'])
                                       for p in [target_path, *absorb_paths] if p in baseline_docs]
    views = native.project(profile, entries, src=src)
    for view in views.values():
        if view.get('error'):
            raise ValueError(view['error'])
    intro, rows = _extract_rows_with_lines(content, view=views.get((category, content)), category=category)
    sections = defaultdict(list)
    positions = {}
    citations = {(p['section'], p['body']): p for p in provenance}
    choices = []
    aliases = [views.get((category, baseline_docs.get(p, {}).get('content')), {}).get(
        'quoted_title', PurePosixPath(p).stem) for p in absorb_paths]
    alias_ids = []
    use_aliases = not target_path.startswith('style/')

    existing_rows = {}
    for r in rows:
        positions[_row_key(r)] = len(sections[r['section']])
        existing_rows[_row_key(r)] = r
        sections[r['section']].append(r['body'])

    def cite(section, body, ids, previous=None):
        row = citations.pop((section, previous or body), None)
        if row is None:
            row = {'section': section, 'evidence_ids': [], 'synthesis': 'direct'}
            provenance.append(row)
        row['body'] = body
        row['evidence_ids'] = list(dict.fromkeys([*row['evidence_ids'], *ids]))
        citations[section, body] = row

    for index, path in enumerate([target_path, *absorb_paths]):
        if path not in baseline_docs:
            continue
        old_text = baseline_docs[path]['content']
        old_view = views.get((category, old_text), {})
        old_intro, old_rows = _extract_rows_with_lines(old_text, view=old_view, category=category)
        if old_intro:
            old_rows = [{'line': old_view.get('intro_line', 2), 'section': '简介',
                         'kind': 'intro', 'key': '', 'body': old_intro}, *old_rows]
        for r in old_rows:
            sec, body = r['section'], r['body']
            eid = f'B:L{r["line"]}'
            if evidence_pool.get(eid, {}).get('raw_path') != path:
                eid = f'B{index}:L{r["line"]}'
            evidence_pool[eid] = {'source_code': 'B', 'label': '总库当前正式版', 'raw_path': path,
                                  'line': r['line'], 'section': sec, 'text': body}
            if r['kind'] == 'intro':
                previous = intro
                if body not in intro:
                    intro = ' '.join([body, intro] if index == 0 else [intro, body]).strip()
                cite(sec, intro, [eid], previous)
                continue
            if use_aliases and sec == '档案' and r['key'] in ('别名', '本名') and (index or r['key'] == '别名'):
                aliases.extend(r['names'] if 'names' in r else
                               _split_aliases(re.sub(r'^(?:\[[^\]]+\]|[^:：]+[:：])\s*', '', body)))
                alias_ids.append(eid)
                continue
            key = _row_key(r)
            if key not in positions:
                positions[key] = len(sections[sec])
                existing_rows[key] = r
                sections[sec].append(body)
            pos = positions[key]
            existing = sections[sec][pos]
            if existing != body:
                merged = None
                if r['kind'] == 'term':
                    prior = existing_rows[key]
                    merged, _, conflict = _merge_term_rows({**prior, 'body': existing, 'eid': ''}, [{**r, 'eid': eid}])
                    if conflict:
                        merged = None
                    elif 'aliases' in prior:
                        existing_rows[key] = {**prior, 'fields': _term_parts(merged),
                                              'aliases': [*prior['aliases'], *r['aliases']]}
                if merged:
                    body = merged
                elif index == 0 and prefer_target:
                    # A newly selected canonical entry takes priority over source-only defaults.
                    # Never cite the displaced value as evidence for the published one.
                    previous = citations.get((sec, existing))
                    if previous:
                        previous.update(evidence_ids=[], synthesis='direct', conflict_note='')
                else:
                    prior_ids = citations.get((sec, existing), {}).get('evidence_ids', [])
                    choices.append({'kind': 'absorption', 'section': sec, 'key': r['key'],
                                    'requires_human_choice': True,
                                    'options': [{'body': existing, 'evidence_ids': prior_ids},
                                                {'body': body, 'evidence_ids': [eid]}]})
                    continue
            sections[sec][pos] = body
            cite(sec, body, [eid], existing)

    if aliases and use_aliases:
        archive = sections['档案']
        idx = next((i for i, b in enumerate(archive) if re.match(r'^(?:\[别名\]|别名[:：])', b)), None)
        current = archive[idx] if idx is not None else ''
        names = next((r['names'] for r in rows if r['body'] == current and 'names' in r), None)
        if names is None:
            names = _split_aliases(re.sub(r'^(?:\[别名\]|别名[:：])\s*', '', current))
        prefix = '别名: ' if current.startswith('别名') else '[别名] '
        body = prefix + '、'.join(dict.fromkeys([*names, *aliases]))
        if idx is None:
            archive.append(body)
        else:
            archive[idx] = body
        if alias_ids or current:
            cite('档案', body, alias_ids, current)
    return _render_document(PurePosixPath(target_path).stem, intro, sections, list(sections)), choices


def reviewed_provenance(content, provenance, choices, *, category=None, profile=None):
    """Keep the supporting quotes when a reviewer reconciles published values."""
    view = native.project(profile, [(category, content)]).get((category, content))
    intro, rows = _extract_rows_with_lines(content, view=view, category=category)
    visible = {(r['section'], r['body']) for r in rows} | {('简介', intro)}
    kept = {(p['section'], p['body']): p for p in provenance if (p['section'], p['body']) in visible}
    alternatives = defaultdict(list)
    for choice in choices:
        if choice.get('kind') in ('intro', 'label', 'field', 'term', 'absorption'):
            alternatives[choice['section'], exact_key(choice['key'])].extend(choice['options'])
    intro_row = {'section': '简介', 'key': '简介', 'body': intro}
    for row in [intro_row, *rows]:
        options = alternatives.get((row['section'], exact_key(row['key'])), [])
        # Selecting one original value should cite only that value. A fresh
        # manual synthesis keeps the competing quotes for later inspection.
        selected = [o for o in options if o['body'] == row['body']]
        ids = [e for o in selected or options for e in o['evidence_ids']]
        if ids:
            kept[row['section'], row['body']] = {
                'section': row['section'], 'body': row['body'], 'synthesis': 'manual',
                'evidence_ids': list(dict.fromkeys(ids))}
    return list(kept.values())


def _checked_conflict_choice(op, conflicts, evidence_pool):
    """A manual choice may annotate the original alternatives, never replace or reorder their evidence."""
    options = op.get('options')
    if not isinstance(options, list) or not options:
        raise ValueError('conflict_choice 缺少有效 options')
    section, key = op.get('section'), op.get('key')
    matches = [c for c in conflicts if c['section'] == section and c['key'] == key]
    if len(matches) != 1:
        raise ValueError('conflict_choice 必须指向当前词条的一项分歧')
    conflict = matches[0]
    remaining = {o['body']: o['evidence_ids'] for o in conflict['options']}
    for option in options:
        body = option.get('body') if isinstance(option, dict) else None
        ids = option.get('evidence_ids') if isinstance(option, dict) else None
        allowed = remaining.pop(body, []) if isinstance(body, str) else []
        if not isinstance(ids, list) or not ids or any(
                not isinstance(e, str) or e not in evidence_pool or e not in allowed for e in ids):
            raise ValueError('conflict_choice 每个选项必须引用该选项原文对应的 evidence_ids')
    if remaining:
        raise ValueError('conflict_choice 需要列出这项分歧的所有选项')
    return {**conflict, 'requires_human_choice': True, 'summary': str(op.get('summary') or '')}


def _covers_conflict(op, conflict, evidence_pool):
    """Check evidence for each distinct value, not just a count of sources or model confidence."""
    note = op.get('conflict_note')
    if not isinstance(note, str) or not note.strip():
        return False
    cited = set(op['evidence_ids'])
    options = conflict['options']
    if not options or any(not cited.intersection(o['evidence_ids']) for o in options):
        return False
    body = op['body'].strip()
    alternatives = [o['body'] for o in options]
    if body in alternatives:
        return True
    # A synthesis can rephrase prose or combine facts, but should not invent
    # a third number, field value or translation in place of the cited values.
    quotes = '\n'.join(evidence_pool[e]['text'] for e in cited)
    if set(re.findall(r'\d+', body)) - set(re.findall(r'\d+', quotes)):
        return False
    if conflict['kind'] == 'term':
        return _term_parts(body)[1] in {_term_parts(b)[1] for b in alternatives}
    if conflict['kind'] in ('label', 'field'):
        values = [re.sub(r'^(?:\[[^\]]+\]|[^:：]+[:：])\s*', '', b) for b in alternatives]
        return all(v and v in body for v in values)
    return conflict['kind'] == 'intro'


def apply_ai_proposal(unit: dict, proposal: dict, profile: str, baseline_content: str | None = None, *,
                      baseline_docs: dict | None = None, src=None) -> dict:
    """Zero-trust validation and deterministic rendering of a Runner AI proposal.

    Enforces:
    - No delete_entry or silent baseline removal;
    - Every emitted fact/operation cites valid evidence_ids from unit.evidence_pool;
    - Rendered Markdown passes compat.validate(); otherwise returns repairable_errors.
    """
    if not isinstance(proposal, dict):
        raise ValueError('提案必须是 JSON 对象')
    evidence_pool = dict(unit.get('evidence_pool') or {})
    ops = proposal.get('operations')
    if not isinstance(ops, list):
        raise ValueError('提案缺少 operations 列表')

    target_path = unit['target_path']
    category = unit['category']
    title = PurePosixPath(target_path).stem
    absorb_paths: list[str] = []

    entity_decision = proposal.get('entity_decision') or {}
    if not isinstance(entity_decision, dict):
        raise ValueError('词条判断格式有误')
    verdict = entity_decision.get('verdict')
    if verdict is None and unit.get('bucket') == 'entity_ambiguity':
        verdict = 'uncertain'
    if verdict not in (None, 'same_entity', 'distinct', 'uncertain'):
        raise ValueError('无法识别词条判断结果')
    if verdict in ('distinct', 'uncertain'):
        # Never apply operations written against mixed evidence. The caller can
        # split distinct sources, otherwise the draft is for manual review only.
        choice = {'kind': 'entity', 'section': '请核对', 'key': '是否为同一词条',
                  'requires_human_choice': True, 'options': []}
        return {'target_path': target_path, 'entity_verdict': verdict, 'absorb_paths': [],
                'rendered': unit['deterministic_draft'], 'line_provenance': unit.get('line_provenance', []),
                'validation_errors': [], 'unresolved_choices': [choice]}
    if verdict == 'same_entity':
        canonical = _sanitize_title(str(entity_decision.get('canonical_title') or title))
        title = canonical
        target_path = f'{category}/{title}.md'
        absorbed_titles = entity_decision.get('absorb_titles_as_aliases') or []
        if not isinstance(absorbed_titles, list):
            raise ValueError('需合并的旧标题必须是列表')
        absorb_paths = list(dict.fromkeys(
            f'{category}/{_sanitize_title(name)}.md' for name in absorbed_titles
            if isinstance(name, str) and name.strip() and _sanitize_title(name) != title))

    # Start from deterministic draft (which preserves all baseline lines)
    base_draft = unit.get('deterministic_draft') or ''
    # Use the same section-aware identities to locate AI edits as we did to
    # resolve the sources. Never turn a line of dialogue into a term update.
    updates = [(str(o.get('section') or '').strip(), str(o.get('body') or '').strip())
               for o in ops if isinstance(o, dict) and o.get('op') in ('append_row', 'update_row')]
    probes = [f'# 校验\n示例。\n## {s}\n- {b}\n' for s, b in updates]
    views = native.project(profile, ((category, text) for text in [base_draft, *probes]), src=src)
    intro, rows = _extract_rows_with_lines(base_draft, view=views.get((category, base_draft)), category=category)
    keys = {(r['section'], r['body']): (r['kind'], r['key']) for r in rows}
    for key, text in zip(updates, probes):
        projected = views.get((category, text), {}).get('rows', [])
        if len(projected) == 1:
            row = projected[0]
            keys[key] = (row['kind'], row['key'])
        elif views:
            raise ValueError('建议行无法按原生规则解析，请核对章节、标签和正文')
    section_order: list[str] = []
    section_rows: dict[str, list[str]] = defaultdict(list)
    for r in rows:
        if r['section'] not in section_order:
            section_order.append(r['section'])
        section_rows[r['section']].append(r['body'])

    provenance = [dict(row) for row in unit.get('line_provenance') or []]
    # Keep every original disagreement pending until an edit to that specific
    # field covers its alternatives. Format errors are rechecked at the end.
    conflicts = [c for c in unit.get('conflicts', []) if c['kind'] != 'validation']
    pending_fields = {(c['section'], c['kind'], exact_key(c['key'])) for c in conflicts}
    original_ids = {(p['section'], p['body']): set(p['evidence_ids']) for p in provenance}
    for eid, evidence in evidence_pool.items():
        if evidence.get('section') == '简介':
            original_ids.setdefault(('简介', evidence['text']), set()).add(eid)
    manual = {}
    edits = {}
    appended_fields = set()
    unresolved_choices: list[dict] = []

    def track_edit(field, previous, op):
        if field[2] and field in edits:
            raise ValueError('同一字段请合并为一条改写操作')
        related = original_ids.get((field[0], previous))
        if field not in pending_fields and related and not related.intersection(op['evidence_ids']):
            raise ValueError('改写无分歧的内容时必须引用对应原文的 evidence_ids')
        edits[field] = op

    for idx, op in enumerate(ops):
        if not isinstance(op, dict):
            raise ValueError(f'第 {idx + 1} 条操作必须是对象')
        kind = op.get('op')
        if not isinstance(kind, str) or kind not in ALLOWED_AI_OPS:
            raise ValueError(f'不允许的提案操作：{kind}（AI 禁止生成删除词条指令）')

        if kind == 'conflict_choice':
            choice = _checked_conflict_choice(op, conflicts, evidence_pool)
            manual[choice['section'], choice['key']] = choice
            continue

        ev_ids = op.get('evidence_ids')
        if not isinstance(ev_ids, list) or not ev_ids or not all(isinstance(e, str) for e in ev_ids):
            raise ValueError(f'第 {idx + 1} 条操作缺少 evidence_ids 溯源编号')
        missing = [e for e in ev_ids if e not in evidence_pool]
        if missing:
            raise ValueError(f'第 {idx + 1} 条操作引用了不存在的证据编号：{", ".join(missing)}')

        body = op.get('body')
        if not isinstance(body, str) or not body.strip() or len(body.strip().splitlines()) != 1:
            raise ValueError(f'第 {idx + 1} 条操作需要一行非空正文')
        body = body.strip()
        if kind == 'set_intro':
            section = '简介'
            track_edit((section, 'intro', '简介'), intro, op)
            intro = body
        elif kind in ('append_row', 'update_row'):
            section = str(op.get('section') or '').strip()
            if not section or len(section.splitlines()) != 1 or section == '元数据':
                raise ValueError(f'第 {idx + 1} 条操作缺少有效 section/body 或试图改写元数据')
            if section not in section_order:
                section_order.append(section)
            new_kind, new_key = keys.get((section, body), delta.key(section, body)[1:])
            if kind == 'update_row':
                match_key_str = str(op.get('match_key') or '').strip()
                matches = []
                hints = []
                for i, existing_body in enumerate(section_rows[section]):
                    ekind, ekey = keys.get((section, existing_body), delta.key(section, existing_body)[1:])
                    if new_kind == ekind and new_key and exact_key(new_key) == exact_key(ekey):
                        matches.append(i)
                    if match_key_str and match_key_str in existing_body:
                        hints.append(i)
                # Another row can mention the field in a correction note.
                # Prefer the parsed label or term over incidental substrings.
                if matches and match_key_str and exact_key(match_key_str) != exact_key(new_key):
                    if not set(matches).intersection(hints):
                        raise ValueError('match_key 与改写字段不一致')
                if not matches:
                    matches = hints
                if len(matches) > 1:
                    raise ValueError('建议同时命中多行，请明确指定要修改的内容')
                if matches:
                    previous = section_rows[section][matches[0]]
                    old_kind, old_key = keys.get((section, previous), delta.key(section, previous)[1:])
                    if old_kind != new_kind or exact_key(old_key) != exact_key(new_key):
                        raise ValueError('update_row 必须保留原标签或源词，不能覆盖其他字段')
                    track_edit((section, old_kind, exact_key(old_key)), previous, op)
                    section_rows[section][matches[0]] = body
                    provenance = [p for p in provenance if (p['section'], p['body']) != (section, previous)]
                elif body not in section_rows[section]:
                    section_rows[section].append(body)
            elif body not in section_rows[section]:
                appended_fields.add((section, new_kind, exact_key(new_key)))
                section_rows[section].append(body)
        provenance.append({
            'section': section, 'body': body, 'evidence_ids': ev_ids,
            'synthesis': str(op.get('synthesis') or 'ai_merged'),
            'conflict_note': str(op.get('conflict_note') or ''),
        })

    for conflict in conflicts:
        section, key = conflict['section'], conflict['key']
        if (section, key) in manual:
            unresolved_choices.append(manual[section, key])
            continue
        field = section, conflict['kind'], exact_key(key)
        edit = edits.get(field)
        if field not in appended_fields and edit and _covers_conflict(edit, conflict, evidence_pool):
            continue
        if (not edit and conflict['kind'] == 'intro'
                and any(path in (baseline_docs or {}) for path in absorb_paths)):
            # Absorption already joins published introductions. Keep incoming
            # introductions too, with their original citations, before that pass.
            options = conflict['options']
            intro = ' '.join(o['body'] for o in options)
            provenance.append({'section': '简介', 'body': intro, 'synthesis': 'direct',
                               'evidence_ids': [e for o in options for e in o['evidence_ids']]})
            continue
        unresolved_choices.append({**conflict, 'requires_human_choice': True})

    rendered = _render_document(title, intro, section_rows, section_order)
    if absorb_paths or target_path != unit['target_path']:
        rendered, choices = reconcile_absorptions(target_path, rendered, absorb_paths, baseline_docs or {},
                                                  evidence_pool, provenance, prefer_target=target_path != unit['target_path'],
                                                  profile=profile, src=src)
        unresolved_choices.extend(choices)
        if baseline_docs is not None:
            baseline_content = baseline_docs.get(target_path, {}).get('content')
    _, val_errors = compat.validate(target_path, rendered, profile, baseline=baseline_content)
    return {
        'target_path': target_path,
        'evidence_pool': evidence_pool,
        'rendered': rendered,
        'line_provenance': provenance,
        'validation_errors': val_errors,
        'unresolved_choices': unresolved_choices,
        'absorb_paths': absorb_paths,
    }
