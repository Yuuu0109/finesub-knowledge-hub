"""Private, per-merge provenance. Never put this folder in a Nonoka or team package."""
from collections import Counter
from contextlib import contextmanager
import hashlib
import json
import os
from pathlib import Path
import shutil
import tempfile


FORMAT = 'finesub-learning-archive-1'
IDS = {'events': 'event_id', 'evidence': 'evidence_id', 'line_acks': 'ack_id',
       'candidate_decisions': 'decision_id'}


def _sha256(path):
    digest = hashlib.sha256()
    with path.open('rb') as data:
        for block in iter(lambda: data.read(1024 * 1024), b''):
            digest.update(block)
    return digest.hexdigest()


def _linked(path):
    return path.is_symlink() or getattr(path, 'is_junction', lambda: False)()


def _private_file(path):
    return open(path, 'xb', opener=lambda name, flags: os.open(name, flags, 0o600))


def _json(row):
    return (json.dumps(row, ensure_ascii=False, separators=(',', ':')) + '\n').encode('utf-8')


def verify_archive(folder):
    """Check both files against the manifest and the directory's snapshot ID."""
    folder = Path(folder)
    names = {'knowledge.sqlite', 'records.jsonl', 'manifest.json'}
    if (_linked(folder) or {p.name for p in folder.iterdir()} != names or
            any(_linked(folder / name) or not (folder / name).is_file() for name in names)):
        raise ValueError('学习记录归档目录异常')
    meta = json.loads((folder / 'manifest.json').read_text(encoding='utf-8'))
    files = {name: _sha256(folder / name) for name in names - {'manifest.json'}}
    if (not isinstance(meta, dict) or meta.get('format') != FORMAT or meta.get('files') != files or
            meta.get('archiveId') != folder.name or files['knowledge.sqlite'] != folder.name):
        raise ValueError('学习记录归档校验失败')
    index = _Ledger({}, {})
    index.archive_id = folder.name
    with (folder / 'records.jsonl').open(encoding='utf-8') as rows:
        for line in rows:
            record = json.loads(line)
            if (not isinstance(record, dict) or record.get('kind') not in IDS or
                    record.get('status') not in ('copied', 'archived', 'duplicate') or
                    not isinstance(record.get('reason'), str)):
                raise ValueError('学习记录归档明细异常')
            index.tables[record['kind']][record['status']] += 1
            index.reasons[record['reason']] += 1
    if (meta.get('tables') != index.tables or meta.get('counts') != index.counts() or
            meta.get('reasons') != dict(index.reasons)):
        raise ValueError('学习记录归档统计校验失败')
    return meta


class _Ledger:
    def __init__(self, nodes, items, stream=None):
        self.nodes = nodes
        self.items = items
        self.stream = stream
        self.tables = {k: dict(copied=0, archived=0, duplicate=0) for k in IDS}
        self.reasons = Counter()
        self.archive_id = None

    def record(self, kind, row, reason, *, status='archived', target_id=None, target_field=None):
        self.tables[kind][status] += 1
        if self.stream is None:
            return
        self.reasons[reason] += 1
        entry = dict(kind=kind, sourceId=row[IDS[kind]], targetId=target_id, status=status, reason=reason)
        # Private source text, original credentials and raw evidence remain
        # solely in the snapshot. The index needs only IDs to find each row.
        for source, target in (('subject_id', 'SubjectId'), ('node_id', 'NodeId')):
            if source in row.keys() and row[source]:
                pair = self.nodes.get(row[source])
                entry['source' + target] = row[source]
                entry['target' + target] = pair[1].ident if pair else None
        item = row['item_id'] if kind == 'events' else None
        if kind == 'evidence':
            entry.update(field=row['field_path'], targetField=target_field)
            if row['field_path'].startswith('items/'):
                item = row['field_path'][6:]
        if item:
            pair = self.items.get(item)
            entry.update(sourceItemId=item, targetItemId=pair[1]['item_id'] if pair else None)
        if 'rev' in row.keys():
            entry['sourceRevision'] = row['rev']
        if 'task_id' in row.keys() and row['task_id']:
            entry['taskId'] = row['task_id']
        self.stream.write(_json(entry))

    def counts(self):
        tables = self.tables
        skipped = sum(tables[k]['archived'] + tables[k]['duplicate'] for k in ('events', 'evidence'))
        result = dict(events=tables['events']['copied'], evidence=tables['evidence']['copied'], skipped=skipped)
        if self.stream is not None or self.archive_id:
            result.update(archived=sum(t['archived'] for t in tables.values()),
                          duplicates=sum(t['duplicate'] for t in tables.values()))
        return result


@contextmanager
def learning_records(path, source, repo, nodes, items, archive_dir, source_key):
    """Publish the complete frozen input and its index together, before the savepoint closes."""
    if archive_dir is None:
        yield _Ledger(nodes, items)
        return
    root = Path(archive_dir).absolute()
    if (_linked(root) or _linked(path) or
            any(root.resolve().is_relative_to(p.resolve()) for p in (path.parent, repo.root))):
        raise ValueError('学习记录归档需要独立目录')
    # Only closed, checkpointed copies may be archived by file content.
    for suffix in ('-wal', '-journal'):
        sidecar = Path(str(path) + suffix)
        if sidecar.exists() and sidecar.stat().st_size:
            raise ValueError('来源快照仍有未合并日志，请重新提取')
    root.mkdir(mode=0o700, parents=True, exist_ok=True)
    identity = _sha256(path)
    folder = root / identity
    if folder.exists() or _linked(folder):
        verify_archive(folder)
        # The caller owns one archive root per merge. Repeated identical
        # inputs must not double-count either imported or quarantined rows.
        ledger = _Ledger(nodes, items)
        ledger.archive_id = identity
        yield ledger
        return
    with tempfile.TemporaryDirectory(prefix='.pending-', dir=root) as tmp:
        stage = Path(tmp)
        with path.open('rb') as src, _private_file(stage / 'knowledge.sqlite') as output:
            shutil.copyfileobj(src, output)
        with _private_file(stage / 'records.jsonl') as stream:
            ledger = _Ledger(nodes, items, stream)
            yield ledger
            for row in source.execute('SELECT ack_id, node_id, rev FROM line_acks'):
                ledger.record('line_acks', row, '个人认可仅保留在来源库')
            for row in source.execute('SELECT decision_id, task_id FROM candidate_decisions'):
                ledger.record('candidate_decisions', row, '候选处理记录仅保留在来源库')
        files = {name: _sha256(stage / name) for name in ('knowledge.sqlite', 'records.jsonl')}
        if files['knowledge.sqlite'] != identity or _sha256(path) != identity:
            raise ValueError('来源快照已变化，请重新提取')
        meta = dict(format=FORMAT, archiveId=identity, sourceKey=identity if source_key is None else str(source_key),
                    sourceRevision=source.execute('SELECT coalesce(max(rev), 0) FROM revisions').fetchone()[0],
                    targetRevision=repo.rev, files=files, counts=ledger.counts(),
                    reasons=dict(ledger.reasons), tables=ledger.tables)
        with _private_file(stage / 'manifest.json') as output:
            output.write(_json(meta))
        stage.rename(folder)
        ledger.archive_id = identity
