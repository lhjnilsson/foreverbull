import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { createElement, type ReactNode } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { parseMarkdown } from "./markdown-parse.ts";
import { headingId, safeHref } from "./markdown.ts";
import { renderMarkdown } from "./markdown-view.ts";

function markup(node: ReactNode): string {
  return renderToStaticMarkup(createElement(MemoryRouter, null, node));
}

function page(source: string): string {
  return markup(renderMarkdown(source));
}

test("headings, lists, code, tables, and links render as elements", () => {
  const html = page(`# Title

See [the site](https://example.com/docs) and \`inline\`.

## Items

- one
- two

1. first
2. second

| Name | Role |
| --- | --- |
| foreverbull | broker |

\`\`\`bash
echo hi
\`\`\`

Mail [us](mailto:security@example.com).
`);
  assert.match(html, /<h2[^>]*id="items"/);
  assert.match(html, /<ul/);
  assert.match(html, /<li[^>]*>.*one/);
  assert.match(html, /<ol/);
  assert.match(html, /<table/);
  assert.match(html, /<th[^>]*>Name/);
  assert.match(html, /<td[^>]*>broker/);
  assert.match(html, /<pre/);
  assert.match(html, /<code[^>]*>echo hi/);
  assert.match(html, /<code[^>]*>inline/);
  const site = html.match(/<a href="https:\/\/example.com\/docs"[^>]*>.*?<\/a>/);
  assert.ok(site);
  assert.match(site[0], /target="_blank"/);
  assert.match(site[0], /rel="noopener noreferrer"/);
  assert.match(site[0], /opens in a new tab/);
  const mail = html.match(/<a href="mailto:security@example.com"[^>]*>.*?<\/a>/);
  assert.ok(mail);
  assert.equal(mail[0].includes("target"), false);
  assert.equal(mail[0].includes("opens in a new tab"), false);
});

test("heading ids match the anchors already used in the repo", () => {
  const used = new Map<string, number>();
  assert.equal(headingId("Your first backtest", used), "your-first-backtest");
  assert.equal(headingId("7. Common errors", used), "7-common-errors");
  assert.equal(headingId("Example: backtest execution output", used), "example-backtest-execution-output");
  assert.equal(headingId("🔒️ Reporting a vulnerability", used), "reporting-a-vulnerability");
  const again = new Map<string, number>();
  assert.equal(headingId("Same", again), "same");
  assert.equal(headingId("Same", again), "same-1");
  const doc = parseMarkdown("### Example: `backtest execution` output\n");
  assert.equal(doc.headings[0]?.id, "example-backtest-execution-output");
});

test("raw HTML and unsafe link protocols are not executable", () => {
  const html = page(`Before

<script>alert(1)</script>

<img src=x onerror=alert(1)>

&lt;script&gt;alert(1)&lt;/script&gt;

[js](javascript:alert(1))

[js-case](JaVaScRiPt:alert(1))

[js-space](java\tscript:alert(1))

[entity](javascript&#58;alert(1))

[data](data:text/html,<script>alert(1)</script>)

[vb](vbscript:msg)

[proto](//evil.example/phish)

![x](javascript:alert(1))

![pic](data:text/html,hi)

\`\`\`html
<script>alert(1)</script>
<img src=x onerror=alert(1)>
\`\`\`
`);
  assert.equal(html.includes("<script"), false);
  assert.equal(html.includes("<img"), false);
  assert.equal(html.includes("href=\"javascript:"), false);
  assert.equal(html.includes("href=\"JaVaScRiPt:"), false);
  assert.equal(html.includes("href=\"data:"), false);
  assert.equal(html.includes("href=\"vbscript:"), false);
  assert.equal(html.includes("href=\"//"), false);
  assert.match(html, /&lt;script&gt;alert\(1\)&lt;\/script&gt;/);
  assert.match(html, /&lt;img src=x onerror=alert\(1\)&gt;/);
  assert.match(html, />js</);
  assert.match(html, />entity</);
});

test("safeHref keeps http, https, mailto, hashes, and doc routes", () => {
  assert.equal(safeHref("https://example.com/a"), "https://example.com/a");
  assert.equal(safeHref("http://localhost:3000"), "http://localhost:3000/");
  assert.equal(safeHref("mailto:a@b.com"), "mailto:a@b.com");
  assert.equal(safeHref("#your-first-backtest"), "#your-first-backtest");
  assert.equal(safeHref("/docs/readme#your-first-backtest"), "/docs/readme#your-first-backtest");
  assert.equal(safeHref("javascript:alert(1)"), null);
  assert.equal(safeHref(" javascript:alert(1)"), null);
  assert.equal(safeHref("java\nscript:alert(1)"), null);
  assert.equal(safeHref("data:text/html,hi"), null);
  assert.equal(safeHref("vbscript:msg"), null);
  assert.equal(safeHref("javascript&#58;alert(1)"), null);
});

test("the renderer source does not inject HTML", () => {
  const src = readFileSync(new URL("./markdown-view.ts", import.meta.url), "utf8");
  assert.equal(src.includes("dangerouslySetInnerHTML"), false);
  assert.equal(src.includes("innerHTML"), false);
  assert.equal(src.includes('createElement("img"'), false);
  assert.equal(src.includes("createElement('img'"), false);
});
