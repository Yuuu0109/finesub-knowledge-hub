"""Compare human projections without treating renderer hints as new facts."""
from collections import defaultdict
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


def changes(before, after):
    """Match stable labels, terms and exact notes first. Never infer a file deletion."""
    old, new = rows(before), rows(after)
    if old == new:
        return []
    # Avoid returning thousands of very long fragments for pathological input.
    if len(old) + len(new) > 3000:
        return [{'section': '长文档', 'before': before, 'after': after, 'kind': 'document'}]
    groups = defaultdict(lambda: ([], []))
    for side, data in enumerate((old, new)):
        for section, body in data:
            groups[key(section, body)][side].append(body)
    result = []
    for (section, kind, _), (left, right) in groups.items():
        if left == right:
            continue
        for value in left.copy():
            if value in right:
                left.remove(value)
                right.remove(value)
        if len(left) == len(right) == 1 and kind != 'note':
            result.append({'section': section, 'kind': kind, 'before': left[0], 'after': right[0]})
        else:
            result.extend({'section': section, 'kind': kind, 'before': v, 'after': ''} for v in left)
            result.extend({'section': section, 'kind': kind, 'before': '', 'after': v} for v in right)
    return result or [{'section': '排列顺序', 'before': before, 'after': after, 'kind': 'document'}]
