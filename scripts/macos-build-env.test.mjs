import assert from "node:assert/strict";
import { spawn, spawnSync } from "node:child_process";
import { existsSync } from "node:fs";
import { chmod, copyFile, mkdir, mkdtemp, readFile, readdir, realpath, rename, rm, stat, writeFile } from "node:fs/promises";
import os from "node:os";
import path from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const envScript = path.join(repoRoot, "scripts", "macos-build-env.sh");
const bashPath = process.platform === "darwin" ? "/bin/bash" : "bash";

async function createFixture(t, { sdks = [], xcrunScript }) {
  const root = await mkdtemp(path.join(await realpath(os.tmpdir()), "cage-macos-build-env-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  const binDir = path.join(root, "bin");
  const sdkDir = path.join(root, "SDKs");
  const workDir = path.join(root, "work");
  await mkdir(binDir, { recursive: true });
  await mkdir(sdkDir, { recursive: true });
  await mkdir(workDir, { recursive: true });
  for (const name of sdks) {
    await mkdir(path.join(sdkDir, name), { recursive: true });
  }
  const xcrunPath = path.join(binDir, "xcrun");
  await writeFile(xcrunPath, `#!/bin/sh\n${xcrunScript}\n`);
  await chmod(xcrunPath, 0o755);
  return { root, binDir, sdkDir, workDir };
}

function runCheck(fixture, options) {
  return spawnSync(...checkCommand(fixture, options));
}

function runCheckAsync(fixture, options) {
  const [file, args, spawnOptions] = checkCommand(fixture, options);
  return new Promise((resolve, reject) => {
    const child = spawn(file, args, spawnOptions);
    let stdout = "";
    let stderr = "";
    child.stdout.setEncoding("utf8").on("data", (d) => (stdout += d));
    child.stderr.setEncoding("utf8").on("data", (d) => (stderr += d));
    child.on("error", reject);
    child.on("close", (status) => resolve({ status, stdout, stderr }));
  });
}

function checkCommand({ binDir, sdkDir, workDir }, { env = {}, extraRoots = [] } = {}) {
  const roots = [sdkDir, ...extraRoots].map((r) => JSON.stringify(r)).join(" ");
  const command = [
    "set -euo pipefail",
    `source ${JSON.stringify(envScript)}`,
    `macos_sdk_roots() { printf '%s\\n' ${roots}; }`,
    "macos_check_toolchain",
    'printf "SELECTED_SDKROOT=%s\\n" "${SDKROOT:-}"',
    'for flag in ${swift_flags[@]+"${swift_flags[@]}"}; do printf "SWIFT_FLAG=%s\\n" "$flag"; done',
  ].join("\n");
  const childEnv = {
    ...process.env,
    PATH: `${binDir}:${process.env.PATH || "/usr/bin:/bin"}`,
    ...env,
  };
  if (!("SDKROOT" in env)) delete childEnv.SDKROOT;
  return [bashPath, ["-c", command], { cwd: workDir, env: childEnv, encoding: "utf8" }];
}

test(
  "falls back to newest installed SDK when default SDK is newer than swiftc (#783)",
  { skip: process.platform === "win32" },
  async (t) => {
    const fixture = await createFixture(t, {
      sdks: ["MacOSX14.5.sdk", "MacOSX15.5.sdk", "MacOSX26.2.sdk"],
      xcrunScript: `
tool="$1"; shift
if [ "$tool" = "clang" ]; then
  exit 0
fi
if [ "$tool" = "swiftc" ]; then
  case "\${SDKROOT:-}" in
    */MacOSX15.5.sdk|*/MacOSX14.5.sdk) exit 0 ;;
    *)
      echo "/SDK/Swift.swiftinterface:1:1: error: failed to build module 'Swift'; this SDK is not supported by the compiler (the SDK is built with 'Apple Swift version 6.2', while this compiler is 'Apple Swift version 6.1.2')." >&2
      exit 1
      ;;
  esac
fi
exit 1
`,
    });
    const res = runCheck(fixture);
    assert.equal(res.status, 0, res.stderr);
    const expected = path.join(fixture.sdkDir, "MacOSX15.5.sdk");
    assert.match(res.stdout, new RegExp(`SELECTED_SDKROOT=${expected.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}`));
    assert.match(res.stderr, /The default macOS SDK is newer than this swiftc; using .*MacOSX15\.5\.sdk/);
    const leftovers = await readdir(path.join(fixture.workDir, "_output"));
    assert.deepEqual(leftovers, []);
  },
);

test(
  "clang fallback skips an SDK that links C but fails swiftc and picks one passing both",
  { skip: process.platform === "win32" },
  async (t) => {
    const fixture = await createFixture(t, {
      sdks: ["MacOSX15.4.sdk", "MacOSX26.2.sdk", "MacOSX26.5.sdk"],
      xcrunScript: `
tool="$1"; shift
if [ "$tool" = "clang" ]; then
  case "\${SDKROOT:-}" in
    ""|*/MacOSX26.5.sdk)
      echo "ld: tapi: unknown architecture arm64e.x1" >&2
      exit 1
      ;;
    *) exit 0 ;;
  esac
fi
if [ "$tool" = "swiftc" ]; then
  case "\${SDKROOT:-}" in
    */MacOSX15.4.sdk) exit 0 ;;
    *)
      echo "error: failed to build module 'Swift'; this SDK is not supported by the compiler" >&2
      exit 1
      ;;
  esac
fi
exit 1
`,
    });
    const res = runCheck(fixture);
    assert.equal(res.status, 0, res.stderr);
    const expected = path.join(fixture.sdkDir, "MacOSX15.4.sdk");
    assert.match(res.stdout, new RegExp(`SELECTED_SDKROOT=${expected.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}`));
    assert.match(res.stderr, /The default macOS SDK is newer than this clang; using .*MacOSX15\.4\.sdk/);
  },
);

test(
  "preserves original default SDK Swift error and prints actionable SDKROOT hint when no installed SDK matches",
  { skip: process.platform === "win32" },
  async (t) => {
    const fixture = await createFixture(t, {
      sdks: ["MacOSX26.2.sdk"],
      xcrunScript: `
tool="$1"; shift
if [ "$tool" = "clang" ]; then
  exit 0
fi
if [ "$tool" = "swiftc" ]; then
  if [ -z "\${SDKROOT:-}" ]; then
    echo "DEFAULT_SDK_MARKER: this SDK is not supported by the compiler" >&2
  else
    echo "CANDIDATE_SDK_MARKER: this SDK is not supported by the compiler" >&2
  fi
  exit 1
fi
exit 1
`,
    });
    const res = runCheck(fixture);
    assert.equal(res.status, 1);
    assert.match(res.stderr, /DEFAULT_SDK_MARKER/);
    assert.doesNotMatch(res.stderr, /CANDIDATE_SDK_MARKER/);
    assert.match(res.stderr, /set SDKROOT to an older installed SDK/);
    const leftovers = await readdir(path.join(fixture.workDir, "_output"));
    assert.deepEqual(leftovers, []);
  },
);

test(
  "does not silently override an explicitly set SDKROOT when swiftc rejects it",
  { skip: process.platform === "win32" },
  async (t) => {
    const fixture = await createFixture(t, {
      sdks: ["MacOSX15.5.sdk", "MacOSX26.2.sdk"],
      xcrunScript: `
tool="$1"; shift
if [ "$tool" = "clang" ]; then
  exit 0
fi
if [ "$tool" = "swiftc" ]; then
  case "\${SDKROOT:-}" in
    */MacOSX15.5.sdk) exit 0 ;;
    *)
      echo "error: failed to build module 'Swift'; this SDK is not supported by the compiler" >&2
      exit 1
      ;;
  esac
fi
exit 1
`,
    });
    const explicit = path.join(fixture.sdkDir, "MacOSX26.2.sdk");
    const res = runCheck(fixture, { env: { SDKROOT: explicit } });
    assert.equal(res.status, 1);
    assert.match(res.stderr, /set SDKROOT to an older installed SDK/);
  },
);

test(
  "keeps SwiftBridging diagnostic without triggering SDK fallback",
  { skip: process.platform === "win32" },
  async (t) => {
    const fixture = await createFixture(t, {
      sdks: ["MacOSX15.5.sdk"],
      xcrunScript: `
tool="$1"; shift
if [ "$tool" = "clang" ]; then
  exit 0
fi
if [ "$tool" = "swiftc" ]; then
  if [ -n "\${SDKROOT:-}" ]; then
    echo "UNEXPECTED_FALLBACK" >&2
    exit 0
  fi
  echo "error: redefinition of module 'SwiftBridging'" >&2
  exit 1
fi
exit 1
`,
    });
    const res = runCheck(fixture);
    assert.equal(res.status, 1);
    assert.match(res.stderr, /leftover module maps/);
    assert.doesNotMatch(res.stderr, /UNEXPECTED_FALLBACK/);
  },
);

// Command Line Tools stub for #1095: swiftc reports the duplicate SwiftBridging
// module unless it receives an existing -ivfsoverlay file.
const bridgingXcrun = `
tool="$1"; shift
case "$tool" in
  clang) exit 0 ;;
  --find) [ "$1" = swiftc ] && printf '%s\\n' "$FAKE_SWIFTC" && exit 0; exit 1 ;;
  swiftc) ;;
  *) exit 1 ;;
esac
[ -z "\${SDKROOT:-}" ] || { echo UNEXPECTED_FALLBACK >&2; exit 1; }
overlay=""; next=0
for arg in "$@"; do
  if [ "$next" = 1 ] && [ "$arg" != -Xcc ]; then overlay="$arg"; next=0; fi
  [ "$arg" = -ivfsoverlay ] && next=1
done
if [ -n "$overlay" ] && [ -f "$overlay" ] && [ -z "\${FAKE_OVERLAY_FAILS:-}" ]; then
  printf '%s\\n' "$overlay" >> "$FAKE_OVERLAY_LOG"
  exit 0
fi
include="\${FAKE_SWIFTC%/bin/swiftc}/include/swift"
echo "$include/\${FAKE_DIAG_OLD:-module.modulemap}:1:8: error: redefinition of module 'SwiftBridging'" >&2
echo "$include/bridging.modulemap:1:8: note: previously defined here" >&2
exit 1
`;
const bridgingModule = 'module SwiftBridging {\n  header "bridging"\n  export *\n}\n';
const otherModule = 'module SwiftOther {\n  header "other.h"\n  export *\n}\n';

// Paths contain quotes, a backslash, spaces and $ to check shell and JSON quoting.
async function bridgingFixture(t, { oldMap, newMap = bridgingModule }) {
  const fixture = await createFixture(t, { sdks: ["MacOSX15.5.sdk"], xcrunScript: bridgingXcrun });
  const toolchain = path.join(fixture.root, 'Command Line "Tools" \\ $x', "usr");
  const include = path.join(toolchain, "include", "swift");
  await mkdir(include, { recursive: true });
  await writeFile(path.join(include, "module.modulemap"), oldMap);
  if (newMap !== null) await writeFile(path.join(include, "bridging.modulemap"), newMap);
  const workDir = path.join(fixture.root, 'work "q" \\ $x');
  await mkdir(workDir);
  const overlayLog = path.join(fixture.root, "overlay.log");
  const cache = path.join(workDir, "_output", "cache", "swift-bridging");
  const options = (extra = {}) => ({
    env: { FAKE_SWIFTC: path.join(toolchain, "bin", "swiftc"), FAKE_OVERLAY_LOG: overlayLog, ...extra },
  });
  const finish = async (res) => {
    assert.equal(await readFile(path.join(include, "module.modulemap"), "utf8"), oldMap, "system file changed");
    const flags = res.stdout.split("\n").filter((l) => l.startsWith("SWIFT_FLAG=")).map((l) => l.slice(11));
    return { res, flags };
  };
  return {
    include,
    workDir,
    cache,
    overlayLog,
    run: (extra, directory = workDir) => finish(runCheck({ ...fixture, workDir: directory }, options(extra))),
    runAsync: async (extra) => finish(await runCheckAsync({ ...fixture, workDir }, options(extra))),
  };
}

test(
  "maps a leftover SwiftBridging module map to a published private copy (#1095)",
  { skip: process.platform === "win32" },
  async (t) => {
    const fx = await bridgingFixture(t, {
      oldMap: `// old toolchain\n${bridgingModule.replace(/}\n$/, "} // end\n")}\n${otherModule}`,
    });
    const { res, flags } = await fx.run();
    assert.equal(res.status, 0, res.stderr);
    assert.match(res.stderr, /leftover .*module\.modulemap that duplicates SwiftBridging/);
    assert.doesNotMatch(res.stderr, /redefinition of module|could not safely/);
    const files = (await readdir(fx.cache)).sort();
    assert.equal(files.length, 2, files.join());
    const [copyName, overlayName] = files;
    const key = copyName.match(/^([0-9a-f]{64})\.modulemap$/)?.[1];
    assert.ok(key, copyName);
    assert.equal(overlayName, `${key}.yaml`);
    const overlay = path.join(fx.cache, overlayName);
    assert.deepEqual(flags, ["-Xcc", "-ivfsoverlay", "-Xcc", overlay]);
    // The probe ran once with a candidate inside the private probe directory.
    const probed = (await readFile(fx.overlayLog, "utf8")).trim().split("\n");
    assert.equal(probed.length, 1);
    assert.match(probed[0], /_output\/toolchain-check\.[^/]+\/bridging\.yaml$/);
    const mapping = JSON.parse(await readFile(overlay, "utf8"));
    assert.equal(mapping["overlay-relative"], true);
    const { roots } = mapping;
    assert.equal(roots[0].name, fx.include);
    assert.deepEqual(roots[0].contents, [
      { name: "module.modulemap", type: "file", "external-contents": copyName },
    ]);
    const copy = await readFile(path.join(fx.cache, copyName), "utf8");
    assert.equal(copy, `// old toolchain\n\n${otherModule}`);
    assert.deepEqual(await readdir(path.join(fx.workDir, "_output")), ["cache"]);
  },
);

test(
  "reuses the published module map after moving a checkout (#1095)",
  { skip: process.platform === "win32" },
  async (t) => {
    const fx = await bridgingFixture(t, { oldMap: bridgingModule + otherModule });
    const first = await fx.run();
    assert.equal(first.res.status, 0, first.res.stderr);
    const original = await stat(first.flags[3]);
    const moved = fx.workDir + "-moved";
    await rename(fx.workDir, moved);
    const next = await fx.run({}, moved);
    assert.equal(next.res.status, 0, next.res.stderr);
    const overlay = next.flags[3];
    assert.equal((await stat(overlay)).ino, original.ino);
    const mapping = JSON.parse(await readFile(overlay, "utf8"));
    const replacement = mapping.roots[0].contents[0]["external-contents"];
    assert.equal(await readFile(path.resolve(path.dirname(overlay), replacement), "utf8"), otherModule);
  },
);

test(
  "repeated and concurrent builds share the published overlay without rewriting or deleting it (#1095)",
  { skip: process.platform === "win32" },
  async (t) => {
    const fx = await bridgingFixture(t, { oldMap: bridgingModule });
    const first = await fx.run();
    assert.equal(first.res.status, 0, first.res.stderr);
    const overlay = first.flags[3];
    const before = await stat(overlay);
    // Another build's entry (for example from a different toolchain) must survive.
    const unrelated = path.join(fx.cache, `${"0".repeat(64)}.yaml`);
    await writeFile(unrelated, "in use by another build\n");
    const runs = await Promise.all([fx.runAsync(), fx.runAsync(), fx.runAsync(), fx.run()]);
    for (const { res, flags } of runs) {
      assert.equal(res.status, 0, res.stderr);
      assert.deepEqual(flags, first.flags);
    }
    const after = await stat(overlay);
    assert.equal(after.ino, before.ino);
    assert.equal(after.mtimeMs, before.mtimeMs);
    assert.equal(await readFile(unrelated, "utf8"), "in use by another build\n");
    assert.equal((await readdir(fx.cache)).length, 3);
    assert.deepEqual(await readdir(path.join(fx.workDir, "_output")), ["cache"]);

    // Different content under the published name is never replaced.
    await writeFile(overlay, "conflicting content\n");
    const conflict = await fx.run();
    assert.equal(conflict.res.status, 1);
    assert.match(conflict.res.stderr, /redefinition of module 'SwiftBridging'/);
    assert.deepEqual(conflict.flags, []);
    assert.equal(await readFile(overlay, "utf8"), "conflicting content\n");
  },
);

test(
  "keeps the SwiftBridging diagnostic when the overlay is not provably safe (#1095)",
  { skip: process.platform === "win32" },
  async (t) => {
    const cases = {
      "declaration after the closing brace": {
        oldMap: 'module SwiftBridging {\n  header "bridging"\n} module SwiftOther {\n  header "other.h"\n}\n',
      },
      "submodule inside the old block": {
        oldMap: 'module SwiftBridging {\n  header "bridging"\n  module Extra { header "extra.h" }\n}\n',
      },
      "attributed old block": { oldMap: 'module SwiftBridging [system] {\n  header "bridging"\n}\n' },
      "bridging.modulemap is missing": { oldMap: bridgingModule, newMap: null },
      "diagnostic names a different module map": { oldMap: bridgingModule, env: { FAKE_DIAG_OLD: "other.modulemap" } },
      "swiftc still fails with the overlay": { oldMap: bridgingModule, env: { FAKE_OVERLAY_FAILS: "1" } },
    };
    for (const [name, { env, ...options }] of Object.entries(cases)) {
      const fx = await bridgingFixture(t, options);
      const { res, flags } = await fx.run(env);
      assert.equal(res.status, 1, name);
      assert.match(res.stderr, /redefinition of module 'SwiftBridging'/, name);
      assert.match(res.stderr, /could not safely work around/, name);
      assert.doesNotMatch(res.stderr, /UNEXPECTED_FALLBACK/, name);
      assert.deepEqual(flags, [], name);
      assert.ok(!existsSync(fx.cache), name);
      assert.deepEqual(await readdir(path.join(fx.workDir, "_output")), [], name);
    }
  },
);

test("every Swift compile in the build and test entry points passes swift_flags (#1095)", async () => {
  for (const name of ["build-app.sh", "build-client.sh", "test-app-updates.sh", "test-account-device.sh"]) {
    const script = await readFile(path.join(repoRoot, "scripts", name), "utf8");
    assert.match(script, /^\s*source scripts\/macos-build-env\.sh$/m, name);
    assert.match(script, /^\s*macos_check_toolchain$/m, name);
    const calls = script.match(/xcrun swiftc?\b[^\n]*/g) ?? [];
    assert.ok(calls.length > 0, name);
    for (const call of calls) {
      assert.ok(call.startsWith('xcrun swiftc ${swift_flags[@]+"${swift_flags[@]}"} '), `${name}: ${call}`);
    }
  }
});

test(
  "macos_list_installed_sdks sorts versions descending and deduplicates overlapping roots",
  { skip: process.platform === "win32" },
  async (t) => {
    const fixture = await createFixture(t, {
      sdks: ["MacOSX14.5.sdk", "MacOSX15.2.sdk", "MacOSX15.10.sdk", "MacOSX26.2.sdk"],
      xcrunScript: "exit 0",
    });
    const command = [
      "set -euo pipefail",
      `source ${JSON.stringify(envScript)}`,
      `macos_sdk_roots() { printf '%s\\n' ${JSON.stringify(fixture.sdkDir)} ${JSON.stringify(fixture.sdkDir)}; }`,
      "macos_list_installed_sdks",
    ].join("\n");
    const res = spawnSync(bashPath, ["-c", command], {
      cwd: fixture.workDir,
      encoding: "utf8",
    });
    assert.equal(res.status, 0, res.stderr);
    assert.deepEqual(
      res.stdout.trim().split("\n"),
      ["MacOSX26.2.sdk", "MacOSX15.10.sdk", "MacOSX15.2.sdk", "MacOSX14.5.sdk"].map((name) =>
        path.join(fixture.sdkDir, name),
      ),
    );
  },
);

test(
  "healthy default SDK leaves SDKROOT unset without running fallback probes",
  { skip: process.platform === "win32" },
  async (t) => {
    const fixture = await createFixture(t, {
      sdks: ["MacOSX15.5.sdk"],
      xcrunScript: `
if [ -n "\${SDKROOT:-}" ]; then
  echo "UNEXPECTED_SDKROOT=$SDKROOT" >&2
  exit 1
fi
exit 0
`,
    });
    const res = runCheck(fixture);
    assert.equal(res.status, 0, res.stderr);
    assert.equal(res.stdout.trim(), "SELECTED_SDKROOT=");
    assert.equal(res.stderr.trim(), "");
  },
);
