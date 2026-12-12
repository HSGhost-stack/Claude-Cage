import test from "node:test";
import assert from "node:assert/strict";
import { desktopPackages, installedDesktops, requestDesktopUpdate } from "./environment-desktops.mjs";

test("versions follow registered packages, deduplicate windows and isolate unavailable adapters", async () => {
  const agents = [{ id: "base", builtin: true, desktop_title: "Base Desktop", capabilities: ["desktop"] }];
  const page = { kind: "desktop-app", plugin: "editor", app: { id: "runner", title: "Lumen" } };
  const pages = [page, { ...page }, { ...page, plugin: "missing" }, { ...page, plugin: "offline" }, { kind: "card" }];
  assert.deepEqual(desktopPackages(agents, pages, false).map(x => x.path), [
    "/desktop-apps/editor/runner", "/desktop-apps/missing/runner", "/desktop-apps/offline/runner",
  ]);
  const rows = await installedDesktops(desktopPackages(agents, pages), async path => {
    if (path.includes("offline")) throw new Error();
    return { installed: !path.includes("missing"), version: "1" };
  });
  assert.deepEqual(rows.map(row => row.title), ["Base Desktop", "Lumen"]);
  assert.equal(rows[1].status, "/desktop-apps/editor/runner/status");
  assert.deepEqual(desktopPackages([], []), []);
});

test("both update buttons check live state and only authorize a confirmed restart", async () => {
  const path = "/desktop-apps/editor/runner";
  const desktop = { path, status: path + "/status", state: { running: false }, title: "Lumen" };
  const calls = [];
  let snapshot = { installed: true, running: true };
  const request = async (url, body) => {
    calls.push([url, body]);
    return body ? { id: "job" } : snapshot;
  };
  const tr = key => key;
  const no = () => assert.fail("nothing is running");
  assert.equal(await requestDesktopUpdate(desktop, request, () => false, tr), null);
  assert.deepEqual(calls.splice(0), [[desktop.status, undefined]]);
  await requestDesktopUpdate(desktop, request, () => true, tr);
  assert.deepEqual(calls.splice(0), [[desktop.status, undefined], [path + "/update", { restart_running: true }]]);
  snapshot = { installed: true, running: false };
  await requestDesktopUpdate({ ...desktop, state: { running: true } }, request, no, tr);
  assert.deepEqual(calls.splice(0), [[desktop.status, undefined], [path + "/update", {}]]);
  snapshot = { installed: true, running: false, any_running: true };
  await requestDesktopUpdate({ ...desktop, native: true, status: path }, request, () => false, tr);
  assert.deepEqual(calls.splice(0), [[path + "?fresh=true", undefined]]);
  for (snapshot of [null, { installed: false }, { installed: true, busy: true }]) {
    await assert.rejects(requestDesktopUpdate(desktop, request, no, tr));
    assert.deepEqual(calls.splice(0), [[desktop.status, undefined]]);
  }
});
