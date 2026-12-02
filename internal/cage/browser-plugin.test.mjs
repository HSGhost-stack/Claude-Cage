import assert from "node:assert/strict";
import test from "node:test";
import { mkdtemp, readdir, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { PluginBrowser, PluginCookies, clipboardReadGuard, pluginBrowserURL } from "./browser-plugin.mjs";

const keyA = "a".repeat(24), keyB = "b".repeat(24);

function fakeBrowser() {
  const calls = [], jars = new Map();
  let contexts = 0, targets = 0;
  const cdp = async (method, params) => {
    calls.push([method, params]);
    if (method === "Target.createBrowserContext") return { browserContextId: "ctx" + ++contexts };
    if (method === "Target.createTarget") return { targetId: "tab" + ++targets };
    if (method === "Storage.setCookies") jars.set(params.browserContextId, params.cookies);
    if (method === "Storage.getCookies") return { cookies: jars.get(params.browserContextId) || [{ name: "sid", value: "for-" + params.browserContextId, domain: "auth.vendor.com", path: "/", secure: true, session: false, size: 1 }] };
    return {};
  };
  return { cdp, calls, jars };
}

test("each credential has its own profile; a bound one goes through its route; forget removes it", async t => {
  const directory = await mkdtemp(join(tmpdir(), "plugin-profiles-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const { cdp, calls, jars } = fakeBrowser();
  const proxies = [];
  const browser = new PluginBrowser(cdp, new PluginCookies(directory), { navigateWait: 1, proxy: async route => {
    const proxy = { options: { proxyServer: "socks5://127.0.0.1:1", proxyBypassList: "<-loopback>" }, closed: false, route, close() { this.closed = true; } };
    proxies.push(proxy);
    return proxy;
  } });
  const activate = async () => "session";
  await browser.open(keyA, "https://auth.vendor.com/authorize?state=s", activate, { route: keyA });
  await browser.open(keyB, "https://auth.vendor.com/authorize", activate);
  const created = calls.filter(([method]) => method === "Target.createBrowserContext").map(([, params]) => params);
  assert.equal(created.length, 2, "two credentials, two profiles");
  assert.equal(created[0].proxyServer, "socks5://127.0.0.1:1");
  assert.equal(created[0].proxyBypassList, "<-loopback>", "local pages stay inside the namespace");
  assert.equal(created[1].proxyServer, undefined, "following the environment uses the browser's own way out");
  const marked = browser.tab({ targetId: "tab1", url: "http://localhost:1455/cb?code=x", title: "secret" });
  assert.equal(marked.routeScoped, true);
  // Protected as sign-in tabs are: no cookies, the origin and a fixed title only.
  assert.equal(marked.login, true);
  assert.equal(marked.plugin, true);
  assert.equal(marked.url, "http://localhost:1455");
  assert.equal(marked.title, "插件授权");
  const { browserCookies } = await import("./browser-cookies.mjs");
  await assert.rejects(browserCookies(cdp, "s", marked, { mode: "details", scope: "all" }), /Cookie/);
  assert.equal(browser.tab({ targetId: "other", url: "https://example.com/" }).routeScoped, undefined);
  // The same credential again reuses its profile.
  await browser.open(keyA, "http://127.0.0.1:8080/start", activate, { route: keyA });
  assert.equal(calls.filter(([method]) => method === "Target.createBrowserContext").length, 2);
  // Closing its last tab keeps its cookies for next time, and only its own.
  await browser.targetClosed("tab1");
  await browser.targetClosed("tab3");
  assert.equal(proxies[0].closed, true);
  await browser.open(keyA, "https://auth.vendor.com/", activate, { route: keyA });
  const restored = [...jars.values()].find(cookies => cookies.some(cookie => cookie.value === "for-ctx1"));
  assert.ok(restored, "A's cookies came back to A");
  assert.ok(!restored.some(cookie => cookie.value === "for-ctx2"), "B's cookies never reach A");
  assert.equal(restored[0].url, "https://auth.vendor.com/", "a host-only cookie stays host-only");
  // Forget: the profile is closed without saving, and its file is gone.
  await browser.forget(keyA);
  assert.ok(!(await readdir(directory)).includes(keyA));
  await browser.forget(keyA);
});

test("only https pages or local ports open, and keys and routes are checked", async () => {
  const { cdp } = fakeBrowser();
  const browser = new PluginBrowser(cdp, new PluginCookies(await mkdtemp(join(tmpdir(), "plugin-profiles-"))), { navigateWait: 1, proxy: async () => ({ close() {} }) });
  for (const bad of ["http://example.com/", "http://localhost/", "file:///etc/passwd", "https://u:p@example.com/", "javascript:alert(1)", "chrome://settings"]) {
    assert.equal(pluginBrowserURL(bad), null, bad);
    await assert.rejects(browser.open(keyA, bad, async () => "s"));
  }
  assert.ok(pluginBrowserURL("http://localhost:1455/cb"));
  await assert.rejects(browser.open("nope", "https://example.com/", async () => "s"));
  await assert.rejects(browser.open(keyA, "https://example.com/", async () => "s", { route: "nope" }), /出口/);
});

test("a credential moved to another way out starts with a fresh profile", async t => {
  const directory = await mkdtemp(join(tmpdir(), "plugin-profiles-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const { cdp, calls } = fakeBrowser();
  const cookies = new PluginCookies(directory);
  const browser = new PluginBrowser(cdp, cookies, { navigateWait: 1, proxy: async () => ({ options: { proxyServer: "socks5://127.0.0.1:1" }, close() {} }) });
  await browser.open(keyA, "https://auth.vendor.com/", async () => "s", { route: keyB });
  await browser.targetClosed("tab1");
  assert.ok((await cookies.load(keyA)).length, "the session was kept for the same way out");
  await browser.open(keyA, "https://auth.vendor.com/", async () => "s", { route: keyB });
  // Now without the route: the old session is gone, not carried over.
  await browser.open(keyA, "https://auth.vendor.com/", async () => "s");
  assert.deepEqual(await cookies.load(keyA), []);
  const restores = calls.filter(([method]) => method === "Storage.setCookies");
  assert.equal(restores.length, 1, "cookies were restored only for the same route");
});

const pause = ms => new Promise(resolve => setTimeout(resolve, ms));

test("round 5/6: the clipboard marker says open while a credential's tab is open, closed for a while after, then goes; the profile downloads nothing", async t => {
  const directory = await mkdtemp(join(tmpdir(), "plugin-profiles-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const { existsSync, readFileSync, writeFileSync } = await import("node:fs");
  const marker = join(directory, ".cage-plugin-tabs");
  const state = () => existsSync(marker) ? readFileSync(marker, "utf8").trim() : "none";
  const { cdp, calls } = fakeBrowser();
  let seenWhileOpening;
  const browser = new PluginBrowser(cdp, new PluginCookies(directory), { navigateWait: 1, proxy: async () => ({ close() {} }), marker, linger: 40 });
  // A marker left by an earlier run is closed at start, then goes.
  writeFileSync(marker, "open\n");
  browser.mark();
  assert.equal(state(), "closed");
  await pause(80);
  assert.equal(state(), "none");
  await browser.open(keyA, "https://auth.vendor.com/", async () => { seenWhileOpening = state(); return "s"; });
  assert.equal(seenWhileOpening, "open", "written before the tab shows");
  assert.equal(state(), "open", "kept while the tab is open");
  const deny = calls.find(([method]) => method === "Browser.setDownloadBehavior");
  assert.deepEqual(deny?.[1], { behavior: "deny", browserContextId: "ctx1" });
  const order = calls.map(([method]) => method);
  assert.ok(order.indexOf("Browser.setDownloadBehavior") < order.indexOf("Target.createTarget"), "denied before any page loads");
  await browser.open(keyB, "https://auth.vendor.com/", async () => "s");
  await browser.targetClosed("tab1");
  assert.equal(state(), "open", "another credential's tab is still open");
  await browser.targetClosed("tab2");
  assert.equal(state(), "closed", "closed at once with the last tab");
  // A tab opening again while it lingers makes it open, and it stays.
  await browser.open("c".repeat(24), "https://auth.vendor.com/", async () => "s");
  await pause(80);
  assert.equal(state(), "open");
  await browser.targetClosed("tab3");
  assert.equal(state(), "closed");
  await pause(80);
  assert.equal(state(), "none", "gone after lingering");
  // A failed open leaves no tab open: closed, then gone.
  const failing = new PluginBrowser(async method => { if (method === "Target.createTarget") throw new Error("x"); return method === "Target.createBrowserContext" ? { browserContextId: "c" } : {}; },
    new PluginCookies(directory), { navigateWait: 1, marker, linger: 20 });
  await assert.rejects(failing.open(keyA, "https://auth.vendor.com/", async () => "s"));
  assert.notEqual(state(), "open");
  // A marker that cannot be written keeps the tab from opening at all.
  const unwritable = new PluginBrowser(cdp, new PluginCookies(directory), { navigateWait: 1, marker: join(directory, "missing", "marker") });
  const before = calls.length;
  await assert.rejects(unwritable.open(keyA, "https://auth.vendor.com/", async () => "s"));
  assert.equal(calls.slice(before).some(([method]) => method === "Target.createTarget"), false);
});

test("round 6: a profile whose disposal fails keeps its tabs as plugin tabs, and the marker open", async t => {
  const directory = await mkdtemp(join(tmpdir(), "plugin-profiles-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const { existsSync, readFileSync } = await import("node:fs");
  const marker = join(directory, ".cage-plugin-tabs");
  const state = () => existsSync(marker) ? readFileSync(marker, "utf8").trim() : "none";
  const { cdp: base } = fakeBrowser();
  let failDispose = true;
  const cdp = async (method, params) => {
    if (method === "Target.disposeBrowserContext" && failDispose) throw new Error("busy");
    return base(method, params);
  };
  const browser = new PluginBrowser(cdp, new PluginCookies(directory), { navigateWait: 1, proxy: async () => ({ close() {} }), marker, linger: 20 });
  await browser.open(keyA, "https://auth.vendor.com/", async () => "s");
  await browser.forget(keyA);
  assert.equal(browser.tab({ targetId: "tab1", url: "https://auth.vendor.com/x" }).plugin, true, "still a plugin tab");
  assert.equal(state(), "open");
  // It stops counting when it closes.
  failDispose = false;
  await browser.targetClosed("tab1");
  assert.equal(state(), "closed");
  // A disposal that works lets the marker go on.
  await browser.open(keyB, "https://auth.vendor.com/", async () => "s");
  await browser.forget(keyB);
  assert.equal(state(), "closed");
});

test("round 6: no other page may read the clipboard from before a credential's tab opens until the marker goes", async t => {
  const directory = await mkdtemp(join(tmpdir(), "plugin-profiles-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const { cdp, calls } = fakeBrowser();
  const guards = [];
  const browser = new PluginBrowser(cdp, new PluginCookies(directory), { navigateWait: 1, proxy: async () => ({ close() {} }),
    marker: join(directory, "marker"), linger: 30, guard: async on => { guards.push([on, calls.length]); } });
  await browser.open(keyA, "https://auth.vendor.com/", async () => "s");
  assert.deepEqual(guards.map(([on]) => on), [true]);
  assert.equal(calls.slice(0, guards[0][1]).some(([method]) => method === "Target.createBrowserContext"), false, "up before the profile exists");
  assert.deepEqual([...browser.contextIds()], ["ctx1"]);
  await browser.open(keyB, "https://auth.vendor.com/", async () => "s");
  assert.equal(guards.length, 1, "once for all tabs");
  await browser.targetClosed("tab1");
  await browser.targetClosed("tab2");
  assert.equal(guards.length, 1, "kept while the marker lingers");
  await pause(60);
  assert.deepEqual(guards.map(([on]) => on), [true, false]);
  // A guard that cannot be put up keeps the tab from opening, and is tried
  // again next time.
  let fail = true;
  const strict = new PluginBrowser(cdp, new PluginCookies(directory), { navigateWait: 1, proxy: async () => ({ close() {} }),
    marker: join(directory, "marker2"), linger: 30, guard: async on => { if (on && fail) throw new Error("no"); } });
  const before = calls.length;
  await assert.rejects(strict.open(keyA, "https://auth.vendor.com/", async () => "s"));
  assert.equal(calls.slice(before).some(([method]) => method === "Target.createTarget"), false);
  fail = false;
  await strict.open(keyA, "https://auth.vendor.com/", async () => "s");
});

test("the clipboard guard uses only methods the browser has", async () => {
  // Only real CDP methods answer; Browser.getBrowserContexts does not exist and
  // made every plugin sign-in page fail at the guard stage.
  const known = new Set(["Target.getBrowserContexts", "Browser.setPermission", "Browser.resetPermissions"]);
  const calls = [];
  const cdp = async (method, params) => {
    if (!known.has(method)) throw new Error(`'${method}' wasn't found`);
    calls.push([method, params]);
    return method === "Target.getBrowserContexts" ? { browserContextIds: ["own", "audit", "other"] } : {};
  };
  const guard = clipboardReadGuard(cdp, new Set(["own"]), new Set(["audit"]));
  await guard(true);
  assert.deepEqual(calls.slice(1), [
    ["Browser.setPermission", { permission: { name: "clipboard-read" }, setting: "denied" }],
    ["Browser.setPermission", { permission: { name: "clipboard-read" }, setting: "denied", browserContextId: "other" }],
  ]);
  calls.length = 0;
  await guard(false);
  assert.deepEqual(calls.slice(1), [["Browser.resetPermissions", {}], ["Browser.resetPermissions", { browserContextId: "other" }]]);
});
