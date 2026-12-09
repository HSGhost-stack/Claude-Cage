import assert from "node:assert/strict";
import test from "node:test";
import { formatLaunchArgs, parseLaunchArgs, sameLaunchArgs } from "./desktop-launch-args-state.mjs";

test("parseLaunchArgs splits flags, preserves quoted spaces, and rejects unclosed quotes", () => {
  assert.deepEqual(parseLaunchArgs(""), { args: [], error: "" });
  assert.deepEqual(parseLaunchArgs("  --remote-debugging-port=0   --disable-gpu  "), {
    args: ["--remote-debugging-port=0", "--disable-gpu"],
    error: "",
  });
  assert.deepEqual(parseLaunchArgs(`--proxy-server="socks5://127.0.0.1:1080" --title='My App'`), {
    args: ["--proxy-server=socks5://127.0.0.1:1080", "--title=My App"],
    error: "",
  });
  assert.deepEqual(parseLaunchArgs(`--msg="hello \\"world\\""`), {
    args: [`--msg=hello "world"`],
    error: "",
  });
  const unclosed = parseLaunchArgs(`--title="unclosed`);
  assert.equal(unclosed.args.length, 0);
  assert.equal(unclosed.error, "启动参数引号未闭合");
});

test("formatLaunchArgs round-trips through parseLaunchArgs", () => {
  const original = ["--remote-debugging-port=0", "--user-label=my app", `--quote="ok"`];
  const formatted = formatLaunchArgs(original);
  assert.deepEqual(parseLaunchArgs(formatted), { args: original, error: "" });
  assert.equal(formatLaunchArgs([]), "");
});

test("sameLaunchArgs compares arrays cleanly", () => {
  assert.equal(sameLaunchArgs(["--a", "--b"], ["--a", "--b"]), true);
  assert.equal(sameLaunchArgs(["--a"], ["--a", "--b"]), false);
  assert.equal(sameLaunchArgs([], null), true);
});
