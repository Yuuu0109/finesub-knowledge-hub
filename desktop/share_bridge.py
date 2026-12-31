"""Isolated native work. No networking, credentials or writable library paths."""
import json
from pathlib import Path

from nonoka_import import editor_library_id, load_engine, package_database, snapshot_database


def bind(root, info):
    from finesub.llm.knowledge.node.repo import KnowledgeRepo
    from share_mapping import apply_receipt

    snapshot_database(Path(info['source']), root)
    repo = KnowledgeRepo.open(root, auto_import=False)
    try:
        report = apply_receipt(repo, info['local'], info['receipt'], team_id=info['team'],
                               corpus_id=info['corpus'], source_id=editor_library_id(repo))
        if report['replayed']:
            return report
        info.update(subjects=len(repo.subjects()), teamName='已绑定投稿回执', teamSlug='bound')
        repo.refresh_rendered()
        rev = repo.rev
    finally:
        KnowledgeRepo.forget(root)
    package_database(root, info, rev)
    return report


def run(resources, info):
    root = load_engine(resources)
    if info['operation'] == 'push_list':
        from share_push import build
        result = build(root, Path(info['source']), Path('exchange.py'))
    else:
        result = bind(root, info)
    Path('result.json').write_text(json.dumps(result, ensure_ascii=False), encoding='utf-8')
