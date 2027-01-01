"""Keep validated FineSub push graphs separate from public revision metadata."""
import json

from fastapi import HTTPException
from sqlalchemy import JSON, ForeignKey, String, Text, UniqueConstraint, select
from sqlalchemy.orm import Mapped, defer, mapped_column

from . import compat, node_markdown
from .db import Base, Entry, Release, Revision, now, uid
from .push_native import project_bundles
from .share_receipts import ShareCorpus


FORMAT = 'FineSub Push'


class StructuredPush(Base):
    __tablename__ = 'structured_pushes'
    id: Mapped[str] = mapped_column(String(32), primary_key=True, default=uid)
    team_id: Mapped[str] = mapped_column(ForeignKey('teams.id'), index=True)
    author_id: Mapped[str] = mapped_column(ForeignKey('users.id'), index=True)
    revision_id: Mapped[str] = mapped_column(ForeignKey('revisions.id'), unique=True)
    base_release_id: Mapped[str | None] = mapped_column(ForeignKey('releases.id'), nullable=True)
    profile: Mapped[str] = mapped_column(String(40))
    path: Mapped[str] = mapped_column(String(500))
    source: Mapped[str] = mapped_column(Text, default='')
    idempotency_key: Mapped[str] = mapped_column(String(100))
    digest: Mapped[str] = mapped_column(String(64))
    stamp: Mapped[str] = mapped_column(String(64))
    bundle: Mapped[dict] = mapped_column(JSON, deferred=True)
    summary: Mapped[dict] = mapped_column(JSON)
    release_id: Mapped[str | None] = mapped_column(ForeignKey('releases.id'), nullable=True)
    receipt: Mapped[dict | None] = mapped_column(JSON, nullable=True)
    created_at: Mapped[str] = mapped_column(String(40), default=now, index=True)
    __table_args__ = (UniqueConstraint('team_id', 'author_id', 'idempotency_key'),)


def _unique_fields(pairs):
    record = dict(pairs)
    if len(record) != len(pairs):
        raise ValueError('结构化投稿含重复字段')
    return record


def read(upload, profile):
    if profile not in node_markdown.MODERN:
        raise ValueError('结构化投稿需要 FineSub 0.9.0 或 0.10.0 的团队知识库')
    compat.safe_path(upload.filename)
    raw = upload.file.read(compat.MAX_TOTAL + 1)
    if len(raw) > compat.MAX_TOTAL:
        raise ValueError('结构化投稿合计不能超过 30 MB')
    try:
        data = json.loads(raw.decode('utf-8-sig'), object_pairs_hook=_unique_fields)
    except (ValueError, RecursionError) as exc:
        raise ValueError('请使用有效的 UTF-8 结构化投稿文件，字段不能重复') from exc
    bundles = data if isinstance(data, list) else [data]
    if not 1 <= len(bundles) <= compat.MAX_FILES or not all(isinstance(b, dict) for b in bundles):
        raise ValueError('一次可提交 1–2000 个 FineSub 结构化条目')
    projected = project_bundles(bundles)
    if len(projected) != len(bundles) or len({p.casefold() for p in projected}) != len(bundles):
        raise ValueError('结构化投稿含重复词条')
    keys = set()
    for path, item in projected.items():
        if (compat.safe_path(path) != path or path.count('/') != 1
                or path.split('/')[0] not in node_markdown.CATEGORIES
                or not path.endswith('.md') or path.endswith('/index.md')):
            raise ValueError('结构化投稿包含无效的词条路径')
        bundle = item['bundle']
        key = bundle['idempotency_key']
        if key in keys:
            raise ValueError('同一个结构化投稿文件中不能重复使用提交标识')
        keys.add(key)
        item['summary'] = {'nodes': len(bundle['nodes']), 'items': len(bundle['items']),
                           'claims': len(bundle['claim_summaries']), 'links_count': len(bundle['links']),
                           'misheard_count': sum(i['field'] == 'misheard' for i in bundle['items'])}
    return projected


def review_summary(counts, bundle):
    """Expose non-Markdown additions without handles, claims or local identities.

    Use short display numbers so a name repeated in thousands of links does
    not multiply the response size. Only labels referenced by an addition
    need to be included.
    """
    nodes = {node['handle']: (i, node) for i, node in enumerate(bundle['nodes'], start=1)}
    sections = {m['child']: m['section'] for m in bundle['memberships']}
    labels = {}

    def number(handle):
        index, node = nodes[handle]
        if index not in labels:
            payload = node['payload']
            title = payload.get('surface') or payload.get('text')
            if node['kind'] == 'term' and payload.get('zh'):
                title = f"{title} | {payload['zh']}"
            labels[index] = ' · '.join(s for s in (sections.get(handle), payload.get('label'), title) if s)
        return index

    misheard = [{'node': number(i['node']), 'value': i['value']}
                for i in bundle['items'] if i['field'] == 'misheard']
    links = [{'source': number(link['source']), 'rel': link['rel'], 'target': number(link['target'])}
             for link in bundle['links']]
    return {**counts, 'misheard': misheard, 'links': links, 'labels': labels}


def review_summaries(db, team_id, revision_ids):
    """Only the original team's exact revision can represent a submitted graph."""
    if not revision_ids:
        return {}
    rows = db.execute(select(StructuredPush.revision_id, StructuredPush.summary)
                      .where(StructuredPush.team_id == team_id, StructuredPush.revision_id.in_(revision_ids)))
    summaries = {rid: {**counts, 'misheard': [], 'links': [], 'labels': {}} for rid, counts in rows}
    # The candidates endpoint is not paginated. Load only the graphs that
    # have extra fields to display, never all graphs in the review queue.
    extra = [rid for rid, s in summaries.items() if s.get('links_count') or s.get('misheard_count')]
    if extra:
        bundles = db.execute(select(StructuredPush.revision_id, StructuredPush.bundle)
                             .where(StructuredPush.team_id == team_id, StructuredPush.revision_id.in_(extra)))
        for rid, bundle in bundles:
            summaries[rid] = review_summary(summaries[rid], bundle)
    return summaries


def profile_blockers(db, team_id, profile, revision_ids):
    if not revision_ids:
        return {}
    mismatched = db.execute(select(StructuredPush.revision_id, StructuredPush.profile).where(
        StructuredPush.team_id == team_id, StructuredPush.revision_id.in_(revision_ids),
        StructuredPush.profile != profile))
    return {rid: f'结构化投稿需要 {required}，请恢复团队版本或按当前版本重新投稿' for rid, required in mismatched}


def existing(db, ws, user, projected):
    """A retried push may only resolve to its original, team-scoped submission."""
    incoming = {p['bundle']['idempotency_key']: p for p in projected.values()}
    rows = db.scalars(select(StructuredPush).options(defer(StructuredPush.receipt)).where(
        StructuredPush.team_id == ws.id, StructuredPush.author_id == user.id,
        StructuredPush.idempotency_key.in_(tuple(incoming))))
    found = {}
    for row in rows:
        if row.digest != incoming[row.idempotency_key]['digest'] or row.profile != ws.profile:
            raise HTTPException(409, '提交标识已用于其他内容或版本，请重新提取后提交')
        found[row.path] = row
    return found


def save(db, revision, item, projection):
    # Do not infer a previous revision's kind from a matching filename.
    revision.kind = projection['kind']
    record = StructuredPush(
        id=uid(), team_id=revision.team_id, author_id=revision.author_id, revision_id=revision.id,
        base_release_id=revision.origin['base'], profile=revision.origin['profile'],
        path=revision.path, source=revision.source, idempotency_key=projection['bundle']['idempotency_key'],
        digest=projection['digest'], stamp=item['stamp'], bundle=projection['bundle'], summary=projection['summary'])
    db.add(record)
    revision.origin = {**revision.origin, 'push_id': record.id, 'summary': record.summary}
    return record


def descriptor(row):
    return {'id': row.id, 'push_id': row.id, 'revision_id': row.revision_id, 'path': row.path,
            'team_id': row.team_id, 'user_id': row.author_id, 'profile': row.profile,
            'idempotency_key': row.idempotency_key,
            'digest': row.digest, 'bundle_digest': row.digest}


def _own(db, team_id, author_id):
    return (select(StructuredPush, Revision.status, Entry.current_revision, Release.status, ShareCorpus.corpus_id)
            .join(Revision, Revision.id == StructuredPush.revision_id)
            .join(Entry, Entry.id == Revision.entry_id)
            .outerjoin(Release, (Release.id == StructuredPush.release_id) & (Release.team_id == team_id)
                       & (Release.profile == StructuredPush.profile))
            .outerjoin(ShareCorpus, ShareCorpus.team_id == StructuredPush.team_id)
            .where(StructuredPush.team_id == team_id, StructuredPush.author_id == author_id,
                   Revision.team_id == team_id, Revision.author_id == author_id, Entry.team_id == team_id))


def _view(record, *, detail=False):
    row, status, head, release_status, corpus_id = record
    receipt = row.receipt or {}
    published = (release_status == 'ready' and status == 'approved' and bool(corpus_id)
                 and receipt.get('corpus_id') == corpus_id and receipt.get('team_id') == row.team_id
                 and receipt.get('release_id') == row.release_id and receipt.get('revision_id') == row.revision_id
                 and receipt.get('idempotency_key') == row.idempotency_key and receipt.get('digest') == row.digest
                 and receipt.get('status') == 'published' and bool(receipt.get('assigned')))
    result = {**descriptor(row), 'created_at': row.created_at, 'summary': row.summary,
              'release_id': row.release_id if published else None,
              'corpus_id': receipt['corpus_id'] if published else None,
              'status': 'published' if published else 'superseded' if head != row.revision_id else status}
    if detail:
        if not published:
            raise HTTPException(409, '这份投稿还没有正式发布的绑定回执')
        result['receipt'] = receipt
    return result


def list_receipts(db, team_id, author_id, page):
    query = _own(db, team_id, author_id).order_by(StructuredPush.created_at.desc(), StructuredPush.id.desc())
    rows = db.execute(query.offset((page - 1) * 100).limit(101)).all()
    return {'items': [_view(row) for row in rows[:100]], 'page': page, 'has_more': len(rows) > 100}


def get_receipt(db, team_id, author_id, push_id):
    row = db.execute(_own(db, team_id, author_id).where(StructuredPush.id == push_id)).one_or_none()
    if row is None:
        raise HTTPException(404, '投稿记录不存在')
    return _view(row, detail=True)
