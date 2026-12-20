import { createElement, Fragment, type ReactNode } from "react";
import { Link } from "react-router-dom";
import { docsCopy } from "./docs-copy.ts";
import { parseMarkdown } from "./markdown-parse.ts";
import { safeHref, type Block, type Inline } from "./markdown.ts";

const linkClass = "text-primary";
const prose = "min-w-0 max-w-3xl";

type HeadingTag = "h1" | "h2" | "h3" | "h4" | "h5" | "h6";

function headingTag(level: number): HeadingTag | null {
  if (level === 1) return "h1";
  if (level === 2) return "h2";
  if (level === 3) return "h3";
  if (level === 4) return "h4";
  if (level === 5) return "h5";
  if (level === 6) return "h6";
  return null;
}

function headingClass(level: number): string {
  if (level <= 2) return "mb-3 mt-10 scroll-mt-6 text-base font-semibold first:mt-0";
  if (level === 3) return "mb-2 mt-8 scroll-mt-6 text-sm font-semibold";
  return "mb-2 mt-6 scroll-mt-6 text-sm font-medium";
}

function safeId(id: string): string | null {
  if (/^[a-z0-9][a-z0-9-]*$/.test(id)) return id;
  return null;
}

function codeLang(lang: string): string | null {
  if (lang === "" || !/^[A-Za-z0-9_+-]{1,32}$/.test(lang)) return null;
  return `language-${lang}`;
}

export function renderMarkdown(source: string): ReactNode {
  const doc = parseMarkdown(source);
  return createElement("div", null, ...renderBlocks(doc.blocks, false));
}

export function renderBlocks(blocks: Block[], tight: boolean, skipFirstH1 = false): ReactNode[] {
  const body = skipFirstH1 && blocks[0]?.type === "heading" && blocks[0].level === 1 ? blocks.slice(1) : blocks;
  return body.map((block, index) => renderBlock(block, tight, index));
}

function renderBlock(block: Block, tight: boolean, key: number): ReactNode {
  switch (block.type) {
    case "heading":
      return renderHeading(block, key);
    case "paragraph":
      return createElement(
        "p",
        { key, className: tight ? "my-1 leading-relaxed" : "my-3 leading-relaxed" },
        ...renderInlines(block.children, `${key}`),
      );
    case "code": {
      const lang = codeLang(block.lang);
      return createElement(
        "pre",
        { key, className: "my-4 overflow-x-auto rounded-sm border bg-background p-4 font-mono text-[13px] leading-relaxed" },
        createElement("code", lang ? { className: lang } : null, block.text),
      );
    }
    case "list":
      return renderList(block, key);
    case "quote":
      return createElement(
        "blockquote",
        { key, className: "my-4 border-l-2 pl-4 text-muted-foreground" },
        ...renderBlocks(block.children, false),
      );
    case "table":
      return renderTable(block, key);
    case "break":
      return createElement("hr", { key, className: "my-8 border-border" });
    default: {
      const unreachable: never = block;
      return unreachable;
    }
  }
}

function renderHeading(block: Extract<Block, { type: "heading" }>, key: number): ReactNode {
  const tag = headingTag(block.level);
  if (!tag) {
    return createElement("p", { key, className: "my-3" }, ...renderInlines(block.children, `${key}`));
  }
  const id = safeId(block.id);
  const children = renderInlines(block.children, `${key}`);
  const nestedLink = inlinesHaveLink(block.children);
  const inner = id && !nestedLink ? createElement("a", { href: `#${id}` }, ...children) : children;
  return createElement(tag, { key, id: id ?? undefined, className: headingClass(block.level) }, inner);
}

function renderList(block: Extract<Block, { type: "list" }>, key: number): ReactNode {
  const items = block.items.map((item, index) =>
    createElement("li", { key: index, className: "my-1" }, ...renderBlocks(item, true)),
  );
  if (block.ordered) {
    const start = Number.isInteger(block.start) && block.start > 1 ? block.start : undefined;
    return createElement("ol", { key, start, className: "my-3 list-decimal pl-5" }, ...items);
  }
  return createElement("ul", { key, className: "my-3 list-disc pl-5" }, ...items);
}

function renderTable(block: Extract<Block, { type: "table" }>, key: number): ReactNode {
  const header = createElement(
    "tr",
    null,
    ...block.header.map((cell, index) =>
      createElement(
        "th",
        { key: index, className: "border px-3 py-2 text-left align-top font-medium" },
        ...renderInlines(cell, `h${index}`),
      ),
    ),
  );
  const rows = block.rows.map((row, rowIndex) =>
    createElement(
      "tr",
      { key: rowIndex },
      ...row.map((cell, index) =>
        createElement(
          "td",
          { key: index, className: "border px-3 py-2 align-top" },
          ...renderInlines(cell, `c${index}`),
        ),
      ),
    ),
  );
  return createElement(
    "div",
    { key, className: "my-4 overflow-x-auto" },
    createElement(
      "table",
      { className: "w-full border-collapse text-left text-[13px]" },
      createElement("thead", null, header),
      createElement("tbody", null, ...rows),
    ),
  );
}

function renderInlines(nodes: Inline[], prefix: string): ReactNode[] {
  return nodes.map((node, index) => renderInline(node, `${prefix}-${index}`));
}

function renderInline(node: Inline, key: string): ReactNode {
  switch (node.type) {
    case "text":
      return createElement(Fragment, { key }, node.text);
    case "code":
      return createElement(
        "code",
        { key, className: "rounded-sm bg-background px-1 py-px font-mono text-[13px]" },
        node.text,
      );
    case "strong":
      return createElement("strong", { key, className: "font-semibold" }, ...renderInlines(node.children, key));
    case "em":
      return createElement("em", { key }, ...renderInlines(node.children, key));
    case "link":
      return renderLink(node.href, renderInlines(node.children, key), key);
    case "image":
      return renderLink(node.href, [node.alt], key);
    default: {
      const unreachable: never = node;
      return unreachable;
    }
  }
}

function renderLink(href: string, children: ReactNode[], key: string): ReactNode {
  const safe = safeHref(href);
  if (!safe) return createElement("span", { key }, ...children);
  if (safe.startsWith("#")) {
    return createElement("a", { key, href: safe, className: linkClass }, ...children);
  }
  if (safe.startsWith("/docs")) {
    return createElement(Link, { key, to: safe, className: linkClass }, ...children);
  }
  const external = !safe.startsWith("mailto:");
  const label = external
    ? [...children, createElement("span", { className: "sr-only" }, docsCopy.newTab)]
    : children;
  return createElement(
    "a",
    {
      key,
      href: safe,
      className: linkClass,
      rel: "noopener noreferrer",
      ...(external ? { target: "_blank" } : {}),
    },
    ...label,
  );
}

function inlinesHaveLink(nodes: Inline[]): boolean {
  for (const node of nodes) {
    if (node.type === "link" || node.type === "image") return true;
    if ((node.type === "strong" || node.type === "em") && inlinesHaveLink(node.children)) return true;
  }
  return false;
}

export const markdownProseClass = prose;
