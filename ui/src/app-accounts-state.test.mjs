import assert from "node:assert/strict";
import test from "node:test";
import { accountTitle, appAccountActions, appAccountDesktopPath, appDesktopGroups, commandLine, desktopPageKey, moved, pluginApps, refreshDue, windowRows } from "./app-accounts-state.mjs";

test("Claude keeps its own panel; plugin apps are listed", () => {
  assert.deepEqual(pluginApps([{ app: "claude", builtin: true }, { app: "example" }]).map((a) => a.app), ["example"]);
  assert.deepEqual(pluginApps(undefined), []);
});

test("readings: windows first, the model in use first, stale and bounded", () => {
  const now = 10_000;
  const rows = windowRows({
    scope: "m2",
    windows: [
      { key: "m1", kind: "model", remaining_percent: 50, resets_at: now + 60, observed_at: now - 10 },
      { key: "m2", label: "Model 2", kind: "model", remaining_percent: 140, resets_at: now - 1, observed_at: now - 1000 },
      { key: "five_hour", kind: "window", remaining_percent: -5, observed_at: now },
    ],
  }, now);
  assert.deepEqual(rows.map((r) => r.key), ["five_hour", "m2", "m1"]);
  assert.equal(rows[0].remaining, 0);
  assert.equal(rows[1].remaining, 100);
  assert.equal(rows[1].stale, true);
  assert.equal(rows[1].resetsAt, 0, "a reset that has passed is not shown");
  assert.equal(rows[1].expired, true, "a reading taken before its window reset is waiting for an update");
  assert.equal(rows[0].expired, false, "no reset time is not a reset that has passed");
  assert.equal(rows[2].expired, false);
  assert.equal(rows[1].current, true);
  assert.equal(rows[2].stale, false);
  assert.equal(rows[2].resetsAt, now + 60);
  assert.deepEqual(windowRows({}, now), []);
});

test("the terminal command names --app when a Claude account has the app's name", () => {
  assert.equal(commandLine({ command: "example" }, "work"), "cage example work");
  assert.equal(commandLine({ command: "example", command_shadowed: true }, "work"), "cage --app example work");
  assert.equal(commandLine({}), "");
});

test("refresh at most once a minute", () => {
  assert.equal(refreshDue(0, 100), true);
  assert.equal(refreshDue(100, 159), false);
  assert.equal(refreshDue(100, 160), true);
});

test("moving an account", () => {
  const accounts = [{ id: "a" }, { id: "b" }, { id: "c" }];
  assert.deepEqual(moved(accounts, "c", -1), ["a", "c", "b"]);
  assert.deepEqual(moved(accounts, "a", 1), ["b", "a", "c"]);
  assert.equal(moved(accounts, "a", -1), null);
  assert.equal(moved(accounts, "x", 1), null);
});

test("account titles", () => {
  assert.equal(accountTitle({ label: "Work", name: "w" }), "Work");
  assert.equal(accountTitle({ name: "w", email: "a@b.c" }), "w");
  assert.equal(accountTitle({ number: 3 }), "#3");
});

test("apps with a desktop app list their windows beside Claude's; others keep the plugin pages", () => {
  const codex = { app: "codex", desktop: true, desktop_plugin: "codex-app", desktop_app_id: "codex" };
  const missing = { app: "anti", desktop: true, problem: "app_missing" };
  const cli = { app: "excli", cli: true };
  const pages = [
    { key: "app:codex-app/codex", kind: "desktop-app" },
    { key: "app:other-app/other", kind: "desktop-app" },
    { key: "notes/main" },
  ];
  assert.equal(desktopPageKey(codex), "app:codex-app/codex");
  assert.equal(desktopPageKey(cli), "");
  const groups = appDesktopGroups([codex, missing, cli], pages);
  assert.deepEqual(groups.map((g) => [g.app.app, g.page.key]), [["codex", "app:codex-app/codex"]]);
  // The desktop app's plugin turned off: no page, no group.
  assert.deepEqual(appDesktopGroups([codex], pages.slice(1)), []);
  assert.deepEqual(appDesktopGroups(undefined, undefined), []);
  assert.equal(appAccountDesktopPath("my app", "a/1"), "/app-accounts/my%20app/a%2F1/desktop");
});

test("account actions respect launch preferences and desktop quota capabilities independently", () => {
  const app = { app: "example", cli: true, desktop: true };
  const registry = { agents: [{ id: "example", capabilities: ["auto_switch"] }], cli: { disabled: ["example"] } };
  assert.deepEqual(appAccountActions(app, registry), { terminal: false, autoSwitch: true });
  registry.cli.disabled = [];
  assert.deepEqual(appAccountActions({ ...app, desktop: false }, registry), { terminal: true, autoSwitch: false });
  registry.agents[0].capabilities = ["handoff_by_id"];
  assert.deepEqual(appAccountActions(app, registry), { terminal: true, autoSwitch: false });
  assert.deepEqual(appAccountActions({ ...app, cli: false }, registry), { terminal: false, autoSwitch: false });
});
