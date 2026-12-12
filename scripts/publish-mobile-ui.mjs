// Build just the phone workbench, sign it and stage its independent feed
// in the plugins checkout. This script never publishes Git changes.
import { execFileSync } from "node:child_process";
import { createHash, createPrivateKey, createPublicKey, sign, verify } from "node:crypto";
import { existsSync, mkdirSync, readFileSync, renameSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { parseArgs } from "node:util";
import { gzipSync } from "node:zlib";
import { mobileManifest } from "../ui/scripts/mobile-ui-manifest.mjs";
import { isMainModule } from "./is-main-module.mjs";

const root = fileURLToPath(new URL("../", import.meta.url));
const release = /^(0|[1-9]\d{0,8})\.(0|[1-9]\d{0,8})\.(0|[1-9]\d{0,8})$/;
const digest = data => createHash("sha256").update(data).digest("hex");
const read = file => readFileSync(file, "utf8").trim();

function compare(a, b) {
  const x = a.split(".").map(Number), y = b.split(".").map(Number);
  return x[0] - y[0] || x[1] - y[1] || x[2] - y[2];
}

// As in the Windows release build, accept a PEM copied from a note.
export function signingKey(file) {
  const bytes = readFileSync(file);
  const text = bytes[0] === 255 && bytes[1] === 254 ? bytes.subarray(2).toString("utf16le") : bytes.toString("utf8");
  const m = text.match(/-----BEGIN ((?:EC )?PRIVATE KEY)-----([\s\S]*?)-----END \1-----/);
  if (!m) throw new Error("未找到签名私钥");
  const encoded = m[2].replace(/\s+/g, "");
  if (!/^[A-Za-z0-9+/]+=*$/.test(encoded)) throw new Error("私钥格式无效");
  return createPrivateKey("-----BEGIN " + m[1] + "-----\n" + encoded.match(/.{1,64}/g).join("\n") + "\n-----END " + m[1] + "-----\n");
}

function verified(entry, publicKey, desktop) {
  const raw = Buffer.from(entry.manifest, "base64");
  if (!verify("sha256", raw, publicKey, Buffer.from(entry.signature, "base64"))) throw new Error("工作台签名与 Cage 内置公钥不匹配");
  const m = JSON.parse(raw);
  if ((m.target ?? "") !== (desktop ? "desktop" : "")) throw new Error("工作台目标平台不匹配");
  if (m.version !== 1 || !release.test(m.pluginVersion) || !release.test(m.minCage) || !Array.isArray(m.files)) {
    throw new Error("工作台清单缺少有效的插件版本或最低 Cage 版本");
  }
  return m;
}

// A release for a newer API must leave a working release for every older
// compatibility floor. Never rewrite an already published plugin version.
export function stageMobileUI(options) {
  return stageWorkbenchUI(options, false);
}

export function stageWorkbenchUI({ directory, feed, publicKey, entry }, desktop) {
  const manifest = verified(entry, publicKey, desktop);
  const html = desktop ? "index.html" : "mobile.html";
  const { pluginVersion, minCage, files } = manifest;
  if (!release.test(manifest.app) || compare(manifest.app, minCage) < 0) throw new Error("构建所用的 Cage 版本低于工作台的最低版本");
  if (!files.some(f => f.path === html) || files.length > 512) throw new Error("工作台缺少入口或文件过多");
  let total = 0;
  const seen = new Set();
  const bytes = files.map(f => {
    const allowed = f.path === html || /^assets\/[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$/.test(f.path) || (desktop && ["cage.png", "cage.svg"].includes(f.path));
    if (!allowed || f.path.includes("..") || seen.has(f.path)) {
      throw new Error("工作台文件路径无效");
    }
    seen.add(f.path);
    const data = readFileSync(join(directory, f.path));
    total += data.length;
    if (!data.length || data.length > 4 << 20 || total > 48 << 20 || data.length !== f.size || digest(data) !== f.sha256) {
      throw new Error("工作台文件校验失败或超出大小限制 " + f.path);
    }
    return data;
  });
  const file = join(feed, "index.json");
  const index = existsSync(file) ? JSON.parse(read(file)) : { version: 1, releases: [] };
  if (index.version !== 1 || !Array.isArray(index.releases)) throw new Error("工作台插件索引无效");
  const keep = index.releases.filter(previous => {
    const old = verified(previous, publicKey, desktop);
    if (compare(old.pluginVersion, pluginVersion) >= 0 && previous.manifest !== entry.manifest) {
      throw new Error("请先提高工作台 pluginVersion，再发布新版本");
    }
    return old.minCage !== minCage;
  });
  const releases = [entry, ...keep];
  const next = JSON.stringify({ version: 1, releases }, null, 2) + "\n";
  const bundle = gzipSync(Buffer.concat(bytes), { level: 9 });
  if (bundle.length > 20 << 20 || releases.length > 128 || Buffer.byteLength(next) > 2 << 20) throw new Error("工作台插件或索引过大");
  const name = digest(Buffer.from(entry.manifest, "base64")) + ".gz";
  mkdirSync(feed, { recursive: true });
  // A published index may still be cached. Keep its content-addressed
  // packages and put the new package in place before replacing the index.
  writeFileSync(join(feed, name), bundle);
  writeFileSync(file + ".tmp", next);
  renameSync(file + ".tmp", file);
  return { name, pluginVersion, minCage };
}

if (isMainModule(import.meta.url)) {
  const { values } = parseArgs({ options: { repo: { type: "string" }, key: { type: "string" }, from: { type: "string" } } });
  if (!values.repo || Boolean(values.from) === Boolean(values.key)) {
    throw new Error("用法：node scripts/publish-mobile-ui.mjs --repo <插件仓库> (--key <签名私钥> | --from <已签名的 web 目录>)");
  }
  const repo = resolve(values.repo);
  if (!existsSync(join(repo, "scripts", "build.py")) || !existsSync(join(repo, "index.json"))) throw new Error("--repo 应指向 cage-plugins 仓库根目录");
  const source = read(join(root, "internal/appupdate/catalog/catalog.go"));
  const publicKey = createPublicKey(source.match(/var UpdateKey = `([^`]*)`/)[1]);
  const directory = values.from ? resolve(values.from) : join(root, "mobile/.build/resources/mobile-ui");
  let raw, signature;
  if (values.from) {
    raw = readFileSync(join(directory, "mobile-ui.json"));
    signature = readFileSync(join(directory, "mobile-ui.sig"));
  } else {
    execFileSync(process.execPath, ["mobile/build-ui.mjs"], { cwd: root, stdio: "inherit" });
    raw = Buffer.from(JSON.stringify(mobileManifest(directory, read(join(root, "VERSION")))) + "\n");
    signature = sign("sha256", raw, signingKey(values.key));
  }
  const entry = { manifest: raw.toString("base64"), signature: signature.toString("base64") };
  const result = stageMobileUI({ directory, feed: join(repo, "mobile-ui"), publicKey, entry });
  console.log("已生成手机工作台 " + result.pluginVersion + "，支持 Cage " + result.minCage + " 及以上。请检查插件仓库 mobile-ui/ 并提交发布。");
}
