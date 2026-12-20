import {
  decodeEntities,
  headingId,
  maxMarkdownBytes,
  plainText,
  type Block,
  type Heading,
  type Inline,
  type MarkdownDoc,
} from "./markdown.ts";

type Lines = { items: string[]; end: number };

export function parseMarkdown(source: string): MarkdownDoc {
  if (source.length > maxMarkdownBytes) {
    throw new Error(`markdown exceeds ${maxMarkdownBytes} bytes`);
  }
  const normalized = source.replace(/^\uFEFF/, "").replace(/\r\n/g, "\n").replace(/\r/g, "\n");
  const lines: Lines = { items: normalized.split("\n"), end: 0 };
  lines.end = lines.items.length;
  const headings: Heading[] = [];
  const used = new Map<string, number>();
  const blocks = parseBlocks(lines, 0, lines.end, headings, used);
  return { headings, blocks };
}

function parseBlocks(
  lines: Lines,
  start: number,
  end: number,
  headings: Heading[],
  used: Map<string, number>,
): Block[] {
  const blocks: Block[] = [];
  let i = start;
  while (i < end) {
    const line = lines.items[i] ?? "";
    if (line.trim() === "") {
      i += 1;
      continue;
    }
    const fence = matchFence(line);
    if (fence) {
      const code = readFence(lines, i, end, fence);
      blocks.push({ type: "code", lang: fence.lang, text: code.text });
      i = code.next;
      continue;
    }
    const heading = matchHeading(line);
    if (heading) {
      blocks.push(makeHeading(heading.level, parseInlines(heading.text), headings, used));
      i += 1;
      continue;
    }
    if (isThematicBreak(line)) {
      blocks.push({ type: "break" });
      i += 1;
      continue;
    }
    const next = lines.items[i + 1];
    if (next !== undefined && isTableStart(line, next)) {
      const table = readTable(lines, i, end);
      blocks.push(table.block);
      i = table.next;
      continue;
    }
    if (/^ {0,3}>/.test(line)) {
      const quote = readQuote(lines, i, end, headings, used);
      blocks.push(quote.block);
      i = quote.next;
      continue;
    }
    const item = matchListItem(line);
    if (item) {
      const list = readList(lines, i, end, item, headings, used);
      blocks.push(list.block);
      i = list.next;
      continue;
    }
    const paragraph = readParagraph(lines, i, end);
    blocks.push({ type: "paragraph", children: parseInlines(paragraph.text) });
    i = paragraph.next;
  }
  return blocks;
}

function makeHeading(level: number, children: Inline[], headings: Heading[], used: Map<string, number>): Block {
  const text = plainText(children);
  const id = headingId(text, used);
  headings.push({ level, id, text });
  return { type: "heading", level, id, children };
}

function matchHeading(line: string): { level: number; text: string } | null {
  const match = /^( {0,3})(#{1,6})[ \t]+(.*)$/.exec(line);
  if (!match) return null;
  const text = match[3].replace(/\s+#+\s*$/, "").trim();
  if (text === "") return null;
  return { level: match[2].length, text };
}

function matchFence(line: string): { char: string; length: number; lang: string } | null {
  const match = /^( {0,3})(`{3,}|~{3,})([^`]*)$/.exec(line);
  if (!match) return null;
  const marker = match[2];
  const lang = match[3].trim().split(/\s+/)[0] ?? "";
  return { char: marker[0], length: marker.length, lang };
}

function readFence(
  lines: Lines,
  start: number,
  end: number,
  fence: { char: string; length: number },
): { text: string; next: number } {
  const body: string[] = [];
  let i = start + 1;
  while (i < end) {
    const line = lines.items[i] ?? "";
    const close = /^( {0,3})(`{3,}|~{3,})[ \t]*$/.exec(line);
    if (close && close[2][0] === fence.char && close[2].length >= fence.length) {
      return { text: body.join("\n"), next: i + 1 };
    }
    body.push(line);
    i += 1;
  }
  throw new Error("unclosed code fence");
}

function isThematicBreak(line: string): boolean {
  return /^ {0,3}(?:(?:\*[ \t]*){3,}|(?:-[ \t]*){3,}|(?:_[ \t]*){3,})$/.test(line);
}

function splitRow(line: string): string[] {
  let raw = line.trim();
  if (raw.startsWith("|")) raw = raw.slice(1);
  if (raw.endsWith("|")) raw = raw.slice(0, -1);
  const cells: string[] = [];
  let current = "";
  let ticks = 0;
  for (let i = 0; i < raw.length; i += 1) {
    if (raw[i] === "`") {
      let j = i;
      while (j < raw.length && raw[j] === "`") j += 1;
      const run = j - i;
      if (ticks === 0) ticks = run;
      else if (run === ticks) ticks = 0;
      current += raw.slice(i, j);
      i = j - 1;
      continue;
    }
    if (raw[i] === "|" && ticks === 0) {
      cells.push(current.trim());
      current = "";
      continue;
    }
    current += raw[i];
  }
  cells.push(current.trim());
  return cells;
}

function isSeparator(line: string): boolean {
  if (!line.includes("|")) return false;
  const cells = splitRow(line);
  if (cells.length === 0) return false;
  return cells.every((cell) => /^:?-{3,}:?$/.test(cell.replace(/\s/g, "")));
}

function isTableStart(line: string, next: string): boolean {
  return line.includes("|") && isSeparator(next);
}

function readTable(lines: Lines, start: number, end: number): { block: Block; next: number } {
  const header = splitRow(lines.items[start] ?? "").map((cell) => parseInlines(cell));
  const rows: Inline[][][] = [];
  let i = start + 2;
  while (i < end) {
    const line = lines.items[i] ?? "";
    if (line.trim() === "" || !line.includes("|")) break;
    const cells = splitRow(line).map((cell) => parseInlines(cell));
    while (cells.length < header.length) cells.push([]);
    rows.push(cells.slice(0, header.length));
    i += 1;
  }
  return { block: { type: "table", header, rows }, next: i };
}

function readQuote(
  lines: Lines,
  start: number,
  end: number,
  headings: Heading[],
  used: Map<string, number>,
): { block: Block; next: number } {
  const inner: string[] = [];
  let i = start;
  while (i < end && /^ {0,3}>/.test(lines.items[i] ?? "")) {
    inner.push((lines.items[i] ?? "").replace(/^ {0,3}> ?/, ""));
    i += 1;
  }
  const nested: Lines = { items: inner, end: inner.length };
  return { block: { type: "quote", children: parseBlocks(nested, 0, inner.length, headings, used) }, next: i };
}

function matchListItem(line: string): { indent: number; ordered: boolean; start: number; contentIndent: number; content: string } | null {
  const match = /^( {0,3})([-*+]|\d{1,9}[.)]) {1,4}(.*)$/.exec(line);
  if (!match) return null;
  const marker = match[2];
  const ordered = /\d/.test(marker);
  const start = ordered ? Number.parseInt(marker, 10) : 1;
  if (!Number.isInteger(start)) return null;
  const indent = match[1].length;
  const contentIndent = indent + marker.length + (line.slice(indent + marker.length).match(/^ {1,4}/)?.[0].length ?? 1);
  return { indent, ordered, start, contentIndent, content: match[3] };
}

function readList(
  lines: Lines,
  start: number,
  end: number,
  first: NonNullable<ReturnType<typeof matchListItem>>,
  headings: Heading[],
  used: Map<string, number>,
): { block: Block; next: number } {
  const items: Block[][] = [];
  let startAt = first.start;
  let i = start;
  while (i < end) {
    let j = i;
    while (j < end && (lines.items[j] ?? "").trim() === "") j += 1;
    const matched = matchListItem(lines.items[j] ?? "");
    if (!matched || matched.indent !== first.indent || matched.ordered !== first.ordered) break;
    if (items.length === 0) startAt = matched.start;
    const itemLines = [matched.content];
    i = j + 1;
    while (i < end) {
      const line = lines.items[i] ?? "";
      if (line.trim() === "") {
        let k = i + 1;
        while (k < end && (lines.items[k] ?? "").trim() === "") k += 1;
        const upcoming = matchListItem(lines.items[k] ?? "");
        if (upcoming && upcoming.indent === first.indent && upcoming.ordered === first.ordered) break;
        if (k >= end) break;
        if (leadingSpaces(lines.items[k] ?? "") < matched.contentIndent && !upcoming) break;
        itemLines.push("");
        i += 1;
        continue;
      }
      if (leadingSpaces(line) < matched.contentIndent && matchListItem(line)) break;
      if (leadingSpaces(line) < matched.contentIndent) break;
      itemLines.push(line.slice(matched.contentIndent));
      i += 1;
    }
    const nested: Lines = { items: itemLines, end: itemLines.length };
    items.push(parseBlocks(nested, 0, itemLines.length, headings, used));
  }
  return { block: { type: "list", ordered: first.ordered, start: startAt, items }, next: i };
}

function leadingSpaces(line: string): number {
  return /^ */.exec(line)?.[0].length ?? 0;
}

function readParagraph(lines: Lines, start: number, end: number): { text: string; next: number } {
  const parts = [lines.items[start] ?? ""];
  let i = start + 1;
  while (i < end) {
    const line = lines.items[i] ?? "";
    if (endsParagraph(line, lines.items[i + 1])) break;
    parts.push(line);
    i += 1;
  }
  return { text: parts.join(" ").replace(/[ \t]+/g, " ").trim(), next: i };
}

function endsParagraph(line: string, next: string | undefined): boolean {
  if (line.trim() === "") return true;
  if (matchFence(line) || matchHeading(line) || isThematicBreak(line) || matchListItem(line)) return true;
  if (/^ {0,3}>/.test(line)) return true;
  if (next !== undefined && isTableStart(line, next)) return true;
  return false;
}

export function parseInlines(input: string): Inline[] {
  return readInlines(input, 0, input.length).nodes;
}

function readInlines(input: string, start: number, end: number): { nodes: Inline[]; end: number } {
  const nodes: Inline[] = [];
  let text = "";
  const flush = () => {
    if (text === "") return;
    nodes.push({ type: "text", text: decodeEntities(text) });
    text = "";
  };
  let i = start;
  while (i < end) {
    const ch = input[i] ?? "";
    if (ch === "\\" && i + 1 < end && /[\\`*_{}[\]()#+\-.!|]/.test(input[i + 1] ?? "")) {
      text += input[i + 1];
      i += 2;
      continue;
    }
    if (ch === "`") {
      const code = readCodeSpan(input, i, end);
      if (code) {
        flush();
        nodes.push({ type: "code", text: code.text });
        i = code.end;
        continue;
      }
    }
    if (ch === "!" && input[i + 1] === "[") {
      const link = readLink(input, i + 1, end);
      if (link) {
        flush();
        nodes.push({ type: "image", alt: plainText(link.children), href: link.href });
        i = link.end;
        continue;
      }
    }
    if (ch === "[") {
      const link = readLink(input, i, end);
      if (link) {
        flush();
        nodes.push({ type: "link", href: link.href, children: link.children });
        i = link.end;
        continue;
      }
    }
    if (ch === "<") {
      const auto = readAutolink(input, i, end);
      if (auto) {
        flush();
        nodes.push(auto.node);
        i = auto.end;
        continue;
      }
    }
    if (ch === "*" || ch === "_") {
      const emphasis = readEmphasis(input, i, end);
      if (emphasis) {
        flush();
        nodes.push(emphasis.node);
        i = emphasis.end;
        continue;
      }
    }
    text += ch;
    i += 1;
  }
  flush();
  return { nodes, end: i };
}

function readCodeSpan(input: string, start: number, end: number): { text: string; end: number } | null {
  let length = 0;
  while (start + length < end && input[start + length] === "`") length += 1;
  if (length === 0) return null;
  let i = start + length;
  while (i < end) {
    if (input[i] !== "`") {
      i += 1;
      continue;
    }
    let run = 0;
    while (i + run < end && input[i + run] === "`") run += 1;
    if (run === length) {
      let text = input.slice(start + length, i).replace(/\n/g, " ");
      if (text.startsWith(" ") && text.endsWith(" ") && text.trim() !== "") text = text.slice(1, -1);
      return { text, end: i + run };
    }
    i += run;
  }
  return null;
}

function readAutolink(input: string, start: number, end: number): { node: Inline; end: number } | null {
  const close = input.indexOf(">", start + 1);
  if (close < 0 || close >= end || close - start > 2000) return null;
  const body = input.slice(start + 1, close);
  if (!/^https?:\/\/[^\s<>]+$/i.test(body) && !/^mailto:[^\s<>]+$/i.test(body)) return null;
  return {
    node: { type: "link", href: body, children: [{ type: "text", text: body }] },
    end: close + 1,
  };
}

function readLink(
  input: string,
  start: number,
  end: number,
): { href: string; children: Inline[]; end: number } | null {
  if (input[start] !== "[") return null;
  const labelEnd = findClosingBracket(input, start + 1, end);
  if (labelEnd < 0 || input[labelEnd + 1] !== "(") return null;
  const dest = readDestination(input, labelEnd + 2, end);
  if (!dest) return null;
  return { href: dest.href, children: readInlines(input, start + 1, labelEnd).nodes, end: dest.end };
}

function findClosingBracket(input: string, start: number, end: number): number {
  let depth = 1;
  let i = start;
  while (i < end) {
    if (input[i] === "\\") {
      i += 2;
      continue;
    }
    if (input[i] === "`") {
      const code = readCodeSpan(input, i, end);
      if (code) {
        i = code.end;
        continue;
      }
    }
    if (input[i] === "[") depth += 1;
    else if (input[i] === "]") {
      depth -= 1;
      if (depth === 0) return i;
    }
    i += 1;
  }
  return -1;
}

function readDestination(input: string, start: number, end: number): { href: string; end: number } | null {
  let i = start;
  while (i < end && input[i] === " ") i += 1;
  if (i >= end) return null;
  if (input[i] === "<") {
    const close = input.indexOf(">", i + 1);
    if (close < 0 || close >= end) return null;
    const after = skipTitle(input, close + 1, end);
    if (after == null || input[after] !== ")") return null;
    return { href: input.slice(i + 1, close).trim(), end: after + 1 };
  }
  let j = i;
  let depth = 0;
  while (j < end) {
    const ch = input[j] ?? "";
    if (ch === "\\") {
      j += 2;
      continue;
    }
    if (ch === "(") {
      depth += 1;
      j += 1;
      continue;
    }
    if (ch === ")") {
      if (depth === 0) return { href: input.slice(i, j).trim(), end: j + 1 };
      depth -= 1;
      j += 1;
      continue;
    }
    if ((ch === " " || ch === "\n" || ch === "\t") && depth === 0) {
      const after = skipTitle(input, j, end);
      if (after == null || input[after] !== ")") return null;
      return { href: input.slice(i, j).trim(), end: after + 1 };
    }
    j += 1;
  }
  return null;
}

function skipTitle(input: string, start: number, end: number): number | null {
  let i = start;
  while (i < end && (input[i] === " " || input[i] === "\t")) i += 1;
  if (i >= end || input[i] === ")") return i;
  const quote = input[i];
  if (quote !== '"' && quote !== "'") return null;
  const close = input.indexOf(quote, i + 1);
  if (close < 0 || close >= end) return null;
  return close + 1;
}

function readEmphasis(input: string, start: number, end: number): { node: Inline; end: number } | null {
  const marker = input[start];
  if (marker !== "*" && marker !== "_") return null;
  let run = 0;
  while (start + run < end && input[start + run] === marker && run < 3) run += 1;
  if (run >= 3 && canOpen(input, start, marker)) {
    const close = findMarker(input, start + 3, end, marker, 3);
    if (close >= 0) {
      const children = readInlines(input, start + 3, close).nodes;
      return { node: { type: "strong", children: [{ type: "em", children }] }, end: close + 3 };
    }
  }
  if (run >= 2 && canOpen(input, start, marker)) {
    const close = findMarker(input, start + 2, end, marker, 2);
    if (close >= 0 && canClose(input, close, marker, 2)) {
      return { node: { type: "strong", children: readInlines(input, start + 2, close).nodes }, end: close + 2 };
    }
  }
  if (canOpen(input, start, marker)) {
    const close = findMarker(input, start + 1, end, marker, 1);
    if (close >= 0 && canClose(input, close, marker, 1)) {
      return { node: { type: "em", children: readInlines(input, start + 1, close).nodes }, end: close + 1 };
    }
  }
  return null;
}

function canOpen(input: string, index: number, marker: string): boolean {
  if (marker !== "_") return true;
  const before = index === 0 ? "" : (input[index - 1] ?? "");
  return before === "" || !/[\p{L}\p{N}]/u.test(before);
}

function canClose(input: string, index: number, marker: string, length: number): boolean {
  if (marker !== "_") return true;
  const after = input[index + length] ?? "";
  return after === "" || !/[\p{L}\p{N}]/u.test(after);
}

function findMarker(input: string, start: number, end: number, marker: string, length: number): number {
  let i = start;
  while (i < end) {
    if (input[i] === "\\") {
      i += 2;
      continue;
    }
    if (input[i] === "`") {
      const code = readCodeSpan(input, i, end);
      if (code) {
        i = code.end;
        continue;
      }
    }
    if (input[i] === marker) {
      let run = 0;
      while (i + run < end && input[i + run] === marker) run += 1;
      if (run === length && canClose(input, i, marker, length)) return i;
      i += run;
      continue;
    }
    i += 1;
  }
  return -1;
}
