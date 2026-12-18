import assert from "node:assert/strict";
import { test } from "node:test";
import { apiErrorMessage } from "./service-form-error.ts";

const image = "ghcr.io/acme/algo:local";
const alreadyReady =
  `'${image}' is already registered and READY, so it wasn't registered again. ` +
  "To use it, run `fbull strategy version add <strategy> --image " +
  image +
  "`. To check a rebuilt image with this same tag, run `fbull service refresh " +
  image +
  "`.";
const beingChecked =
  `'${image}' is still being checked, so it wasn't registered again. ` +
  "The check takes up to about 30 seconds after the image starts. " +
  "Wait until the Services page shows it as READY or ERROR. Use it if it's READY. " +
  "If it's in ERROR, read the reason there and register it again.";

test("the Services register form shows the API error as written", () => {
  for (const sentence of [alreadyReady, beingChecked]) {
    assert.equal(apiErrorMessage({ error: sentence }), sentence);
    assert.equal(apiErrorMessage(JSON.parse(JSON.stringify({ error: sentence }))), sentence);
  }
});
