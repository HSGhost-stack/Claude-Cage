import assert from "node:assert/strict";
import test from "node:test";
import { accountTitle, appAccountActions, appAccountDesktopPath, appDesktopAccess, appDesktopGroups, appEntryTarget, canAddAppAccount, commandLine, desktopAccountRows, desktopPageKey, detectedLabelKey, detectedLogin, moved, pluginApps, preferredDesktop, privateAppAccounts, refreshDue, windowRows } from "./app-accounts-state.mjs";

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

test("desktop preference pins one row without changing account identities, settings or scheduling order", () => {
  const work = Object.freeze({ id: "work", enabled: true, label: "Work", proxy_node_id: "egress" });
  const home = Object.freeze({ id: "home", enabled: true, source: "default", launch_args: ["--home"] });
  const other = Object.freeze({ id: "other", enabled: true });
  const accounts = Object.freeze([other, work, home]);
  const app = { desktop: true, accounts, preferred_desktop: "work" };
  assert.deepEqual(desktopAccountRows(app, true), [work, other, home]);
  assert.deepEqual(desktopAccountRows(app), [work, other, home]);
  assert.deepEqual(desktopAccountRows({ ...app, preferred_desktop: "" }, true), [home, other, work]);
  assert.deepEqual(desktopAccountRows({ ...app, accounts: [other, work] }, true), [work, null, other]);
  assert.deepEqual(desktopAccountRows({ ...app, accounts: [other, work] }), [work, other]);
  assert.deepEqual(desktopAccountRows({ ...app, desktop: false }), accounts);
  assert.deepEqual(desktopAccountRows({ ...app, builtin: true }), accounts);
  assert.deepEqual(moved(accounts, "other", 1, "work"), ["home", "work", "other"]);
  assert.equal(moved(accounts, "work", -1, "work"), null);
  assert.equal(moved(accounts, "other", -1, "work"), null);
  assert.deepEqual(accounts, [other, work, home]);
});

test("unjoined desktop display names are isolated by environment, app, plugin and login", async () => {
  const login = { status: "ready", email: "alice@example.invalid" };
  const app = { app: "studio", desktop: true, desktop_plugin: "tools", desktop_app_id: "editor", default: login };
  const key = await detectedLabelKey(app, "a");
  assert.ok(key && !key.includes(login.email));
  assert.equal(await detectedLabelKey({ ...app, preferred_desktop: "other" }, "a"), key);
  assert.notEqual(await detectedLabelKey(app, "b"), key);
  for (const patch of [{ app: "other" }, { desktop_plugin: "other" }, { default: { ...login, email: "different" } }]) {
    assert.notEqual(await detectedLabelKey({ ...app, ...patch }, "a"), key);
  }
  assert.equal(await detectedLabelKey(app, ""), "");
  assert.equal(detectedLogin({ ...app, default: { ...login, listed: true } }), null);
  assert.equal(detectedLogin({ ...app, accounts: [{ source: "default" }] }), null);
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

test("only enabled independent windows can replace the application entry", () => {
  const account = { id: "two", enabled: true };
  const app = { preferred_desktop: "two", accounts: [{ id: "one", enabled: true }, account] };
  assert.equal(preferredDesktop(app), account);
  for (const preferred_desktop of ["missing", "", undefined]) {
    assert.equal(preferredDesktop({ ...app, preferred_desktop }), undefined);
  }
  assert.equal(preferredDesktop({ ...app, accounts: [{ ...account, source: "default" }] }), undefined);
  assert.equal(preferredDesktop({ ...app, accounts: [{ ...account, enabled: false }] }), undefined);
});

test("hidden plugin accounts keep the launch target without exposing names", () => {
  const account = { id: "2", number: 2, name: "private", label: "private", email: "private@test.dev", enabled: true };
  const [app] = privateAppAccounts([{ preferred_desktop: "2", accounts: [account] }], text => text);
  assert.equal(accountTitle(preferredDesktop(app)), "#02");
  assert.equal(preferredDesktop(app).id, "2");
  assert.ok(!JSON.stringify(app).includes("private"));
  assert.equal(account.name, "private");
});

test("an application entry waits for the account snapshot and never guesses an identity on failure", () => {
  const agent = { id: "a", desktop_plugin: "pkg", desktop_app_id: "desk", accounts: true };
  const page = { key: desktopPageKey(agent), kind: "desktop-app" };
  const app = { ...agent, app: agent.id, desktop: true, preferred_desktop: "work", accounts: [{ id: "work", enabled: true }] };
  for (const store of [{ apps: null }, { apps: null, error: "offline" }, { apps: [], error: "offline" },
    { apps: [app], error: "stale" }, { apps: [{ ...app, error: "unreadable" }] },
    { apps: [{ ...app, accounts: [] }] }, { apps: [{ ...app, problem: "unavailable" }] }]) {
    assert.equal(appEntryTarget(page, store, [agent]), null);
  }
  assert.deepEqual(appEntryTarget(page, { apps: [app] }, [agent]), { app: "a", id: "work" });
  assert.deepEqual(appEntryTarget(page, { apps: [{ ...app, preferred_desktop: "" }] }), { page });
  assert.deepEqual(appEntryTarget(page, { apps: [] }), { page });
  assert.deepEqual(appEntryTarget(page, { apps: null, error: "offline" }, [{ ...agent, accounts: false }]), { page });
  const view = { key: "pkg/docs" };
  assert.deepEqual(appEntryTarget(view, { apps: null, error: "offline" }), { page: view });
  assert.equal(appEntryTarget({ ...page, unsupported: true }, { apps: [app] }), null);
  assert.deepEqual(appDesktopGroups([app], [{ ...page, unsupported: true }]), []);
});

test("stopped desktops keep host preferences and arguments editable without window access", () => {
  const app = { desktop: true, desktop_plugin: "editor", desktop_app_id: "ui" };
  const status = { vm_running: false, account_desktops_supported: true };
  const stopped = { configure: true, view: false, start: false, stop: false, maintain: false };
  assert.deepEqual(appDesktopAccess(app, status), stopped);
  assert.deepEqual(appDesktopAccess(app, { ...status, vm_running: true }, false), stopped);
  assert.deepEqual(appDesktopAccess(app, { ...status, vm_running: true, job: { running: true, kind: "stop" } }), stopped);
  assert.deepEqual(appDesktopAccess(app, { vm_running: true, account_desktops_supported: false }), { ...stopped, configure: false });
});

test("adding a desktop login requires start access while terminal sign-in remains independent", () => {
  const app = { desktop: true, cli: true, login: ["desktop"] };
  assert.equal(canAddAppAccount(app, true, false), false);
  assert.equal(canAddAppAccount(app, true, true), true);
  assert.equal(canAddAppAccount({ ...app, login: ["terminal"] }, true, false), true);
  assert.equal(canAddAppAccount({ cli: true }, false, false), false);
});
