import test from "node:test";
import assert from "node:assert/strict";
import { terminalLoginPattern, isTerminalLoginLink } from "./terminal-login-link.mjs";

test("printed and explicit terminal links use only their adapter's exact authorization endpoints", () => {
  const path = "https://auth.example.org/v1.0/authorize";
  const printed = path + "?state=example";
  const pattern = terminalLoginPattern("test", [path]);
  assert.equal(pattern.exec("Visit " + printed + " in your browser")[0], printed);
  assert.ok(isTerminalLoginLink(printed, pattern));
  assert.ok(isTerminalLoginLink(path + "/?x=1", pattern));
  assert.ok(isTerminalLoginLink("https://claude.ai/oauth/authorize?state=test", terminalLoginPattern()));
  for (const other of [path, printed + " ", printed.replace("v1.0", "v1x0"), printed.replace(".org", "Xorg"),
    "https://claude.ai/oauth/authorize?state=test", "prefix/" + printed]) {
    assert.ok(!isTerminalLoginLink(other, pattern));
  }
  assert.ok(!isTerminalLoginLink(printed, terminalLoginPattern("other")));
});
