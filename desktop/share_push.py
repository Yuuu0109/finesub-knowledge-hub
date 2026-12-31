"""Freeze official FineSub push bundles in the isolated Nonoka worker.

Only packages[].bundle may be uploaded. The corresponding local record is
kept on this machine to match a later receipt to the exact submitted values.
"""
import hashlib
from pathlib import Path
import re
from types import ModuleType

from nonoka_import import ShareableStore, editor_library_id, snapshot_database


# caca2331/finesub 0.10.0 d76cf0f2, src/finesub/llm/knowledge/share/exchange.py.
# Nonoka 0.9 includes the compatible node modules but omits the share package.
EXCHANGE_DIGEST = '95b10faf5bc7fad796a77a3f0a3065a9dab437708cfe172e3ae03ead1989aa24'
LOCAL_PATH = re.compile(r'(?i)(?:file:/{2}|(?<![a-z])[a-z]:[\\/]|\\\\|(?:^|\s)/(?:home|Users|etc|tmp|var|root)/)')
PUBLIC_FIELDS = {
    'subject': ('surface', 'intro', 'category', 'entry_type', 'updated_date', 'section_order',
                'native_names', 'reading'),
    'term': ('surface', 'zh', 'desc', 'label'),
    'note': ('text', 'label'),
}


def _exchange(path):
    code = Path(path).read_bytes().replace(b'\r\n', b'\n')
    if hashlib.sha256(code).hexdigest() != EXCHANGE_DIGEST:
        raise ValueError('FineSub 官方投稿模块校验失败，请检查客户端版本')
    # Execute the verified bytes, without re-opening the path, loading an
    # adjacent .pyc, or adding the supplied directory to the import search.
    module = ModuleType('finesub.llm.knowledge.share.exchange')
    module.__package__ = 'finesub.llm.knowledge.share'
    exec(compile(code, 'finesub/llm/knowledge/share/exchange.py', 'exec'), module.__dict__)
    return module


def _current_summaries(exchange, wire):
    """Keep only aggregate counts about the exact public values being sent."""
    current = {(c['node'], c['field_path'], c['value_hash']) for c in exchange.bundle_claims(wire)}
    for node in wire['nodes']:
        for key, value in node['payload'].items():
            if isinstance(value, str) and value:
                current.add((node['handle'], 'payload.' + key, exchange.digest(value)))
    return [{**claim, 'evidence_kinds': [], 'source_refs': []}
            for claim in wire['claim_summaries']
            if (claim['node'], claim['field_path'], claim['value_hash']) in current]


def _check_public_text(wire):
    # Catch paths embedded in otherwise public prose before a byte leaves
    # this computer. The service independently validates the same boundary.
    values = [row['value'] for row in wire['items']] + [row['section'] for row in wire['memberships']]
    for node in wire['nodes']:
        for value in node['payload'].values():
            values.extend(value if isinstance(value, list) else [value])
    for value in values:
        if (not isinstance(value, str) or LOCAL_PATH.search(value) or '<!--' in value or '-->' in value
                or '\n' in value or '\r' in value or len(value.splitlines()) > 1):
            raise ValueError('投稿内容中不能包含本机路径、注释或多行字段')


def _public_bundle(exchange, raw, store, subject):
    from finesub.llm.knowledge.base import _parse_entry_for_index
    from finesub.llm.knowledge.node.edit import _derived_reading
    from finesub.llm.knowledge.node.render import render_subject

    wire = exchange.strip_local_maps(raw)
    handles = raw['handle_map']
    # FineSub allows references into another canonical corpus. The hub only
    # accepts references inside this one subject, even after a prior receipt.
    wire['memberships'] = [m for m in wire['memberships'] if m['child'] in handles]
    wire['links'] = [link for link in wire['links'] if link['target'] in handles]
    for membership in wire['memberships']:
        membership['canonical_membership_id'] = None
    for item in wire['items']:
        item['canonical_item_id'] = None
    sections = {m['section'] for m in wire['memberships']}
    if any(i['field'] == 'aliases' and handles[i['node']] == subject.local_id for i in wire['items']):
        sections.add('档案')
    # Index caches can include private profile rows or old index-only names.
    # Derive the two fields from the same public projection the server checks.
    public_text = render_subject(store, subject.local_id, mode='human', preview='partial')
    for node in wire['nodes']:
        node['canonical_id'] = None
        payload = node['payload']
        node['payload'] = {k: payload[k] for k in PUBLIC_FIELDS[node['kind']] if k in payload}
        if node['kind'] == 'subject':
            head = node['payload']
            # FineSub hashes the exact payload for sync. Do not materialize
            # absent empty fields, but always replace existing cache values.
            if 'section_order' in head:
                head['section_order'] = [s for s in head['section_order'] if s in sections]
            names = list(_parse_entry_for_index(public_text)[2])
            reading = _derived_reading(public_text)
            if names or 'native_names' in head:
                head['native_names'] = names
            if reading or 'reading' in head:
                head['reading'] = reading
    wire['claim_summaries'] = _current_summaries(exchange, wire)
    wire = exchange.sanitize_bundle(wire)
    errors = exchange.validate_bundle(wire)
    if errors:
        raise ValueError('FineSub 投稿校验失败：' + errors[0])
    _check_public_text(wire)
    return wire


def _record(exchange, repo, source_id, raw, wire):
    from finesub.llm.knowledge.node.model import digest

    # Hash original local values, before sanitizing or hiding any fields, so
    # the receipt can retain the submitted baseline even if edited during review.
    values = {handle: digest(repo.store.node(ident).payload)
              for handle, ident in raw['handle_map'].items()}
    item_values = {item.item_id: item.value for ident in raw['handle_map'].values()
                   for item in repo.store.items_of(ident)}
    values.update({handle: digest(item_values[ident]) for handle, ident in raw['item_handle_map'].items()})
    return {
        'source_id': source_id, 'base_rev': repo.rev, 'handle_map': raw['handle_map'],
        'item_handle_map': raw['item_handle_map'], 'value_hashes': values,
        'item_owners': {item['handle']: item['node'] for item in wire['items']},
        'bundle_digest': exchange.bundle_content_digest(wire),
        'idempotency_key': wire['idempotency_key'],
    }


def build(root, source, exchange_path):
    """Snapshot the selected SQLite file without ever opening it in FineSub."""
    from finesub.llm.knowledge.node.model import LEGACY_KINDS
    from finesub.llm.knowledge.node.proposals import COMMON_ENTRY_TYPES
    from finesub.llm.knowledge.node.repo import KnowledgeRepo

    exchange = _exchange(exchange_path)
    snapshot_database(Path(source).resolve(), root)
    repo = KnowledgeRepo.open(root, auto_import=False)
    try:
        public = ShareableStore(repo.store)
        source_id = editor_library_id(repo)
        result = {'source_id': source_id, 'base_rev': repo.rev, 'packages': [],
                  'skipped_subjects': 0, 'skipped_nodes': 0, 'skipped_legacy': 0}
        for subject in repo.subjects():
            if public.node(subject.local_id) is None:
                result['skipped_subjects'] += 1
                continue
            raw = exchange.build_push_bundle(public, [subject.local_id], rev=repo.rev)
            kind = subject.payload.get('entry_type')
            if (any(n['kind'] in LEGACY_KINDS for n in raw['nodes'])
                    or (subject.payload['category'] == 'common' and kind and kind not in COMMON_ENTRY_TYPES)):
                result['skipped_legacy'] += 1
                continue
            if sum(n['kind'] == 'subject' for n in raw['nodes']) != 1:
                raise ValueError('原生投稿包需要且只能包含一个词条')
            wire = _public_bundle(exchange, raw, public, subject)
            result['packages'].append({
                'title': subject.payload['surface'], 'category': subject.payload['category'],
                'bundle': wire, 'local': _record(exchange, repo, source_id, raw, wire),
            })
        result['skipped_nodes'] = len(public.skipped)
        return result
    finally:
        KnowledgeRepo.forget(root)
