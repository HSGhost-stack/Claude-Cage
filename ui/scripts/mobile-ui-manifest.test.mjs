import assert from "node:assert/strict";
import { createHash, generateKeyPairSync, sign, verify } from "node:crypto";
import { gunzipSync } from "node:zlib";
import { mkdtemp, mkdir, readFile, writeFile } from "node:fs/promises";
import { existsSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { mobileManifest, referencedAssets, writeMobileManifest } from "./mobile-ui-manifest.mjs";
import { stageMobileUI } from "../../scripts/publish-mobile-ui.mjs";

async function build() {
  const dir = await mkdtemp(join(tmpdir(), "cage-mobile-ui-"));
  await mkdir(join(dir, "assets"));
  await writeFile(join(dir, "mobile.html"), '<script type="module" src="/assets/mobile-a1.js"></script><link rel="stylesheet" href="/assets/mobile-c3.css">');
  await writeFile(join(dir, "mobile-ui.json"), "stale");
  await writeFile(join(dir, "index.html"), '<script type="module" src="/assets/desktop-d4.js"></script>');
  await writeFile(join(dir, "assets/mobile-a1.js"), 'import{a}from"./shared-b2.js";const l=new URL("/assets/logo-e5.png",import.meta.url)');
  await writeFile(join(dir, "assets/shared-b2.js"), "export const a=1");
  await writeFile(join(dir, "assets/mobile-c3.css"), "body{background:url(/assets/bg-f6.svg)}");
  await writeFile(join(dir, "assets/desktop-d4.js"), 'import"./shared-b2.js"');
  await writeFile(join(dir, "assets/logo-e5.png"), "png");
  await writeFile(join(dir, "assets/bg-f6.svg"), "<svg/>");
  return dir;
}

test("lists the phone page and only what it loads", async () => {
  const dir = await build();
  const manifest = mobileManifest(dir, "0.2.13");
  assert.deepEqual(manifest.files.map(f => f.path),
    ["assets/bg-f6.svg", "assets/logo-e5.png", "assets/mobile-a1.js", "assets/mobile-c3.css", "assets/shared-b2.js", "mobile.html"]);
  const page = manifest.files.find(f => f.path === "mobile.html");
  assert.equal(page.sha256, createHash("sha256").update(await readFile(join(dir, "mobile.html"))).digest("hex"));
  assert.equal(manifest.app, "0.2.13");
});

test("signs the list with the release key, and drops a stale signature without one", async () => {
  const dir = await build();
  const { privateKey, publicKey } = generateKeyPairSync("ec", { namedCurve: "P-256" });
  const keyFile = join(dir, "release-key.pem");
  await writeFile(keyFile, privateKey.export({ type: "pkcs8", format: "pem" }));
  writeMobileManifest(dir, keyFile);
  const list = await readFile(join(dir, "mobile-ui.json"));
  const signature = await readFile(join(dir, "mobile-ui.sig"));
  assert.ok(verify("sha256", list, { key: publicKey, dsaEncoding: "der" }, signature));
  writeMobileManifest(dir, "");
  assert.equal(existsSync(join(dir, "mobile-ui.sig")), false);
});

test("names assets referenced by path or by sibling import", () => {
  assert.deepEqual(referencedAssets('a("/assets/x-1.js");import"./y-2.css";"../z.js"').sort(), ["x-1.js", "y-2.css"]);
});

test("stages a signed workbench for each compatibility floor without publishing stale or changed assets", async () => {
  const directory = await build();
  const feed = join(directory, "feed");
  const { publicKey, privateKey } = generateKeyPairSync("ec", { namedCurve: "P-256" });
  const manifest = mobileManifest(directory, "0.3.0");
  const entry = (pluginVersion, minCage) => {
    const raw = Buffer.from(JSON.stringify({ ...manifest, pluginVersion, minCage }));
    return { manifest: raw.toString("base64"), signature: sign("sha256", raw, privateKey).toString("base64") };
  };
  const stage = signed => stageMobileUI({ directory, feed, publicKey, entry: signed });
  const first = entry("1.0.1", "0.2.14");
  const second = entry("1.0.2", "0.2.14");
  const newest = entry("1.0.3", "0.3.0");
  stage(first);
  stage(second);
  const { name } = stage(newest);
  const packed = gunzipSync(await readFile(join(feed, name)));
  const expected = await Promise.all(manifest.files.map(f => readFile(join(directory, f.path))));
  assert.deepEqual(packed, Buffer.concat(expected));
  const index = JSON.parse(await readFile(join(feed, "index.json"), "utf8"));
  assert.deepEqual(index.releases, [newest, second]);
  assert.throws(() => stage(first), /pluginVersion/);
  assert.throws(() => stage({ ...newest, signature: first.signature }), /签名/);
  await writeFile(join(directory, "mobile.html"), "modified");
  assert.throws(() => stage(newest), /校验/);
});
