"""Run in an isolated interpreter with one pre-checked, operator-installed engine."""
from contextlib import closing
import json
from pathlib import Path
import sqlite3
import sys


def _compact_sqlite(db_path: Path):
    """Checkpoint WAL, vacuum and verify integrity so the store is a clean standalone file."""
    conn = sqlite3.connect(str(db_path))
    try:
        conn.execute('PRAGMA wal_checkpoint(TRUNCATE)')
        conn.execute('PRAGMA journal_mode=DELETE')
        conn.execute('VACUUM')
        check = conn.execute('PRAGMA integrity_check').fetchone()
        if not check or check[0] != 'ok':
            raise ValueError(f'原生知识库完整性校验失败：{check}')
    finally:
        conn.close()
    for suffix in ('-wal', '-shm'):
        Path(str(db_path) + suffix).unlink(missing_ok=True)


def apply_proposals(repo, proposals):
    from finesub.llm.knowledge.node.apply import apply_envelope
    from finesub.llm.knowledge.node.envelope import Envelope
    from finesub.llm.knowledge.node.proposals import translate_model_proposals

    ops, report, _, bindings = translate_model_proposals(
        proposals, repo=repo, knowledge_read_rev=repo.rev, bindings=[],
        allow_categories=('common', 'streamer', 'style'))
    if report.skipped:
        raise ValueError(report.skipped[0].reason)
    if not ops:
        return
    ops = [{k: v for k, v in op.items() if k != '_meta'} for op in ops]
    envelope = Envelope(task_id='review-stage', assignment_id='team', context_epoch=0,
                        knowledge_read_rev=repo.rev, ops=ops, handle_bindings=bindings,
                        draft_bindings=sorted({o['handle'] for o in ops if o.get('op') == 'create' and o.get('handle')}))
    result = apply_envelope(repo.store, envelope, revision_kind='user', invalid_ops='rollback')
    if result.rolled_back or result.rejected_ops or result.conflicts:
        raise ValueError(str(result.rejected_ops or result.conflicts or result.rollback_reason))


def project_entry(category, content):
    """Read the same editable projection that FineSub harvests. No database IO."""
    from finesub.llm.knowledge.base import _match_normalize, _parse_entry_for_index, join_names
    from finesub.llm.knowledge.node.edit import _bare_line
    from finesub.llm.knowledge.node.importer import (
        EMPTY_SLOT_RE, ImportFormatError, classify_line, parse_entry_text, split_names,
    )
    from finesub.llm.knowledge.node.presets import preset_for_category

    try:
        parsed = parse_entry_text(Path('entry.md'), content)
    except ImportFormatError as exc:
        return {'error': str(exc)}
    if parsed.recategorized_reason:
        return {'error': '原生重分类历史需单独迁移'}
    preset = preset_for_category(category)
    title, _, names, aliases = _parse_entry_for_index(content)
    rows = []
    for section in parsed.sections:
        spec = preset.section(section.name)
        if spec is None:
            return {'error': f'{category} 不支持章节「{section.name}」'}
        for line, raw, _ in section.lines:
            # _bare_line also removes only the check notes managed by FineSub.
            body = _bare_line(raw).strip()
            if not body or EMPTY_SLOT_RE.fullmatch(body):
                continue
            kind, data = classify_line(body, spec, preset=preset)
            if kind == 'invalid':
                return {'error': f'第 {line} 行：{data["error"]}'}
            label = data.get('label', '')
            row = {'line': line, 'section': section.name, 'body': body,
                   'kind': 'label' if label else 'note', 'label': label, 'key': label}
            if kind == 'term':
                surface = data['surface'].strip()
                key = f'[{label}] {surface}' if label else surface
                # Keep the visible form of each alias (including native quoting)
                # separate from its identity. A slash can be part of a name.
                terms = [[_match_normalize(a), join_names([a])] for a in split_names(data['alias_text'])]
                row.update(kind='term', key=key, token=_match_normalize(key), aliases=terms,
                           fields=[key, data['zh'].strip(), data['alias_text'].strip(), data['desc'].strip()])
            elif label == '别名' and section.name == '档案' and category != 'style':
                row['names'] = [join_names([name]) for name in aliases]
            elif label == '本名' and section.name == '档案' and category != 'style':
                row['names'] = [join_names([name]) for name in names]
            rows.append(row)
    return {'intro': parsed.intro.strip(), 'rows': rows, 'title': parsed.h1,
            'title_key': _match_normalize(parsed.h1), 'quoted_title': join_names([parsed.h1]),
            'match_keys': [_match_normalize(n) for n in (title, *names, *aliases)],
            'names': list(names), 'aliases': list(aliases)}


def verify_indexes(repo, package_indexes):
    """Compare native parsed entries while keeping the existing ZIP wire format."""
    from finesub.llm.knowledge.base import parse_index_text

    for category in ('common', 'streamer'):
        def signature(items):
            return sorted((i.key, i.entry_type or ('其他' if category == 'common' else ''),
                           sorted(i.native_names), sorted(i.aliases), i.intro.replace('|', '／'))
                          for i in items)
        if signature(repo.index_entries(category)) != signature(parse_index_text(package_indexes[category])):
            raise ValueError(f'{category} 团队包与原生索引不匹配，请核对名称、别名与类型')


def _check_parent(db_path, parent_rev, *, personal=False):
    # KnowledgeRepo.open can initialize a missing store and migrate old schemas.
    # Check the supplied copy read-only before either behaviour is possible.
    with closing(sqlite3.connect(db_path.resolve().as_uri() + '?mode=ro', uri=True)) as conn:
        if personal:
            conn.execute('PRAGMA trusted_schema=OFF')
            tables = {r[0] for r in conn.execute("SELECT name FROM sqlite_schema WHERE type='table'")}
            if (not {'meta', 'nodes', 'node_versions', 'revisions', 'membership_versions'} <= tables
                    or conn.execute("SELECT 1 FROM sqlite_schema WHERE type IN ('trigger','view') "
                                    "OR upper(sql) LIKE 'CREATE VIRTUAL TABLE%'").fetchone()):
                raise ValueError('个人知识库结构不完整或含有不支持的数据库对象')
        if (conn.execute("SELECT value FROM meta WHERE key='schema_version'").fetchone() != ('6',)
                or conn.execute('SELECT coalesce(max(rev),0) FROM revisions').fetchone() != (parent_rev,)
                or conn.execute('PRAGMA integrity_check').fetchone() != ('ok',)
                or conn.execute('PRAGMA foreign_key_check').fetchone()):
            raise ValueError('上一版原生知识库版本或完整性校验失败')


def _check_paths(repo, documents):
    paths = [s.payload['category'] + '/' + s.payload['surface'] + '.md' for s in repo.subjects()]
    if len(paths) != len(documents) or set(paths) != set(documents):
        raise ValueError('原生知识库与发布快照的条目不一致')


def _personal_delta(repo, documents, local_sources):
    from finesub.llm.knowledge.base import _match_normalize

    originals = {s.payload['category'] + '/' + s.payload['surface'] + '.md': s for s in repo.subjects()}
    if not local_sources.keys() <= originals.keys() or (originals.keys() - local_sources.keys()) & documents.keys():
        raise ValueError('个人知识库存在未能完整解析的同名条目，请先核对')
    # The ZIP parser skips hidden files and oversized rows. Missing paths
    # never imply deletion. Only fold parsed names matching a team title.
    targets = {(p.split('/')[0], _match_normalize(Path(p).stem)) for p in documents}
    folded = {}
    for path in local_sources.keys() - documents.keys():
        subject = originals[path]
        if (subject.payload['category'], _match_normalize(subject.payload['surface'])) in targets:
            folded[path] = {'content': repo.entry_text(subject.local_id), 'kind': subject.payload.get('entry_type')}
    # Each source path maps to whether the CLI marked it as purely personal.
    delta = {p: d for p, d in documents.items() if not local_sources.get(p)}
    expected = (originals.keys() - folded.keys()) | documents.keys()
    return delta, folded, expected


def stage(root, documents, proposals, compact_store=False, package_indexes=None, previous=None, parent_rev=None,
          local_sources=None):
    from finesub.llm.knowledge.base import _match_normalize, _parse_entry_for_index
    from finesub.text import t2s_converter
    from finesub.llm.knowledge.node.repo import KnowledgeRepo
    from finesub.llm.knowledge.node.schema import SCHEMA_VERSION
    from finesub.llm.knowledge.node.style_migrations import waiting
    if __package__:
        from .native_history import apply_documents
    else:
        from native_history import apply_documents

    if SCHEMA_VERSION != 6:
        raise ValueError('原生 schema 不匹配')
    if t2s_converter() is None:
        raise ValueError('需要安装 opencc-python-reimplemented 才能按原生规则检查繁简重名')
    owners = {}
    for path, item in documents.items():
        if path.startswith(('common/', 'streamer/')):
            title, _, names, aliases = _parse_entry_for_index(item['content'])
            for value in (title, *names, *aliases):
                token = _match_normalize(value)
                if token and owners.setdefault(token, path) != path:
                    raise ValueError(f'名称或别名冲突：{owners[token]} 与 {path}，请人工核对')
    if previous is None and local_sources is None:
        root.mkdir(exist_ok=False)
    else:
        _check_parent(root / 'knowledge.sqlite', parent_rev, personal=local_sources is not None)
    repo = KnowledgeRepo.open(root, auto_import=False)
    try:
        if local_sources is not None:
            delta, folded, expected = _personal_delta(repo, documents, local_sources)
            changes = apply_documents(repo, delta, previous=folded or None, allow_delete=bool(folded))
            _check_paths(repo, expected)
        else:
            if previous is not None:
                _check_paths(repo, previous)
            changes = apply_documents(repo, documents, previous=previous, allow_delete=previous is not None)
            _check_paths(repo, documents)
        migrations = sorted('style/' + s.payload['surface'] + '.md' for s in repo.subjects('style')
                            if waiting(repo, s.local_id))
        output = {'native_changes': changes}
        if proposals is not None:
            from finesub.llm.knowledge.node.proposals import parse_model_proposals

            ops = parse_model_proposals(proposals)
            allowed = ('append_lines', 'create_entry', 'retire_entry', 'set_intro')
            if not 1 <= len(ops) <= 200 or any(op.get('op') not in allowed or op.get('merged_into') for op in ops):
                raise ValueError('仅支持 1–200 条按名称定位的提案：' + '、'.join(allowed))

            def projections():
                return {s.payload['category'] + '/' + s.payload['surface'] + '.md':
                        (repo.entry_text(s.local_id), s.payload.get('entry_type', '')) for s in repo.subjects()}

            if any(not isinstance(o.get('entry'), str) or any(c in o['entry'] for c in '/\\\r\n')
                   for o in ops):
                raise ValueError('提案必须使用条目名称，不能使用文件路径')
            before = projections()
            apply_proposals(repo, ops)
            after = projections()
            output['preview'] = {p: after.get(p, (None, ''))[0] for p in sorted(before.keys() | after.keys())
                                 if before.get(p) != after.get(p)}
            output['kinds'] = {p: v[1] for p, v in after.items()}
        if package_indexes is not None:
            verify_indexes(repo, package_indexes)
            output['index_verification'] = 'native'
        repo.refresh_rendered()
        result = {'subjects': len(repo.subjects()), 'native_rev': repo.rev, 'normalization': 'opencc-t2s',
                  'style_migrations': migrations, **output}
    finally:
        KnowledgeRepo.forget(root)
    if compact_store:
        _compact_sqlite(root / 'knowledge.sqlite')
    return result


if __name__ == '__main__':
    sys.path.insert(0, sys.argv[1])
    # -I omits the trusted application directory as well as the working directory.
    sys.path.insert(0, str(Path(__file__).resolve().parent))
    try:
        payload = json.load(sys.stdin)
        if 'entries' in payload:
            from finesub.text import t2s_converter
            if t2s_converter() is None:
                raise ValueError('原生解析需要 opencc-python-reimplemented')
            report = {'projections': [project_entry(*entry) for entry in payload['entries']]}
        else:
            report = stage(Path(sys.argv[2]), **payload)
    except Exception as exc:
        report = {'error': f'{type(exc).__name__}: {exc}'}
    print(json.dumps(report, ensure_ascii=False))
