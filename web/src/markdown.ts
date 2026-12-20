// Parsed docs are an AST. The renderer maps these nodes onto elements it
// creates itself. A byte cap bounds every walk over a source file.

export const maxMarkdownBytes = 512 * 1024;

export const repository = "https://github.com/lhjnilsson/foreverbull";
export const blobRoot = `${repository}/blob/main/`;

export type Heading = { level: number; id: string; text: string };

export type Inline =
  | { type: "text"; text: string }
  | { type: "code"; text: string }
  | { type: "strong"; children: Inline[] }
  | { type: "em"; children: Inline[] }
  | { type: "link"; href: string; children: Inline[] }
  | { type: "image"; alt: string; href: string };

export type Block =
  | { type: "heading"; level: number; id: string; children: Inline[] }
  | { type: "paragraph"; children: Inline[] }
  | { type: "code"; lang: string; text: string }
  | { type: "list"; ordered: boolean; start: number; items: Block[][] }
  | { type: "quote"; children: Block[] }
  | { type: "table"; header: Inline[][]; rows: Inline[][][] }
  | { type: "break" };

export type MarkdownDoc = { headings: Heading[]; blocks: Block[] };

const namedEntities: Record<string, string> = {
  amp: "&",
  lt: "<",
  gt: ">",
  quot: '"',
  apos: "'",
  nbsp: "\u00a0",
  mdash: "\u2014",
  ndash: "\u2013",
  hellip: "\u2026",
  colon: ":",
  lsquo: "\u2018",
  rsquo: "\u2019",
  ldquo: "\u201c",
  rdquo: "\u201d",
};

export function decodeEntities(value: string): string {
  return value.replace(/&(#x[0-9a-fA-F]+|#\d+|[a-zA-Z]+);/g, (all, body: string) => {
    if (body.startsWith("#")) {
      const hex = body[1] === "x" || body[1] === "X";
      const cp = hex ? Number.parseInt(body.slice(2), 16) : Number.parseInt(body.slice(1), 10);
      if (!Number.isInteger(cp) || cp <= 0 || cp > 0x10ffff || (cp >= 0xd800 && cp <= 0xdfff)) return all;
      return String.fromCodePoint(cp);
    }
    return namedEntities[body] ?? all;
  });
}

export function plainText(nodes: Inline[]): string {
  let text = "";
  for (const node of nodes) {
    switch (node.type) {
      case "text":
      case "code":
        text += node.text;
        break;
      case "image":
        text += node.alt;
        break;
      case "strong":
      case "em":
      case "link":
        text += plainText(node.children);
        break;
      default: {
        const unreachable: never = node;
        return unreachable;
      }
    }
  }
  return text;
}

export function headingId(text: string, used: Map<string, number>): string {
  const slug = text
    .toLowerCase()
    .replace(/[\uFE0E\uFE0F]/g, "")
    .replace(/\p{Extended_Pictographic}/gu, "")
    .replace(/[^\p{L}\p{N}\p{Pc} -]/gu, "")
    .trim()
    .replace(/ /g, "-");
  const base = slug === "" ? "section" : slug;
  const seen = used.get(base) ?? 0;
  used.set(base, seen + 1);
  return seen === 0 ? base : `${base}-${seen}`;
}

export function briefText(text: string, max = 160): string {
  const flat = text.replace(/\s+/g, " ").trim();
  if (flat.length <= max) return flat;
  const slice = flat.slice(0, max);
  const space = slice.lastIndexOf(" ");
  const base = (space >= 100 ? slice.slice(0, space) : slice).trimEnd();
  return `${base}…`;
}

// Allow only http(s), mailto, in-page hashes, and /docs routes.
// javascript:, data:, vbscript:, and obfuscated lookalikes are dropped.
export function safeHref(raw: string): string | null {
  if (raw.length === 0 || raw.length > 2000) return null;
  const decoded = decodeEntities(raw).trim();
  if (decoded.length === 0 || decoded.length > 2000) return null;
  const compact = decoded.replace(/[\u0000-\u0020\u007F\u200B-\u200D\uFEFF]+/g, "").toLowerCase();
  if (compact.startsWith("javascript:") || compact.startsWith("data:") || compact.startsWith("vbscript:")) {
    return null;
  }
  if (decoded.startsWith("#")) {
    if (/^#[^\s<>"'\\]*$/.test(decoded)) return decoded;
    return null;
  }
  if (/^\/docs(?:\/[a-z0-9-]+)?(?:#[^\s<>"'\\]*)?$/.test(decoded)) return decoded;
  if (decoded.startsWith("/") || decoded.startsWith(".") || decoded.startsWith("#")) return null;
  let url: URL;
  try {
    url = new URL(decoded);
  } catch {
    return null;
  }
  const protocol = url.protocol.toLowerCase();
  if (protocol !== "http:" && protocol !== "https:" && protocol !== "mailto:") return null;
  return url.href;
}

function hasScheme(href: string): boolean {
  return /^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(href);
}

function splitSuffix(href: string): { path: string; suffix: string } | null {
  const cut = href.search(/[?#]/);
  const pathPart = cut === -1 ? href : href.slice(0, cut);
  const suffix = cut === -1 ? "" : href.slice(cut);
  if (suffix !== "" && !/^[?#][^<>"'\\\s]*$/.test(suffix)) return null;
  return { path: pathPart, suffix };
}

function resolveRepoPath(fromFile: string, hrefPath: string): string | null {
  if (hrefPath.includes("\\") || hrefPath.includes(":") || hrefPath.includes("%") || hrefPath.includes("&")) {
    return null;
  }
  let decoded = hrefPath;
  try {
    decoded = decodeURIComponent(hrefPath);
  } catch {
    return null;
  }
  if (decoded.includes("\\") || decoded.includes("\0")) return null;
  const base = fromFile.split("/").slice(0, -1);
  const stack = decoded.startsWith("/") ? [] : [...base];
  for (const part of decoded.split("/")) {
    if (part === "" || part === ".") continue;
    if (part === "..") {
      if (stack.length === 0) return null;
      stack.pop();
      continue;
    }
    stack.push(part);
  }
  if (stack.some((part) => part === "")) return null;
  return stack.join("/");
}

function githubBlob(repoPath: string, suffix: string): string {
  const encoded = repoPath.split("/").map((part) => encodeURIComponent(part)).join("/");
  return `${blobRoot}${encoded}${suffix}`;
}

export function rewriteHref(href: string, fromFile: string, docs: ReadonlyMap<string, string>): string {
  const trimmed = href.trim();
  if (trimmed === "" || trimmed.startsWith("#")) return trimmed;
  if (hasScheme(trimmed) || trimmed.startsWith("//")) return trimmed;
  const parts = splitSuffix(trimmed);
  if (!parts || !isPlainRepoPath(parts.path)) return trimmed;
  const resolved = resolveRepoPath(fromFile, parts.path);
  if (resolved == null || resolved === "") return "";
  const slug = docs.get(resolved) ?? docs.get(`${resolved}.md`);
  if (slug) {
    const hash = parts.suffix.includes("#") ? parts.suffix.slice(parts.suffix.indexOf("#")) : "";
    return `/docs/${slug}${hash}`;
  }
  return githubBlob(resolved, parts.suffix);
}

function isPlainRepoPath(pathPart: string): boolean {
  if (pathPart === "" || pathPart.includes("\\") || pathPart.includes(":") || pathPart.includes("&")) return false;
  if (pathPart.includes("<") || pathPart.includes(">") || pathPart.includes("%")) return false;
  return true;
}

export function mapLinks(blocks: Block[], hrefFor: (href: string) => string): Block[] {
  const inlines = (nodes: Inline[]): Inline[] =>
    nodes.map((node) => {
      switch (node.type) {
        case "link":
          return { ...node, href: hrefFor(node.href), children: inlines(node.children) };
        case "image":
          return { ...node, href: hrefFor(node.href) };
        case "strong":
        case "em":
          return { ...node, children: inlines(node.children) };
        case "text":
        case "code":
          return node;
        default: {
          const unreachable: never = node;
          return unreachable;
        }
      }
    });
  const walk = (items: Block[]): Block[] =>
    items.map((block) => {
      switch (block.type) {
        case "heading":
        case "paragraph":
          return { ...block, children: inlines(block.children) };
        case "quote":
          return { ...block, children: walk(block.children) };
        case "list":
          return { ...block, items: block.items.map((item) => walk(item)) };
        case "table":
          return {
            ...block,
            header: block.header.map((cell) => inlines(cell)),
            rows: block.rows.map((row) => row.map((cell) => inlines(cell))),
          };
        case "code":
        case "break":
          return block;
        default: {
          const unreachable: never = block;
          return unreachable;
        }
      }
    });
  return walk(blocks);
}

export function policyHref(href: string, fromFile: string, docs: ReadonlyMap<string, string>): string {
  return safeHref(rewriteHref(href, fromFile, docs)) ?? "";
}

export type LinkHit = { href: string; text: string };

export function collectLinks(blocks: Block[]): LinkHit[] {
  const found: LinkHit[] = [];
  const inlines = (nodes: Inline[]) => {
    for (const node of nodes) {
      switch (node.type) {
        case "link":
          found.push({ href: node.href, text: plainText(node.children) });
          inlines(node.children);
          break;
        case "strong":
        case "em":
          inlines(node.children);
          break;
        case "image":
          found.push({ href: node.href, text: node.alt });
          break;
        case "text":
        case "code":
          break;
        default: {
          const unreachable: never = node;
          void unreachable;
        }
      }
    }
  };
  const walk = (items: Block[]) => {
    for (const block of items) {
      switch (block.type) {
        case "heading":
        case "paragraph":
          inlines(block.children);
          break;
        case "quote":
          walk(block.children);
          break;
        case "list":
          for (const item of block.items) walk(item);
          break;
        case "table":
          for (const cell of block.header) inlines(cell);
          for (const row of block.rows) for (const cell of row) inlines(cell);
          break;
        case "code":
        case "break":
          break;
        default: {
          const unreachable: never = block;
          void unreachable;
        }
      }
    }
  };
  walk(blocks);
  return found;
}
