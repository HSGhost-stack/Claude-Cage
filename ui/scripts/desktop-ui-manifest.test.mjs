import assert from "node:assert/strict";
import { generateKeyPairSync, sign } from "node:crypto";
import { mkdtempSync, mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { runInNewContext } from "node:vm";
import { desktopManifest } from "../../scripts/publish-desktop-ui.mjs";
import { stageMobileUI, stageWorkbenchUI } from "../../scripts/publish-mobile-ui.mjs";

test("desktop workbench includes lazy chunks, rejects cross-platform and mismatched entries", t => {
  const directory = mkdtempSync(join(tmpdir(), "cage-ui-pc-"));
  t.after(() => rmSync(directory, { recursive: true, force: true }));
  const assets = join(directory, "assets");
  mkdirSync(assets);
  writeFileSync(join(directory, "index.html"), '<head><script src="/desktop-ui/1.0.1/assets/start.js"></script></head>');
  writeFileSync(join(assets, "start.js"), 'import("./lazy.js")');
  writeFileSync(join(assets, "lazy.js"), "export default 1;");
  const config = { pluginVersion: "1.0.1", minCage: "0.2.15" };
  const manifest = desktopManifest(directory, "0.2.15", config);
  assert.deepEqual(manifest.files.map(file => file.path), ["assets/lazy.js", "assets/start.js", "index.html"]);
  assert.throws(() => desktopManifest(directory, "0.2.15", { ...config, pluginVersion: "1.0.2" }), /入口/);
  const { publicKey, privateKey } = generateKeyPairSync("ec", { namedCurve: "P-256" });
  const raw = Buffer.from(JSON.stringify(manifest));
  const entry = { manifest: raw.toString("base64"), signature: sign("sha256", raw, privateKey).toString("base64") };
  const opts = { entry, feed: join(directory, "desktop-ui"), directory, publicKey };
  assert.throws(() => stageMobileUI(opts), /平台/);
  assert.equal(stageWorkbenchUI(opts, true).pluginVersion, "1.0.1");
  writeFileSync(join(assets, "lazy.js"), "export default 2;");
  assert.throws(() => stageWorkbenchUI(opts, true), /校验/);
});

test("desktop boot failure falls back once, preserving the launch URL, and retries a newer release", () => {
  const code = readFileSync(new URL("../../internal/workbench/desktop_ui_boot.js", import.meta.url), "utf8");
  let failed;
  function load(release) {
    const jumps = [];
    const events = new EventTarget();
    let timeout;
    const location = { href: "http://localhost/?lang=zh#start", replace: url => jumps.push(url) };
    const document = { currentScript: { dataset: { release } }, querySelector: () => ({}) };
    const sessionStorage = { getItem: () => failed, setItem: (_, value) => { failed = value; } };
    runInNewContext(code, { URL, location, document, sessionStorage, window: events, setTimeout: f => { timeout = f; } });
    return { jumps, events, timeout };
  }
  const a = load("1.0.1");
  a.events.dispatchEvent(new Event("vite:preloadError"));
  a.events.dispatchEvent(new Event("cage-ui-failed"));
  assert.deepEqual(a.jumps, ["http://localhost/?lang=zh&cage-bundled=1#start"]);
  assert.equal(load("1.0.1").jumps.length, 1);
  const b = load("1.0.2");
  b.timeout();
  b.events.dispatchEvent(new Event("cage-ui-failed"));
  assert.deepEqual(b.jumps, []);
});
