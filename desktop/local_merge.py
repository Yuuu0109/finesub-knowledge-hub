"""Local-only bridge. All files under cwd belong to this one isolated request."""
from contextlib import closing
import json
from pathlib import Path
import sqlite3

from __main__ import extract_documents, finish_database, load_engine, package_database, snapshot_database


def _snapshot(root, info):
    source = Path(info['source'])
    result = extract_documents(root, source, info['includeLocal'])
    # FineSub can shorten long rendered file names to a node ID. The merge
    # key uses the logical name and still passes the Go and Python path checks.
    for doc in result['documents']:
        heading = doc['body'].partition('\n')[0]
        if heading.startswith('# '):
            doc['path'] = doc['path'].partition('/')[0] + '/' + heading[2:].strip() + '.md'
    db = root / 'knowledge.sqlite'
    finish_database(db)
    with closing(sqlite3.connect(db.as_uri() + '?mode=ro', uri=True)) as conn:
        result['history'] = {key: conn.execute('SELECT count(*) FROM ' + table).fetchone()[0]
                             for key, table in [('revisions', 'revisions'), ('events', 'events'),
                                                ('evidence', 'evidence'), ('acks', 'line_acks')]}
    return result


def _documents(docs):
    return {doc['path']: {'content': doc['body'], 'kind': doc['kind']} for doc in docs}


def _apply(root, info):
    from finesub.llm.knowledge.node.repo import KnowledgeRepo
    from app.native_history import apply_documents
    from app.native_learning import retain_learning

    if info['hasBase']:
        snapshot_database(Path.cwd() / 'base.sqlite', root)
    previous = _documents(info['previous'])
    documents = _documents(info['documents'])
    if not previous.keys() <= documents.keys():
        raise ValueError('基础库中的词条不能在合并时移除或改名')
    # The frozen database is the source of truth, including its hidden records.
    # Only project the changes through the editor. Old unchanged entries may
    # use a historical syntax that the current editor no longer accepts.
    delta = {path: doc for path, doc in documents.items() if doc != previous.get(path)}
    learning = dict(events=0, evidence=0, skipped=0, archived=0, duplicates=0)
    repo = KnowledgeRepo.open(root, auto_import=False)
    try:
        apply_documents(repo, delta, preserve_private=info['hasBase'] and not info['includeLocal'])
        if info['includeLocal']:
            for index in range(info['sources']):
                counts = retain_learning(repo, Path.cwd() / str(index),
                                         archive_dir=Path.cwd() / 'archives',
                                         source_key=info['sourceLabels'][index])
                for key in learning:
                    learning[key] += counts[key]
        info['subjects'] = len(repo.subjects())
        if info['subjects'] > 2000 or info['subjects'] < len(documents):
            raise ValueError('原生知识库条目数不符合预期')
        repo.refresh_rendered()
        rev = repo.rev
    finally:
        KnowledgeRepo.forget(root)
    package_database(root, info, rev)
    return learning


def run(resources, info):
    root = load_engine(resources)
    if info['operation'] == 'merge_snapshot':
        result = _snapshot(root, info)
    elif info['operation'] == 'merge_plan':
        from app.local_fusion import bind_local_engine, plan
        bind_local_engine()
        result = plan(info['base'], info['incoming'], info.get('proposals'))
    else:
        result = _apply(root, info)
    Path('result.json').write_text(json.dumps(result, ensure_ascii=False), encoding='utf-8')
