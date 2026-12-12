// Build just the desktop page. A version-specific Vite base keeps earlier
// windows' dynamic imports valid after a later release is activated.
import { execFileSync } from "node:child_process";
import { createHash, createPublicKey, sign } from "node:crypto";
import { existsSync, mkdtempSync, readdirSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { parseArgs } from "node:util";
import { isMainModule } from "./is-main-module.mjs";
import { signingKey, stageWorkbenchUI } from "./publish-mobile-ui.mjs";

const root = fileURLToPath(new URL("../", import.meta.url));
const read = file => readFileSync(file, "utf8").trim();

export function desktopManifest(directory, app, { pluginVersion, minCage }) {
  const paths = ["index.html", ...readdirSync(join(directory, "assets")).map(name => "assets/" + name)];
  for (const name of ["cage.png", "cage.svg"]) if (existsSync(join(directory, name))) paths.push(name);
  const base = "/desktop-ui/" + pluginVersion + "/";
  const html = read(join(directory, "index.html"));
  if (!html.includes("<head>") || !html.includes('src="' + base + "assets/")) throw new Error("桌面工作台入口没有使用对应版本的资源目录");
  for (const [, path] of html.matchAll(/<(?:script|link)\b[^>]*\b(?:src|href)=["']([^"']+)["']/gi)) {
    if (!path.startsWith(base) || !paths.includes(path.slice(base.length))) throw new Error("桌面工作台入口资源缺失或版本不匹配 " + path);
  }
  const files = paths.sort().map(path => {
    const bytes = readFileSync(join(directory, path));
    return { path, size: bytes.length, sha256: createHash("sha256").update(bytes).digest("hex") };
  });
  return { version: 1, target: "desktop", app, pluginVersion, minCage, files };
}

if (isMainModule(import.meta.url)) {
  const { values } = parseArgs({ options: { repo: { type: "string" }, key: { type: "string" } } });
  if (!values.repo || !values.key) throw new Error("用法：node scripts/publish-desktop-ui.mjs --repo <插件仓库> --key <签名私钥>");
  const repo = resolve(values.repo);
  if (!existsSync(join(repo, "scripts", "build.py")) || !existsSync(join(repo, "index.json"))) throw new Error("--repo 应指向 cage-plugins 仓库根目录");
  const config = JSON.parse(read(join(root, "internal/workbench/desktop_ui.json")));
  const publicKey = createPublicKey(read(join(root, "internal/appupdate/catalog/catalog.go")).match(/var UpdateKey = `([^`]*)`/)[1]);
  const directory = mkdtempSync(join(tmpdir(), "cage-desktop-ui-"));
  try {
    const run = args => execFileSync(process.execPath, args, { cwd: join(root, "ui"), stdio: "inherit" });
    run(["scripts/prepare-vnc.mjs"]);
    run(["scripts/prepare-xterm.mjs"]);
    run(["node_modules/vite/bin/vite.js", "build", "--mode", "desktop-plugin", "--base", "/desktop-ui/" + config.pluginVersion + "/", "--outDir", directory]);
    const raw = Buffer.from(JSON.stringify(desktopManifest(directory, read(join(root, "VERSION")), config)) + "\n");
    const entry = { manifest: raw.toString("base64"), signature: sign("sha256", raw, signingKey(values.key)).toString("base64") };
    const result = stageWorkbenchUI({ directory, feed: join(repo, "desktop-ui"), publicKey, entry }, true);
    console.log("已在本地生成桌面工作台 " + result.pluginVersion + "，最低 Cage 版本为 " + result.minCage);
  } finally {
    rmSync(directory, { recursive: true, force: true });
  }
}
