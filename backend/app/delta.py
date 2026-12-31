"""Compare human projections without treating renderer hints as new facts."""
from collections import Counter, defaultdict
import re

from . import node_markdown


def rows(content):
    section = '简介'
    result = []
    for number, line in node_markdown.clean_lines(content):
        if number == 1 and line.startswith('# '):
            continue
        if line.startswith('## '):
            section = line[3:].strip()
            continue
        body = re.sub(r'^\s*- ', '', line, count=1).strip()
        if not body or re.fullmatch(r'\[[^\[\]]+\]', body):
            continue
        if section == '元数据' and re.match(r'^最近更新日期\s*[:：]', body):
            continue
        result.append((section, body))
    return result


def key(section, body):
    label = re.match(r'^\[([^\[\]]+)\]', body)
    if label:
        return section, 'label', label[1]
    if body.count('|') >= 3:
        return section, 'term', body.split('|', 1)[0].strip()
    field = re.match(r'^([^:：]{1,24})[:：]', body)
    if field:
        return section, 'field', field[1]
    return section, 'intro' if section == '简介' else 'note', ''


def records(content, projection):
    if not projection or 'error' in projection:
        return [(key(section, body), body, body) for section, body in rows(content)]
    result = []
    intro = projection['intro']
    if intro:
        result.append((('简介', 'intro', ''), intro, intro))
    for row in projection['rows']:
        body = row['body']
        value = body
        if row['kind'] == 'term':
            # Only the four term columns allow separator padding. Spaces,
            # quotes and pipes inside ordinary examples are content.
            source, zh, _, desc = row['fields']
            value = (source, zh, frozenset(token for token, _ in row['aliases']), desc)
        result.append(((row['section'], row['kind'], row['key']), value, body))
    return result


def _unmatched(items, other):
    counts = Counter(value for value, _ in other)
    for value, body in items:
        if counts[value]:
            counts[value] -= 1
        else:
            yield body


def changes(before, after, category=None, projections=None):
    """Match stable labels, terms and exact notes first. Never infer a file deletion."""
    lookup = projections or {}
    old = records(before, lookup.get((category, before)))
    new = records(after, lookup.get((category, after)))
    if [r[:2] for r in old] == [r[:2] for r in new]:
        return []
    # Avoid returning thousands of very long fragments for pathological input.
    if len(old) + len(new) > 3000:
        return [{'section': '长文档', 'before': before, 'after': after, 'kind': 'document'}]
    groups = defaultdict(lambda: ([], []))
    for side, data in enumerate((old, new)):
        for identity, value, body in data:
            groups[identity][side].append((value, body))
    result = []
    for (section, kind, _), (left, right) in groups.items():
        if left == right:
            continue
        left, right = list(_unmatched(left, right)), list(_unmatched(right, left))
        if len(left) == len(right) == 1 and kind != 'note':
            result.append({'section': section, 'kind': kind, 'before': left[0], 'after': right[0]})
        else:
            result.extend({'section': section, 'kind': kind, 'before': v, 'after': ''} for v in left)
            result.extend({'section': section, 'kind': kind, 'before': '', 'after': v} for v in right)
    return result or [{'section': '排列顺序', 'before': before, 'after': after, 'kind': 'document'}]
