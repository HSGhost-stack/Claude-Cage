import test from "node:test";
import { syncBuiltinESMExports } from "node:module";
import assert from "node:assert/strict";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { nativeTabHomes, restoreStartupHome, saveHomepage, startupHomeAllowed } from "./browser-homepage.mjs";

test("rechecking the same saved homepage leaves the file untouched", t => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "cage-homepage-"));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  const file = path.join(dir, "homepage.json");
  saveHomepage(file, "https://example.test/");
  fs.utimesSync(file, 100, 100);
  saveHomepage(file, "https://example.test/");
  assert.equal(fs.statSync(file).mtimeMs, 100000);
  saveHomepage(file, "https://other.test/");
  assert.equal(JSON.parse(fs.readFileSync(file)).url, "https://other.test/");
  assert.deepEqual(fs.readdirSync(dir), ["homepage.json"]);
});

test("a full disk while writing a new homepage preserves the previous file", t => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "cage-homepage-full-"));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  const file = path.join(dir, "homepage.json");
  saveHomepage(file, "https://old.example/");
  const write = t.mock.method(fs, "writeFileSync", () => {
    throw Object.assign(new Error("disk full"), {code:"ENOSPC"});
  });
  syncBuiltinESMExports();
  try { assert.throws(() => saveHomepage(file, "https://new.example/"), {code:"ENOSPC"}); }
  finally { write.mock.restore(); syncBuiltinESMExports(); }
  assert.deepEqual(fs.readdirSync(dir), ["homepage.json"]);
  assert.equal(JSON.parse(fs.readFileSync(file)).url, "https://old.example/");
});

test("startup only opens a blank tab or a failed homepage after network checks", () => {
  const home = "https://example.org/";
  const blank = { url: "about:blank" };
  const failed = { url: "chrome-error://chromewebdata/", unreachableUrl: home };
  assert.ok(startupHomeAllowed(blank, home, blank));
  assert.ok(startupHomeAllowed({ url: "chrome://newtab/" }, home, blank));
  assert.ok(startupHomeAllowed({ url: home }, home, failed));
  assert.equal(startupHomeAllowed({ url: home }, home, { url: home }), false);
  assert.equal(startupHomeAllowed(blank, home, { url: home + "form" }), false);
  assert.equal(startupHomeAllowed(blank, home, { ...blank, parentId: "other" }), false);
  assert.equal(startupHomeAllowed(blank, home, { ...blank, unreachableUrl: home + "user" }), false);
  assert.equal(startupHomeAllowed({ url: home + "form" }, home, failed), false);
  for (const flag of ["login", "plugin", "routeScoped", "incognito", "openerId"])
    assert.equal(startupHomeAllowed({ ...blank, [flag]: true }, home, blank), false);
});

const home = "https://example.org/";
const nativeURL = "chrome://new-tab-page-third-party/";
function nativeTabs() {
  const state = {
    targets: new Map([["tab", { url: nativeURL }]]), startupHomes: new Set(), home: () => home,
    frame: { id: "frame", url: nativeURL }, navigated: [], delays: [], reads: 0,
    async session(id) { return id; },
    async cdp(method, params, id) {
      if (method === "Page.getFrameTree") {
        state.reads++;
        state.onRead?.();
        return { frameTree: { frame: state.frame } };
      }
      assert.equal(method, "Page.navigate");
      assert.equal(params.url, home);
      state.navigated.push(id);
      return state.navigate?.(id) || {};
    },
    async wait(ms, _, { signal }) {
      state.delays.push(ms);
      await state.onDelay?.(signal);
    },
  };
  return Object.assign(state, nativeTabHomes(state));
}

test("native new tabs retry timeouts and errorText with a fresh main frame and one job per tab", async () => {
  const tabs = nativeTabs();
  tabs.navigate = () => {
    if (tabs.navigated.length === 1) throw new Error("Browser command timed out: Page.navigate");
    if (tabs.navigated.length === 2) return { errorText: "net::ERR_FAILED" };
  };
  tabs.onDelay = () => tabs.update("tab");
  const pending = tabs.update("tab");
  tabs.update("tab");
  await pending;
  await tabs.update("tab");
  assert.deepEqual(tabs.delays, [250, 750]);
  assert.equal(tabs.reads, 3);
  assert.deepEqual(tabs.navigated, ["tab", "tab", "tab"]);
});

test("provisional new-tab navigation waits for a native main-frame commit without overriding a manual navigation", async () => {
  for (const destination of [nativeURL, "https://user.test/", "about:blank"]) {
    const tabs = nativeTabs();
    tabs.targets.set("tab", { url: "chrome://newtab/" });
    const initial = tabs.update("tab");
    tabs.navigating("tab", "tab", "https://provider.test/");
    await initial;
    await tabs.update("tab");
    assert.deepEqual(tabs.navigated, []);
    tabs.targets.set("tab", { url: "" });
    await tabs.update("tab");
    await tabs.update("tab", { id: "tab", url: destination });
    tabs.targets.set("tab", { url: nativeURL });
    await tabs.update("tab");
    assert.deepEqual(tabs.navigated, destination === nativeURL ? ["tab"] : []);
  }
});

test("failed native redirects have a finite budget even when Chromium repeats discovery", async () => {
  const tabs = nativeTabs();
  tabs.navigate = () => ({ errorText: "net::ERR_FAILED" });
  await assert.rejects(tabs.update("tab"), /ERR_FAILED/);
  await tabs.update("tab");
  assert.deepEqual(tabs.delays, [250, 750, 1800]);
  assert.equal(tabs.navigated.length, 4);
});

test("a delayed native redirect neither blocks a different tab nor survives a user navigation or close", async () => {
  for (const action of ["cancel", "forget", "navigating", "shutdown"]) {
    const tabs = nativeTabs();
    let entered;
    const waiting = new Promise(resolve => { entered = resolve; });
    tabs.onDelay = signal => new Promise((_, reject) => {
      signal.addEventListener("abort", () => reject(signal.reason), { once: true });
      entered(signal);
    });
    tabs.navigate = id => id === "tab" ? { errorText: "timeout" } : {};
    const pending = tabs.update("tab");
    const signal = await waiting;
    tabs.navigating("tab", "child", "https://frame.test");
    tabs.navigating("tab", "frame", home);
    assert.ok(!signal.aborted);
    tabs.targets.set("other", { url: "chrome://newtab/" });
    await tabs.update("other");
    tabs[action]("tab", "frame", "https://user.test/");
    assert.ok(signal.aborted, action);
    await pending;
    assert.deepEqual(tabs.navigated, ["tab", "other"]);
  }
});

test("startup, protected tabs, popups and user pages never receive a native redirect", async () => {
  for (const change of ["startup", "login", "routeScoped", "plugin", "incognito", "openerId", "user", "frame", "cancel", "closed"]) {
    const tabs = nativeTabs();
    const alter = () => {
      if (change === "startup") tabs.startupHomes.add("tab");
      else if (change === "user") tabs.targets.get("tab").url = "https://user.test/";
      else if (change === "frame") tabs.frame.url = "https://user.test/";
      else if (change === "cancel") tabs.cancel("tab");
      else if (change === "closed") tabs.targets.delete("tab");
      else tabs.targets.get("tab")[change] = true;
    };
    tabs.onRead = alter;
    await tabs.update("tab");
    assert.deepEqual(tabs.navigated, [], change);
    assert.deepEqual(tabs.delays, [], change);
  }
});

test("a retry stops when the target has changed during backoff", async () => {
  const tabs = nativeTabs();
  tabs.navigate = () => { throw new Error("timeout"); };
  tabs.onDelay = () => {
    tabs.targets.set("tab", { url: "https://user.test/" });
    tabs.update("tab");
    tabs.targets.set("tab", { url: nativeURL });
    tabs.update("tab");
  };
  await tabs.update("tab");
  assert.deepEqual(tabs.navigated, ["tab"]);
});

function startup() {
  const state = {
    pending: new Set(["tab"]), targets: new Map([["tab", { url: "about:blank" }]]),
    activeId: "tab", active: () => state.activeId, session: async () => "sid",
    changed: () => state.updates++, updates: 0, navigations: 0, reads: 0,
    frame: { url: "about:blank" },
    async cdp(method, params, sid) {
      assert.equal(sid, "sid");
      if (method === "Page.getFrameTree") {
        state.reads++;
        state.onRead?.();
        return { frameTree: { frame: state.frame } };
      }
      assert.equal(method, "Page.navigate");
      assert.deepEqual(params, { url: home });
      assert.ok(state.pending.has("tab"));
      state.navigations++;
      return state.navigate?.() || {};
    },
  };
  return state;
}

test("startup navigation keeps the marker on CDP rejection or errorText and consumes it once on success", async () => {
  const state = startup();
  const restore = () => restoreStartupHome("tab", home, state);
  state.navigate = () => { throw new Error("timeout"); };
  await assert.rejects(restore, /timeout/);
  state.navigate = () => ({ errorText: "net::ERR_FAILED" });
  await assert.rejects(restore, /ERR_FAILED/);
  assert.equal(state.updates, 0);
  state.targets.set("tab", { url: home });
  state.frame = { url: "chrome-error://chromewebdata/", unreachableUrl: home };
  state.navigate = null;
  await restore();
  await restore();
  assert.equal(state.pending.size, 0);
  assert.deepEqual([state.reads, state.navigations, state.updates], [3, 3, 1]);
});

test("a retry rechecks the main frame, active target and identity after asynchronous CDP reads", async () => {
  for (const change of ["user", "healthy", "inactive", "closed", "login", "plugin", "openerId", "incognito", "routeScoped"]) {
    const state = startup();
    state.frame = null;
    await assert.rejects(restoreStartupHome("tab", home, state), /main frame/);
    assert.ok(state.pending.has("tab"));
    state.frame = { url: "about:blank" };
    state.onRead = () => {
      if (change === "user") state.frame.url = home + "form";
      else if (change === "healthy") {
        state.targets.set("tab", { url: home });
        state.frame.url = home;
      } else if (change === "inactive") state.activeId = "elsewhere";
      else if (change === "closed") state.pending.clear();
      else state.targets.get("tab")[change] = true;
    };
    await restoreStartupHome("tab", home, state);
    assert.equal(state.navigations, 0, change);
    assert.equal(state.pending.has("tab"), change === "inactive", change);
  }
});
