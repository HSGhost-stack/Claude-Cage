// Lists the files of the phone interface in a build, for Cage to give a
// paired phone (internal/workbench/mobile_ui.go): mobile.html and every
// asset it loads, directly or through another asset, with its size and
// SHA-256. With CAGE_MOBILE_UI_KEY naming the release key (a PEM file), it
// also signs the list, and the phone uses the computer's interface only
// when the signature is the release key's. Without it a stale signature is
// removed, so an unsigned build never pairs a new list with an old one.
import { createHash, createPrivateKey, sign } from "node:crypto";
import { existsSync, readFileSync, realpathSync, rmSync, statSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const defaultDirectory = fileURLToPath(new URL("../../internal/workbench/web/", import.meta.url));
const assetName = /^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$/;
const textFile = /\.(?:html|js|mjs|css)$/;

// referencedAssets names the assets a text file mentions: "assets/x" from a
// page or a style sheet, "./x" between files of the assets folder.
export function referencedAssets(text) {
  const names = new Set();
  for (const match of text.matchAll(/assets\/([A-Za-z0-9_][A-Za-z0-9_.-]*)/g)) names.add(match[1]);
  for (const match of text.matchAll(/["'`(]\.\/([A-Za-z0-9_][A-Za-z0-9_.-]*\.[A-Za-z0-9]+)/g)) names.add(match[1]);
  return [...names].filter(name => assetName.test(name));
}

export function mobileManifest(directory = defaultDirectory, version = "") {
  const listed = new Map();
  const pending = ["mobile.html"];
  while (pending.length) {
    const path = pending.pop();
    if (listed.has(path)) continue;
    const file = join(directory, path);
    if (!existsSync(file) || !statSync(file).isFile()) {
      if (path === "mobile.html") throw new Error("Missing mobile.html in the build");
      continue;
    }
    const bytes = readFileSync(file);
    listed.set(path, { path, size: bytes.length, sha256: createHash("sha256").update(bytes).digest("hex") });
    if (textFile.test(path)) {
      for (const name of referencedAssets(bytes.toString("utf8"))) pending.push("assets/" + name);
    }
  }
  const files = [...listed.values()].sort((a, b) => a.path < b.path ? -1 : a.path > b.path ? 1 : 0);
  const { pluginVersion, minCage } = JSON.parse(readFileSync(new URL("../../mobile/workbench.json", import.meta.url), "utf8"));
  return { version: 1, app: version, pluginVersion, minCage, files };
}

export function writeMobileManifest(directory = defaultDirectory, keyFile = process.env.CAGE_MOBILE_UI_KEY || "") {
  const versionFile = fileURLToPath(new URL("../../VERSION", import.meta.url));
  const version = existsSync(versionFile) ? readFileSync(versionFile, "utf8").trim() : "";
  const manifest = Buffer.from(JSON.stringify(mobileManifest(directory, version)) + "\n");
  writeFileSync(join(directory, "mobile-ui.json"), manifest);
  const signatureFile = join(directory, "mobile-ui.sig");
  rmSync(signatureFile, { force: true });
  if (keyFile) {
    const key = createPrivateKey(readFileSync(keyFile));
    writeFileSync(signatureFile, sign("sha256", manifest, { key, dsaEncoding: "der" }));
  }
  return JSON.parse(manifest).files.length;
}

if (process.argv[1] && realpathSync(resolve(process.argv[1])) === realpathSync(fileURLToPath(import.meta.url))) {
  const count = writeMobileManifest(process.argv[2] ? resolve(process.argv[2]) : defaultDirectory);
  console.log(`Listed ${count} phone interface files${process.env.CAGE_MOBILE_UI_KEY ? " (signed)" : ""}.`);
}
