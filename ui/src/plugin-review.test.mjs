import assert from "node:assert/strict";
import test from "node:test";
import { DIFF_LINE_LIMIT, declaresTools, grantOutcome, lineDiff, marketPermissionChange, permissionChange, settingsOutcome } from "./plugin-review.mjs";

const render = ({ rows }) => rows.map(({ type, text }) => ({ same: " ", add: "+", del: "-" })[type] + text).join("\n");

test("lineDiff marks added, removed and kept lines in order", () => {
  assert.equal(render(lineDiff("a\nb\nc\n", "a\nx\nc\nd\n")), " a\n-b\n+x\n c\n+d");
  assert.equal(render(lineDiff("", "one\n")), "+one");
  assert.equal(render(lineDiff("one\ntwo", "")), "-one\n-two");
  assert.equal(render(lineDiff("same\n", "same\n")), " same");
});

test("lineDiff gives up past the line limit", () => {
  const big = Array.from({ length: DIFF_LINE_LIMIT + 1 }, (_, i) => `line ${i}`).join("\n");
  assert.deepEqual(lineDiff(big, "x"), { tooLarge: true, rows: [] });
  assert.equal(lineDiff("a", "b", 4).tooLarge, false);
});

const draft = (changes, permissions = []) => ({ permissions, changes: { previous_kind: "guest", permissions_added: [], permissions_removed: [], surface: [], ...changes } });

test("always allow is kept only for the same place and permissions, never with network", () => {
  assert.equal(grantOutcome(draft({ had_always: false }), "guest"), "none");
  assert.equal(grantOutcome({ permissions: [] }, "guest"), "none");
  assert.equal(grantOutcome(draft({ had_always: true }), "guest"), "kept");
  assert.equal(grantOutcome(draft({ had_always: true }), "host"), "revoked");
  assert.equal(grantOutcome(draft({ had_always: true, permissions_added: ["files"] }), "guest"), "revoked");
  assert.equal(grantOutcome(draft({ had_always: true, permissions_removed: ["files"] }), "guest"), "revoked");
  assert.equal(grantOutcome(draft({ had_always: true }, ["network"]), "guest"), "revoked");
});

test("settings are kept for the same place and the same settings", () => {
  assert.equal(settingsOutcome(draft({ had_settings: false, settings_same: true }), "guest"), "none");
  assert.equal(settingsOutcome(draft({ had_settings: true, settings_same: true }), "guest"), "kept");
  assert.equal(settingsOutcome(draft({ had_settings: true, settings_same: false }), "guest"), "cleared");
  assert.equal(settingsOutcome(draft({ had_settings: true, settings_same: true }), "host"), "cleared");
});

test("permission changes list what is added, removed, moved and beyond", () => {
  assert.deepEqual(permissionChange({}, "guest"), { added: [], removed: [], moved: false, surface: [], any: false });
  const change = permissionChange(draft({ permissions_added: ["network"], surface: ["openUrls"] }), "host");
  assert.deepEqual(change, { added: ["network"], removed: [], moved: true, surface: ["openUrls"], any: true });
  assert.deepEqual(marketPermissionChange(["files"], ["files", "screen"]), { added: ["screen"], removed: [] });
});

test("only a program on the computer without a declaration is flagged", () => {
  assert.equal(declaresTools({ contributes: { mcp_servers: [{ id: "a", declared: false }] } }), false);
  assert.equal(declaresTools({ contributes: { mcp_servers: [{ id: "a", declared: true }] } }), true);
  assert.equal(declaresTools({ contributes: { mcp_servers: [{ id: "a", declared: false, proxy: { host: "127.0.0.1" } }] } }), true);
  assert.equal(declaresTools({ contributes: { mcp_servers: [] } }), true);
});
