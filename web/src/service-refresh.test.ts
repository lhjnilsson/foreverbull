import assert from "node:assert/strict";
import { test } from "node:test";
import { apiErrorMessage } from "./service-form-error.ts";
import { refreshButtonLabel, refreshNote, refreshTarget, showRefresh } from "./service-refresh.ts";

const image = "ghcr.io/acme/algo:local";

test("a READY service can be checked again", () => {
  assert.equal(refreshButtonLabel, "Check this image again.");
  assert.equal(
    refreshNote,
    "Rebuild the image with the same tag first. Strategy versions already saved keep the algorithm they were checked with, and a remote image keeps the digest that check resolved. A new version uses the algorithm and the digest this check stores.",
  );
  assert.equal(showRefresh("READY", true), true);
  assert.equal(showRefresh("READY", false), false);
  assert.equal(showRefresh("ERROR", true), false);
  assert.equal(showRefresh("INTERVIEW", true), false);
  assert.equal(showRefresh(undefined, true), false);
  assert.deepEqual(refreshTarget(image), { url: "/api/services/refresh", body: { image } });
});

test("the Services page shows a refresh refusal as written", () => {
  const sentence =
    `'${image}' is in ERROR, so it wasn't checked again. ` +
    "Read the reason on the Services page, fix the image, then register it again.";
  assert.equal(apiErrorMessage({ error: sentence }), sentence);
});
