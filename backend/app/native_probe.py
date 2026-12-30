"""Run in an isolated interpreter with one pre-checked, operator-installed engine."""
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


def stage(root, documents, proposals, compact_store=False):
    from finesub.llm.knowledge.base import _match_normalize, _parse_entry_for_index
    from finesub.text import t2s_converter
    from finesub.llm.knowledge.node.edit import edit_subject
    from finesub.llm.knowledge.node.importer import parse_entry_text
    from finesub.llm.knowledge.node.repo import KnowledgeRepo
    from finesub.llm.knowledge.node.schema import SCHEMA_VERSION
    from finesub.llm.knowledge.node.style_migrations import waiting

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
    root.mkdir(exist_ok=False)
    repo = KnowledgeRepo.open(root, auto_import=False)
    migrations = []
    try:
        for path, item in sorted(documents.items()):
            category, filename = path.split('/')
            content = item['content']
            parsed = parse_entry_text(Path(filename), content)
            if filename != parsed.h1 + '.md' or category not in ('common', 'streamer', 'style'):
                raise ValueError('条目标题或类别不符')
            if parsed.recategorized_reason:
                raise ValueError('原生重分类历史不能通过新建条目还原，请单独迁移')
            apply_proposals(repo, [{'op': 'create_entry', 'category': category, 'entry': parsed.h1,
                                    'entry_type': (item.get('kind') or '其他') if category == 'common' else '',
                                    'intro': parsed.intro, 'reason': '团队审核隔离校验'}])
            subject_id = repo.resolve_in(parsed.h1, category).subject_id
            for step in range(3):
                text = content if step < 2 else repo.entry_text(subject_id)
                subject = repo.store.node(subject_id)
                edit = edit_subject(repo, subject, text,
                                    refresh=False, on_invalid='reject')
                if edit.rejected or edit.staged:
                    raise ValueError(f'{path}：{edit.rejected or edit.staged}')
                if step and edit.changed:
                    raise ValueError(f'{path} 原生回读不一致')
            if category == 'style' and waiting(repo, subject_id):
                migrations.append(path)
        output = {}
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
    try:
        report = stage(Path(sys.argv[2]), **json.load(sys.stdin))
    except Exception as exc:
        report = {'error': f'{type(exc).__name__}: {exc}'}
    print(json.dumps(report, ensure_ascii=False))
