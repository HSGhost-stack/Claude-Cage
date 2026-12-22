// Deliberately let an obsolete fetch complete, even if its caller aborts it.
// No requests reach a controller, browser account or VM.
import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

const id = "a".repeat(24);
const label = "Private Name", email = "redact@example.test";
const account = { id, number: 1, label, email, status: "ready" };
const sensitive = /Private Name|Bad Name|Error Name|@example\.test/;
const problem = "无法打开 " + label + " " + email;
const failure = { status: 409, contentType: "text/plain; charset=utf-8", body: problem };
const calls = [], gates = new Map();
const defaults = new Map();
const display = { id: "display", account_id: id, browser_only: true, browser_profile: true, running: true, label: "Managed" };
let desktop = display;
const favorite = { id: "test", title: "Fixture", url: "https://example.test/favorite" };
let browserJob = { json: { id: "job", running: false } };
let credentials = failure;
let offline = false, failOpen = false, managed = false;

const { page, browser, errors, state } = await createWorkbench({
  favoritesRequest: () => ({ json: { items: [favorite], folders: [] } }),
  beforeNavigate: async (page, state) => {
    Object.assign(state.status, { vm_running: true, ready: true, account_desktops_supported: true,
      environment_identity_directory: "/fixture/A" });
    await page.addInitScript(() => {
      localStorage.setItem("cage-hide-claude-account-names", "1");
      const fetch = window.fetch;
      window.fetch = (url, options) => {
        if (/^\/api\/(agent-browsers\/|browser\/(engine|new|activate)|desktop-instances|agent\/jobs\/)/.test(url)) {
          options = { ...options, signal: undefined };
        }
        return fetch(url, options);
      };
    });
    await page.route("**/api/environment/versions", route => route.fulfill({
      json: { vm_running: true, tools: { firefox: { current: "Mozilla Firefox ESR" } } },
    }));
    await page.route("**/api/status", route => offline ? route.fulfill(failure) : route.fallback());
    await page.route("**/api/app-accounts", route => route.fulfill({ json: { apps: [
      { app: "example", plugin: "plugin", title: "Example", accounts: [account] },
      { app: "bad", plugin: "other", title: "Bad", problem: "无法打开 Bad Name bad@example.test",
        accounts: [{ id: "b".repeat(24), number: 3, label: "Bad Name", email: "bad@example.test" }] },
      { app: "error", plugin: "other", title: "Error", error: "无法打开 Error Name error@example.test",
        accounts: [{ id: "c".repeat(24), number: 4, label: "Error Name", email: "error@example.test" }] },
    ] } }));
    const respond = async (route, action, response) => {
      const gate = gates.get(action);
      if (gate) {
        gates.delete(action);
        gate.arrived();
        await gate.pending;
      }
      return route.fulfill(response);
    };
    await page.route("**/api/browser/engine", route => {
      if (route.request().method() === "GET") return route.fulfill({ json: { engine: state.settings.browser_engine || "chromium" } });
      const { engine } = route.request().postDataJSON();
      if (!gates.has("engine")) {
        defaults.set(state.status.environment_identity_directory, engine);
        state.settings.browser_engine = engine;
      }
      return respond(route, "engine", { json: { engine } });
    });
    await page.route("**/api/browser/new", route => {
      calls.push("new");
      return respond(route, "new", { json: { id: "late-tab" } });
    });
    await page.route("**/api/agent-browsers/**", route => {
      const [app, account_id, action] = new URL(route.request().url()).pathname.split("/").slice(-3);
      if (action === "vnc-credentials") return respond(route, action, credentials);
      if (!["open", "stop"].includes(action)) return route.fulfill({ json: {} });
      calls.push(action);
      return respond(route, action, failOpen ? failure : { json: { app, account_id, id: "display",
        engine: route.request().postDataJSON().engine, running: action === "open", standalone: !managed } });
    });
    await page.route("**/api/desktop-instances/display/browser*", route =>
      respond(route, new URL(route.request().url()).pathname.split("/").at(-1), browserJob));
    await page.route("**/api/agent/jobs/job", route => respond(route, "job", browserJob));
    await page.route("**/api/desktop-instances", route => respond(route, "desktop-instances", { json: { instances: [desktop] } }));
  },
});
page.setDefaultTimeout(9000);
const button = name => page.getByRole("button", { name, exact: true });
const choose = button("选择浏览器内核和账号");
const modal = page.getByRole("dialog", { name: "浏览器内核和账号" });
const pane = page.locator(".agent-browser-window");
const confirmation = page.getByRole("dialog", { name: "关闭浏览器" });
const feedback = page.locator(".status-feedback");
const paint = () => page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
const hidden = async value => {
  await page.evaluate(value => {
    const key = "cage-hide-claude-account-names";
    localStorage.setItem(key, value ? "1" : "0");
    window.dispatchEvent(new StorageEvent("storage", { key }));
  }, value);
  await paint();
};
const poll = async (name, changes) => {
  state.status.environment_identity_directory = "/fixture/" + name;
  state.settings.browser_engine = defaults.get(state.status.environment_identity_directory) || "chromium";
  Object.assign(state.status, changes);
  const next = page.waitForResponse("**/api/status");
  // Returning to the foreground requests a normal workbench status poll.
  for (const visible of [false, true]) {
    await page.evaluate(value => {
      window.cageWindowVisible = value;
      window.dispatchEvent(new Event("cage-window-visibility"));
    }, visible);
    await paint();
  }
  await (await next).finished();
  await paint();
};
// Only use for actual scope changes with no pending action in the new
// environment. A status poll starts a separate read of its saved engine.
const pollWithPreferences = async name => {
  const settings = page.waitForResponse(response =>
    new URL(response.url()).pathname === "/api/settings" && response.request().method() === "GET" && response.ok());
  await poll(name);
  const config = await (await settings).json();
  assert.equal(config.browser_engine, defaults.get("/fixture/" + name) || "chromium");
  await choose.and(page.locator("button:enabled")).waitFor();
};
const delay = async (action, start) => {
  let release, arrived;
  const entered = new Promise(resolve => { arrived = resolve; });
  gates.set(action, { arrived, pending: new Promise(resolve => { release = resolve; }) });
  const request = page.waitForRequest("**/" + action);
  await start();
  const sent = await request;
  // The request event can precede routing. Wait until this gate has
  // actually been consumed before delaying a second read of the same URL.
  await entered;
  return async () => {
    const response = page.waitForResponse(r => r.request() === sent);
    release();
    await (await response).finished();
    await paint();
  };
};
const openAccount = () => modal.getByText("#01", { exact: true }).click();
const selectAccount = async () => { await choose.click(); await openAccount(); };
try {
  await choose.click();
  await modal.getByText("#03", { exact: true }).waitFor();
  assert.doesNotMatch(await modal.innerHTML(), sensitive);
  assert.deepEqual(await modal.locator(".engine-accounts button[title]").evaluateAll(nodes => nodes.map(n => n.title)),
    ["无法打开 #03 #03", "无法打开 #04 #04"]);
  await hidden(false);
  assert.match(await modal.innerHTML(), sensitive);
  failOpen = true;
  const failed = await delay("open", () => modal.locator(".engine-accounts button").first().click());
  await hidden(true);
  await failed();
  await modal.getByRole("alert").waitFor();
  assert.doesNotMatch(await modal.innerHTML(), sensitive);
  await hidden(false);
  assert.match(await modal.getByRole("alert").innerText(), sensitive);
  await hidden(true);
  assert.doesNotMatch(await modal.innerHTML(), sensitive);
  failOpen = false;

  // A's engine response must neither open an account in B nor unlock B.
  await button("Firefox").click();
  const saveA = await delay("engine", openAccount);
  await poll("B");
  await modal.waitFor({ state: "hidden" });
  const openB = await delay("open", selectAccount);
  await saveA();
  assert.deepEqual(calls, ["open", "open"]);
  assert.ok(await choose.isDisabled());
  await poll("B", { projects: ["/fixture/project"] });
  await openB();
  await pane.getByText("Example · #01").waitFor();
  assert.match(await choose.innerText(), /Chromium/);
  await hidden(false);
  await pane.getByText("Example · Private Name").waitFor();
  await pane.getByText(/无法打开 Private Name/).waitFor();
  failOpen = true;
  await button("新标签页").click();
  await feedback.filter({ hasText: label }).waitFor();
  await hidden(true);
  assert.doesNotMatch(await pane.innerHTML() + await feedback.innerHTML(), sensitive);
  assert.match(await feedback.innerText(), /无法打开/);
  failOpen = false;

  await button("关闭浏览器").click();
  await confirmation.waitFor();
  await poll("A");
  await confirmation.waitFor({ state: "hidden" });
  await poll("B");
  assert.equal(await pane.count(), 0);
  assert.ok(!calls.includes("stop"));
  assert.doesNotMatch(await feedback.innerText(), /无法打开/);

  const late = await delay("open", selectAccount);
  await poll("A");
  await poll("B");
  await choose.click();
  await late();
  assert.ok(await modal.isVisible());
  assert.equal(await pane.count(), 0);
  await openAccount();
  await button("关闭浏览器").click();
  const stop = await delay("stop", () => confirmation.getByRole("button", { name: "关闭浏览器" }).click());
  await poll("A");
  await selectAccount();
  await pane.waitFor();
  await stop();
  assert.ok(await pane.isVisible());
  await poll("A", { vm_running: false, ready: false });
  await poll("A", { vm_running: true, ready: true });
  assert.equal(await pane.count(), 0);
  failOpen = true;
  const previousError = await delay("open", selectAccount);
  await poll("A", { ready: false });
  await poll("A", { ready: true });
  await choose.click();
  await previousError();
  assert.ok(await modal.isVisible());
  assert.equal(await modal.getByRole("alert").count(), 0);
  assert.doesNotMatch(await feedback.innerText(), /无法打开/);
  await button("关闭面板").click();
  failOpen = false;

  managed = true;
  const catalog = await delay("desktop-instances", selectAccount);
  await poll("B");
  await catalog();
  assert.equal(await page.locator(".account-desktop-pane").count(), 0);
  // The status revision wins the race. Its matching entry should focus
  // immediately, even while the browser's own catalog request is pending.
  const slowRead = await delay("desktop-instances", selectAccount);
  await poll("B", { desktop_catalog_revision: 12 });
  await page.locator("#desktop-pane-display").waitFor();
  await slowRead();
  assert.equal(await modal.count(), 0);
  const managedPane = page.locator("#desktop-pane-display");
  const newPage = managedPane.getByRole("button", { name: "新标签页" });
  const openBrowser = managedPane.getByRole("button", { name: "浏览器", exact: true });
  assert.ok(await managedPane.isVisible());
  // A successful favorite must keep the managed window scoped to this visit.
  await managedPane.getByRole("button", { name: "收藏夹" }).click();
  const bookmark = page.waitForRequest("**/display/browser-new");
  await page.locator(".favorite-link").click();
  assert.deepEqual((await bookmark).postDataJSON(), { url: favorite.url });
  await page.locator(".favorites-panel").waitFor({ state: "hidden" });
  await poll("A");
  assert.equal(await managedPane.count(), 0);

  await selectAccount();
  const changedOwner = await delay("browser-new", () => newPage.click());
  desktop = { ...display, account_id: "b".repeat(24) };
  await changedOwner();
  await managedPane.waitFor({ state: "detached" });
  desktop = display;

  await selectAccount();
  const obsolete = await delay("browser-new", () => newPage.click());
  await poll("B");
  assert.equal(await managedPane.count(), 0);
  await selectAccount();
  const current = await delay("browser", () => openBrowser.click());
  await obsolete();
  assert.ok(await newPage.isDisabled(), "old job released the new visit's lock");
  await current();
  await newPage.and(page.locator("button:enabled")).waitFor();

  browserJob = { json: { id: "job", running: true } };
  const obsoletePoll = await delay("job", () => newPage.click());
  offline = true;
  await poll("B");
  await button("重新连接工作台").waitFor();
  offline = false;
  await poll("B");
  browserJob = failure;
  const extra = [];
  await page.route("**/api/agent/jobs/job", route => { extra.push(1); return route.fulfill(failure); });
  await obsoletePoll();
  await page.waitForTimeout(600);
  assert.deepEqual(extra, []);
  assert.equal(await managedPane.count(), 0);
  await selectAccount();
  const staleError = await delay("browser-new", () => newPage.click());
  await poll("A");
  await staleError();
  assert.doesNotMatch(await feedback.innerText(), /无法打开/);
  browserJob = { json: { id: "job", running: false } };
  assert.equal(await page.locator(".account-desktop-pane").count(), 0);
  // Reverse the response order. An older matching entry cannot substitute
  // for a pending revision that changes the account or the instance.
  for (const mismatch of [{ account_id: "b".repeat(24) }, { id: "other" }]) {
    const earlier = await delay("desktop-instances", selectAccount);
    desktop = { ...display, ...mismatch };
    const newer = await delay("desktop-instances", () => poll("A", {
      desktop_catalog_revision: state.status.desktop_catalog_revision + 1,
    }));
    await earlier();
    assert.ok(await choose.isDisabled());
    assert.equal(await modal.getByRole("alert").count(), 0);
    await newer();
    await modal.getByRole("alert").filter({ hasText: "账号不存在" }).waitFor();
    assert.equal(await page.locator(".account-desktop-pane").count(), 0);
    await button("关闭面板").click();
    desktop = display;
  }
  await poll("B");
  assert.equal(await page.locator(".account-desktop-pane").count(), 0);
  managed = false;

  // Reopening the same standalone ID supersedes the previous probe. Even
  // an explicit exit from that probe cannot close the replacement.
  credentials = { status: 410, body: "exited" };
  const oldExit = await delay("vnc-credentials", selectAccount);
  credentials = failure;
  await button("新标签页").click();
  await button("新标签页").and(page.locator("button:enabled")).waitFor();
  await oldExit();
  assert.ok(await pane.isVisible());
  await pollWithPreferences("A");
  await pollWithPreferences("B");

  await choose.click();
  await button("Firefox").click();
  await button("仅保存默认内核").click();
  await modal.waitFor({ state: "hidden" });
  await choose.click();
  await button("Chromium").click();
  const shared = await delay("engine", () => button("打开共享浏览器 · Chromium").click());
  await pollWithPreferences("A");
  await shared();
  assert.ok(!calls.includes("new"));
  assert.match(await choose.innerText(), /Chromium/);
  await pollWithPreferences("B");
  assert.match(await choose.innerText(), /Firefox/);
  await pollWithPreferences("A");
  const newTab = await delay("new", () => button("打开浏览器").click());
  await poll("B");
  await selectAccount();
  await pane.waitFor();
  await newTab();
  assert.ok(await pane.isVisible());

  const retry = await delay("open", () => button("新标签页").click());
  offline = true;
  await poll("B");
  await button("重新连接工作台").waitFor();
  assert.ok(await choose.isDisabled());
  offline = false;
  await poll("B");
  await choose.click();
  await retry();
  assert.ok(await modal.isVisible());
  assert.equal(await pane.count(), 0);
  assert.deepEqual(errors, []);
  console.log("PASS agent browser lifetime, delayed responses, scoped defaults, reconnect and live privacy");
} catch (error) {
  console.error(errors, calls, (await page.locator("body").innerText()).slice(-520));
  throw error;
} finally {
  await browser.close();
}
