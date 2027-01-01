import MarkdownIt from "markdown-it";

// Only block tokens are needed for navigation. Match the preview's heading
// rules, including setext headings, without parsing inline markup on each edit.
const markdown = new MarkdownIt().disable("inline");

// FineSub generates guidance and previous values in HTML comments. Omit
// complete comments from the reading view only. Keep line numbers intact.
export function previewText(text: string) {
  const parts: string[] = [];
  let from = 0;
  for (;;) {
    const start = text.indexOf("<!--", from);
    if (start < 0) break;
    const end = text.indexOf("-->", start + 4);
    if (end < 0) break;
    parts.push(text.slice(from, start), text.slice(start, end).replace(/[^\r\n]/g, ""));
    from = end + 3;
  }
  return parts.length ? parts.join("") + text.slice(from) : text;
}

export function findSections(text: string): { title: string; offset: number; level: number }[] {
  const starts = [0];
  for (const end of text.matchAll(/\r\n?|\n/g)) starts.push(end.index + end[0].length);
  const tokens = markdown.parse(previewText(text), {});
  const sections = [];
  for (const [i, token] of tokens.entries()) {
    if (token.type !== "heading_open" || token.level !== 0 || !token.map) continue;
    const title = tokens[i + 1]?.content.trim();
    if (title) sections.push({ title, offset: starts[token.map[0]], level: Number(token.tag.slice(1)) });
  }
  return sections;
}

// Folding only ASCII keeps string lengths and textarea selection offsets
// identical even when the text contains characters such as İ or surrogate pairs.
function foldEnglish(text: string) {
  return text.replace(/[A-Z]/g, (letter) => letter.toLowerCase());
}

export function findMatches(text: string, query: string): number[] {
  if (!query) return [];
  const source = foldEnglish(text), target = foldEnglish(query);
  const hits = [];
  for (let i = source.indexOf(target); i !== -1; i = source.indexOf(target, i + target.length)) {
    hits.push(i);
  }
  return hits;
}

type Change = { oldStart: number; newStart: number; oldEnd: number; newEnd: number };

// Bounded Myers search. On each diagonal keep the path reaching furthest
// after the same number of edits. For wholesale rewrites, show one replacement
// instead of allocating a matrix proportional to the product of both lengths.
function changes(a: string[], b: string[]): Change[] {
  let start = 0, oldEnd = a.length, newEnd = b.length;
  while (start < oldEnd && start < newEnd && a[start] === b[start]) start++;
  while (oldEnd > start && newEnd > start && a[oldEnd - 1] === b[newEnd - 1]) {
    oldEnd--;
    newEnd--;
  }
  if (oldEnd === start && newEnd === start) return [];
  const paths = new Map<number, { x: number; y: number; edits: Change[] }>();
  paths.set(0, { x: start, y: start, edits: [] });
  const limit = 128;
  if (Math.abs(oldEnd - newEnd) <= limit && start < oldEnd && start < newEnd) {
    for (let distance = 1; distance <= limit; distance++) {
      for (let k = -distance; k <= distance; k += 2) {
        const drop = paths.get(k - 1), add = paths.get(k + 1);
        const insert = !drop || (!!add && drop.x < add.x);
        const prev = (insert ? add : drop)!;
        let x = prev.x + (insert ? 0 : 1), y = prev.y + (insert ? 1 : 0);
        const edit = { oldStart: prev.x, newStart: prev.y, oldEnd: x, newEnd: y };
        while (x < oldEnd && y < newEnd && a[x] === b[y]) {
          x++;
          y++;
        }
        const edits = prev.edits.concat(edit);
        if (x === oldEnd && y === newEnd) return edits;
        paths.set(k, { x, y, edits });
      }
    }
  }
  return [{ oldStart: start, newStart: start, oldEnd, newEnd }];
}

// Diff.vue renders one element per row. Keep the beginning and end visible
// when a large file is pasted over the old one.
function appendLines(out: string[], prefix: string, lines: string[], start: number, end: number) {
  for (let i = start; i < end; i++) {
    if (i === start + 200 && end - start > 400) {
      out.push(`@@ 已省略 ${end - start - 400} 行 @@`);
      i = end - 200;
    }
    const line = lines[i];
    // Diff.vue reserves +++ and --- for file headers.
    out.push(prefix + (line.startsWith(prefix + prefix) && prefix !== " " ? " " : "") + line);
  }
}

/** Unified diff with three context lines and 1-based positions in both texts. */
export function diffLines(before: string, after: string): string[] {
  if (before === after) return [];
  const a = before ? before.split(/\r\n?|\n/) : [];
  const b = after ? after.split(/\r\n?|\n/) : [];
  const edits = changes(a, b);
  const out: string[] = [];
  for (let i = 0; i < edits.length;) {
    const first = edits[i];
    let last = i;
    while (last + 1 < edits.length && edits[last + 1].oldStart - edits[last].oldEnd <= 6) last++;
    const final = edits[last];
    const leading = Math.min(3, first.oldStart, first.newStart);
    const trailing = Math.min(3, a.length - final.oldEnd, b.length - final.newEnd);
    let x = first.oldStart - leading;
    const y = first.newStart - leading;
    const countA = final.oldEnd + trailing - x, countB = final.newEnd + trailing - y;
    out.push(`@@ -${countA ? x + 1 : x},${countA} +${countB ? y + 1 : y},${countB} @@`);
    for (; i <= last; i++) {
      const edit = edits[i];
      appendLines(out, " ", a, x, edit.oldStart);
      appendLines(out, "-", a, edit.oldStart, edit.oldEnd);
      appendLines(out, "+", b, edit.newStart, edit.newEnd);
      x = edit.oldEnd;
    }
    appendLines(out, " ", a, x, x + trailing);
  }
  return out;
}
