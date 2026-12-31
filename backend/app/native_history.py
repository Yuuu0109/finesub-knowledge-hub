"""Apply a reviewed document delta to a disposable copy of a FineSub store.

The caller owns the copy, refreshes rendered/ once and discards the whole copy
on failure. This module is also loaded directly by the isolated desktop host.
"""
from difflib import SequenceMatcher
from pathlib import Path
import re
from types import FunctionType


def _write(store, envelope, **options):
    from finesub.llm.knowledge.node.apply import apply_envelope

    envelope.task_id = 'knowledge-hub-merge'
    options.update(revision_kind='import', invalid_ops='rollback', note='合并知识库')
    result = apply_envelope(store, envelope, **options)
    if result.rolled_back or result.rejected_ops or result.conflicts or result.parked:
        raise ValueError(str(result.rollback_reason or result.rejected_ops or result.conflicts or result.parked))
    return result


def _read_only(store, envelope, **options):
    # edit_subject calls apply_envelope only when its diff is non-empty.
    raise ValueError('与原生知识库回读不一致')


def _with_writer(function, writer, **bindings):
    """Give the pinned engine isolated callbacks for this merge.

    FineSub 0.9/0.10 hard-code user (editor) or harness (proposal) evidence.
    Bind the final apply call and optional publication matcher in a private
    namespace. Never patch the shared engine globals.
    """
    bindings['apply_envelope'] = writer
    if not bindings.keys() <= set(function.__code__.co_names):
        raise ValueError('当前 FineSub 引擎不支持保留历史的合并')
    bound = FunctionType(function.__code__, dict(function.__globals__, **bindings),
                         function.__name__, function.__defaults__, function.__closure__)
    bound.__kwdefaults__ = function.__kwdefaults__
    return bound


def _subjects(repo):
    result = {}
    for node in repo.subjects():
        # This is the logical document key. The rendered filename can be a
        # local node ID when the H1 exceeds FineSub's filesystem byte limit.
        path = node.payload['category'] + '/' + node.payload['surface'] + '.md'
        if path in result:
            raise ValueError(f'{path} 对应多个原生条目')
        result[path] = node.local_id
    return result


def _name_owners(repo, rev):
    from finesub.llm.knowledge.base import _match_normalize
    from finesub.llm.knowledge.node.render import subject_aliases

    owners = {}
    for subject in repo.subjects(rev=rev):
        data = subject.payload
        namespace = 'style' if data['category'] == 'style' else 'matchable'
        for name in (data['surface'], *data.get('native_names', []),
                     *subject_aliases(repo.store, subject.local_id, rev)):
            if key := _match_normalize(name):
                owners.setdefault((namespace, key), set()).add(subject.local_id)
    return owners


def _document(path, item):
    from finesub.llm.knowledge.node.edit import _bare_line
    from finesub.llm.knowledge.node.importer import parse_entry_text, strip_comments
    from finesub.llm.knowledge.node.presets import preset_for_category
    from finesub.llm.knowledge.node.proposals import COMMON_ENTRY_TYPES

    category, _, filename = path.partition('/')
    content = item['content'].replace('\r\n', '\n')
    parsed = parse_entry_text(Path(filename), content)
    if (category not in ('common', 'streamer', 'style') or filename != parsed.h1 + '.md'
            or not parsed.h1 or any(c in filename for c in '/\\\r\n\0')):
        raise ValueError(f'{path} 条目标题或类别不符')
    if len({s.name for s in parsed.sections}) != len(parsed.sections):
        raise ValueError(f'{path} 章节重复')
    if parsed.recategorized_reason:
        raise ValueError(f'{path} 原生重分类历史需单独迁移')
    if not parsed.sections:
        # With no section_order the full preview uses the preset's empty
        # sections. Keep the exact same order on a subsequent editor pass.
        content += ''.join(f'\n## {s}\n' for s in preset_for_category(category).section_names())

    # The old profile spells aliases as a fact. Keep that line as-is, but
    # expose its index values to the editor's native alias-row delta as well.
    profile = [(n, _bare_line(raw)) for section in parsed.sections if section.name == '档案'
               for n, raw, _ in section.lines] if category != 'style' else []
    legacy = any(re.match(r'^(本名|别名|类型)\s*[:：]', line) for _, line in profile)
    if legacy and not any(line.startswith('[别名]') for _, line in profile):
        for n, line in profile:
            if re.match(r'^别名\s*[:：]', line):
                # The native parser numbers lines after removing its guidance.
                lines = strip_comments(Path(filename), content.split('\n'))
                lines.insert(n, '[别名] ' + re.split('[:：]', line, maxsplit=1)[1].strip())
                content = '\n'.join(lines)
                break
    kind = (item.get('kind') or '').strip() if category == 'common' else ''
    if kind and kind not in COMMON_ENTRY_TYPES and (not legacy or any(c in kind for c in '[]|\r\n')):
        raise ValueError(f'{path} 不支持的条目类型')
    return category, parsed, content, kind


def _private(node):
    return node.visibility != 'shareable' or node.payload.get('visibility') in ('local', 'local_only')


def _keep_private(repo, path, ident, content, protected):
    """Put filtered lines back into the editor input without exposing them to the model."""
    from finesub.llm.knowledge.node.importer import parse_entry_text
    from finesub.llm.knowledge.node.render import format_line, node_aliases

    store = repo.store
    if _private(store.node(ident)):
        raise ValueError(f'{path} 与基础库中的私有条目同名，请勾选「包含仅自己可见的内容」后核对')
    parsed = parse_entry_text(Path(path), content)
    sections = {s.name: [raw for _, raw, _ in s.lines] for s in parsed.sections}
    positions = {}
    for edge in store.children(ident):
        position = positions.get(edge.section, 0)
        positions[edge.section] = position + 1
        child = store.node(edge.child_id)
        if _private(child):
            line = format_line(child, aliases=node_aliases(store, child))
            sections.setdefault(edge.section, []).insert(position, '- ' + line)
            protected.append((path, edge, child, store.items_of(child.local_id)))
    lines = ['# ' + parsed.h1, parsed.intro]
    for section, body in sections.items():
        lines.extend(['', '## ' + section, *body])
    return '\n'.join(lines) + '\n'


def _publication_editor(store, ident):
    """Keep FineSub's move detection, but don't reassign hidden data by position."""
    from finesub.llm.knowledge.base import _match_normalize
    from finesub.llm.knowledge.node.edit import edit_subject
    from finesub.llm.knowledge.node.importer import split_label
    from finesub.llm.knowledge.node.render import format_line, node_aliases

    protected = {}
    for edge in store.children(ident):
        child = store.node(edge.child_id)
        if (store.links_from(edge.child_id) or store.links_to(edge.child_id)
                or any(i.field == 'misheard' for i in store.items_of(edge.child_id))):
            line = format_line(child, aliases=node_aliases(store, child)).strip()
            # A prose row can contain pipes without being a term. When two
            # identical projections have different kinds, split conservatively.
            protected[line] = child.kind == 'term' and protected.get(line, True)
    if not protected:
        return _with_writer(edit_subject, _write)

    def term_key(line):
        label, body = split_label(line)
        if body.count('|') >= 3:
            return label, _match_normalize(body.partition('|')[0])
        return None

    class PublishMatcher(SequenceMatcher):
        def get_opcodes(self):
            for tag, a, end_a, b, end_b in super().get_opcodes():
                if tag != 'replace':
                    yield tag, a, end_a, b, end_b
                    continue
                # FineSub pairs replacements by position. Split a changed
                # identity into deletion + insertion so its own editor can
                # recognize moves, unlink shared rows, and cascade retirement.
                while a < end_a and b < end_b:
                    old, new = self.a[a], self.b[b]
                    key = term_key(old) if protected.get(old) else None
                    if old in protected and not (key and key == term_key(new)):
                        yield 'delete', a, a + 1, b, b
                        yield 'insert', a + 1, a + 1, b, b + 1
                    else:
                        yield 'replace', a, a + 1, b, b + 1
                    a, b = a + 1, b + 1
                if a < end_a or b < end_b:
                    yield 'delete' if a < end_a else 'insert', a, end_a, b, end_b

    return _with_writer(edit_subject, _write, SequenceMatcher=PublishMatcher)


def _propose(repo, proposals, *, retiring=()):
    from finesub.llm.knowledge.node.envelope import Binding
    from finesub.llm.knowledge.node.proposals import apply_proposals

    if not proposals:
        return

    def apply(store, envelope, **options):
        # FineSub closes incoming memberships on retirement. Close outgoing
        # edges too, retiring a row only if it loses its last parent.
        children = {m.child_id for parent in retiring for m in store.children(parent)}
        for child in sorted(children):
            parents = store.parents(child)
            if all(m.parent_id in retiring for m in parents):
                handle = f'@k{len(envelope.handle_bindings) + 1}'
                envelope.handle_bindings.append(Binding(handle, 'node', child, store.node(child).valid_from_rev))
                envelope.ops.append({'op': 'retire', 'id': handle})
            else:
                for edge in parents:
                    if edge.parent_id in retiring:
                        handle = f'@m{len(envelope.handle_bindings) + 1}'
                        envelope.handle_bindings.append(Binding(handle, 'membership', edge.membership_id,
                                                                edge.valid_from_rev))
                        envelope.ops.append({'op': 'remove_membership', 'membership': handle})
        return _write(store, envelope, **options)

    report = _with_writer(apply_proposals, apply)(
        proposals, repo=repo, allow_categories=('common', 'streamer', 'style'),
        task_id='knowledge-hub-merge', knowledge_read_rev=repo.rev)
    if report.skipped or report.rolled_back or report.conflicts or report.parked:
        raise ValueError(str(report.skipped or report.rollback_reason or report.conflicts or report.parked))


def _set_kind(repo, subject, kind):
    from finesub.llm.knowledge.node.envelope import Binding, Envelope

    if kind and subject.payload.get('entry_type') != kind:
        # Entry type lives in the index, outside the Markdown edit surface.
        _write(repo.store, Envelope(
            task_id='knowledge-hub-merge', assignment_id='index', context_epoch=0,
            knowledge_read_rev=repo.rev,
            ops=[{'op': 'update', 'id': '@k1', 'set': {'payload.entry_type': kind}}],
            handle_bindings=[Binding('@k1', 'node', subject.local_id, subject.valid_from_rev)]))


def apply_documents(repo, documents, *, previous=None, allow_delete=False, preserve_private=False) -> dict:
    """Merge each supplied subject. Only an explicit previous-target delta retires subjects."""
    from finesub.llm.knowledge.node.edit import EditError, edit_subject
    from finesub.llm.knowledge.node.proposals import COMMON_ENTRY_TYPES
    from finesub.llm.knowledge.node.schema import SCHEMA_VERSION

    if SCHEMA_VERSION != 6:
        raise ValueError('原生知识库结构版本不匹配')
    edit = _with_writer(edit_subject, _write)
    check = _with_writer(edit_subject, _read_only)
    base_rev = repo.rev
    has_previous = previous is not None
    previous = previous or {}
    original = _subjects(repo)
    retiring = previous.keys() - documents.keys() if allow_delete else set()
    target = {path: _document(path, item) for path, item in sorted(documents.items())}
    protected = []
    if preserve_private and retiring:
        raise ValueError('仅合并公开内容时不能移除原有条目')
    untouched = {original[p] for p in original.keys() - target.keys() - retiring}
    for path, (category, parsed, content, kind) in target.items():
        if path in original:
            ident = original[path]
            if preserve_private:
                content = _keep_private(repo, path, ident, content, protected)
            # One native node can appear under multiple subjects. Editing a
            # selected line must not silently edit an unselected entry.
            if untouched:
                for edge in repo.store.children(ident):
                    for other in repo.store.parents(edge.child_id):
                        if other.parent_id in untouched:
                            protected.append((path, other, repo.store.node(edge.child_id),
                                              repo.store.items_of(edge.child_id)))
        if category == 'common' and has_previous and not kind:
            kind = '其他'
        target[path] = category, parsed, content, kind

    def verify(path, ident, content, kind):
        node = repo.store.node(ident)
        if not node or (kind and node.payload.get('entry_type') != kind):
            raise ValueError(f'{path} 原生条目或类型不一致')
        try:
            check(repo, node, content, refresh=False, on_invalid='reject')
        except (ValueError, EditError) as exc:
            raise ValueError(f'{path}：{exc}') from exc

    # Validate even the rows skipped below. A stale base must never become a
    # published snapshot just because the new Markdown happened to match it.
    retire = []
    for path, item in previous.items():
        if path not in original:
            raise ValueError(f'{path} 上版原生知识库缺少条目')
        category, parsed, content, kind = _document(path, item)
        verify(path, original[path], content, kind)
        if path in retiring:
            resolved = repo.resolve_in(parsed.h1, category)
            if not resolved or resolved.subject_id != original[path]:
                raise ValueError(f'{path} 无法唯一定位待移除的条目')
            retire.append(dict(op='retire_entry', category=category, entry=parsed.h1, reason='移除已确认删除的条目'))
    _propose(repo, retire, retiring={original[p] for p in retiring})
    create = []
    for path, (category, parsed, _, kind) in target.items():
        if path not in original:
            default = kind if kind in COMMON_ENTRY_TYPES else '其他'
            create.append(dict(op='create_entry', category=category, entry=parsed.h1,
                               intro=parsed.intro, entry_type=default if category == 'common' else '',
                               reason='合并新增条目'))
    _propose(repo, create)
    current = _subjects(repo)
    if current.keys() != (original.keys() - retiring) | documents.keys():
        raise ValueError('原生知识库条目与合并目标不一致')
    stats = dict(created=len(create), retired=len(retire), updated=0, unchanged=0)
    for path, (_, _, content, kind) in target.items():
        if documents[path] == previous.get(path):
            stats['unchanged'] += 1
            continue
        ident = current[path]
        before = repo.rev
        _set_kind(repo, repo.store.node(ident), kind)
        try:
            write = (_publication_editor(repo.store, ident)
                     if has_previous and allow_delete and path in original else edit)
            result = write(repo, repo.store.node(ident), content, refresh=False, on_invalid='reject')
        except (ValueError, EditError) as exc:
            raise ValueError(f'{path}：{exc}') from exc
        if result.rejected or result.staged:
            raise ValueError(f'{path}：{result.rejected or result.staged}')
        if path in original:
            stats['unchanged' if repo.rev == before else 'updated'] += 1
    # Check after all edits, since two entries may have a common child.
    for path, (_, _, content, kind) in target.items():
        ident = current[path]
        verify(path, ident, content, kind)
        verify(path, ident, repo.entry_text(ident), kind)
    for path, edge, child, items in protected:
        if (repo.store.node(child.local_id) != child or repo.store.items_of(child.local_id) != items
                or not any(m.membership_id == edge.membership_id and m.section == edge.section
                           for m in repo.store.parents(child.local_id))):
            raise ValueError(f'{path} 的合并会影响私有内容或未选择的条目，请保留基础库后单独核对')
    if repo.rev != base_rev:
        conflicts = {k: v for k, v in _name_owners(repo, repo.rev).items() if len(v) > 1}
        if conflicts:
            old = _name_owners(repo, base_rev)
            if any(not ids <= old.get(key, set()) for key, ids in conflicts.items()):
                raise ValueError('合并后名称或别名冲突，请核对同名条目')
    return stats
