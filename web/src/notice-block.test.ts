import assert from "node:assert/strict";
import { test } from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { NoticeBlock } from "./notice-block.ts";

test("Details: stays plain and the command is one code token", () => {
  const details = "Details: uv run fbull backtest execution 01234567";
  const markup = renderToStaticMarkup(createElement(NoticeBlock, { details }));
  assert.match(markup, /^<div[^>]*>/);
  assert.match(markup, /<code>uv run fbull backtest execution 01234567<\/code>/);
  assert.equal(markup.includes("<code>Details:"), false);
  assert.match(markup, />Details: </);
});
