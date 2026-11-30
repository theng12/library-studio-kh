import { readFileSync } from "node:fs";
import { runInNewContext } from "node:vm";
import assert from "node:assert/strict";
import test from "node:test";

const app = readFileSync(new URL("../internal/server/web/app.js", import.meta.url), "utf8");
const source = [
  app.match(/const time = [^\n]+\n/)[0],
  app.match(/function groupMessages\(list\) \{[\s\S]*?\n\}/)[0],
  app.match(/function problemLine\(problems, cachedAt\) \{[\s\S]*?\n\}/)[0],
].join("\n");

function helpers() {
  const context = {};
  runInNewContext(source + "\nthis.problemLine = problemLine; this.time = time;", context);
  return context;
}

const early = "2026-11-29T17:07:58Z";
const late = "2026-11-30T09:15:00Z";

test("the problem list says when it was checked", () => {
  const ctx = helpers();
  const line = ctx.problemLine(["Sonarr didn’t answer"], early);
  assert.equal(line, "Checked " + ctx.time(early) + ": Sonarr didn’t answer");
  // The time is really the as-of stamp, not a fixed string.
  assert.notEqual(ctx.problemLine(["Sonarr didn’t answer"], late), line);
});

test("a problem list with no check time still shows the problems", () => {
  const ctx = helpers();
  assert.equal(ctx.problemLine(["Sonarr didn’t answer"], ""), "Sonarr didn’t answer");
});

test("an empty problem list is not a notice at all", () => {
  const ctx = helpers();
  assert.equal(ctx.problemLine([], early), "");
  assert.equal(ctx.problemLine(undefined, early), "");
  assert.equal(ctx.problemLine(["", "  "], early), "");
});

test("repeated problems are grouped under one time", () => {
  const ctx = helpers();
  assert.equal(
    ctx.problemLine(["Sonarr didn’t answer", "Sonarr didn’t answer"], early),
    "Checked " + ctx.time(early) + ": Sonarr didn’t answer ×2",
  );
});

// Packaged webviews ignore the browser's confirm/alert/prompt APIs, so any
// call in the shipped page is a click that silently does nothing.
test("app.js never calls the browser confirm, alert or prompt APIs", () => {
  assert.deepEqual(app.match(/(?:window\.)?(?:confirm|alert|prompt)\s*\(/g), null);
});
