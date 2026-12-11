import assert from "node:assert/strict";
import test from "node:test";
import { claudeAccountsComponent, claudeComponentInstalled, claudeComponentTexts, claudeDesktopComponent, withClaudeComponentEntries } from "./claude-components-state.mjs";

const plugins = {
  installed: [{ name: "commands", source: "builtin" }, { name: "search", source: "builtin" }, { name: "antigravity", source: "market" }],
  available: [{ name: "codex", source: "market" }],
};
const names = list => list.map(entry => entry.name);

test("both parts are shown until the application says one was removed", () => {
  for (const unknown of [null, undefined, "", {}]) {
    assert.equal(claudeComponentInstalled(unknown, claudeDesktopComponent), true);
    assert.equal(claudeComponentInstalled(unknown, claudeAccountsComponent), true);
  }
  const list = [{ name: claudeDesktopComponent, installed: false }, { name: claudeAccountsComponent, installed: true }];
  assert.equal(claudeComponentInstalled(list, claudeDesktopComponent), false);
  assert.equal(claudeComponentInstalled(list, claudeAccountsComponent), true);
  assert.equal(claudeComponentInstalled([], claudeAccountsComponent), true);
});

test("nothing is listed before the parts have been read", () => {
  assert.equal(withClaudeComponentEntries(plugins, null), plugins);
  assert.equal(withClaudeComponentEntries(plugins, undefined), plugins);
});

test("installed parts follow the built-in plugins and removed ones can be installed", () => {
  const all = withClaudeComponentEntries(plugins, [{ name: claudeDesktopComponent, installed: true }, { name: claudeAccountsComponent, installed: true }], "logo.svg");
  assert.deepEqual(names(all.installed), ["commands", "search", claudeDesktopComponent, claudeAccountsComponent, "antigravity"]);
  assert.deepEqual(names(all.available), ["codex"]);
  const desktop = all.installed[2];
  assert.equal(desktop.component, true);
  assert.equal(desktop.source, "builtin");
  assert.equal(desktop.icon, "logo.svg");
  assert.equal(desktop.offer, null);
  assert.equal(desktop.plugin.built_in, true);
  assert.equal(desktop.plugin.supported, true);
  assert.deepEqual(desktop.plugin.permissions, []);

  const one = withClaudeComponentEntries(plugins, [{ name: claudeDesktopComponent, installed: true }, { name: claudeAccountsComponent, installed: false }]);
  assert.deepEqual(names(one.installed), ["commands", "search", claudeDesktopComponent, "antigravity"]);
  assert.deepEqual(names(one.available), [claudeAccountsComponent, "codex"]);
  const accounts = one.available[0];
  assert.equal(accounts.plugin, undefined);
  assert.equal(accounts.offer.supported, true);
  assert.equal(accounts.offer.author.official, true);
  assert.equal(accounts.component, true);
});

test("a plugin cannot stand in for a part, and unknown parts are ignored", () => {
  const clash = { installed: [{ name: claudeDesktopComponent, source: "local" }], available: [{ name: claudeAccountsComponent, source: "market" }] };
  const merged = withClaudeComponentEntries(clash, [{ name: claudeDesktopComponent, installed: false }, { name: claudeAccountsComponent, installed: true }, { name: "claude-code", installed: false }, null]);
  assert.deepEqual(names(merged.installed), [claudeAccountsComponent]);
  assert.deepEqual(names(merged.available), [claudeDesktopComponent]);
  assert.ok(merged.installed.every(entry => entry.component) && merged.available.every(entry => entry.component));
});

test("each part says what it is and what removing it keeps", () => {
  for (const name of [claudeDesktopComponent, claudeAccountsComponent]) {
    const texts = claudeComponentTexts[name];
    assert.ok(texts.title && texts.description && texts.removal, name);
  }
});
