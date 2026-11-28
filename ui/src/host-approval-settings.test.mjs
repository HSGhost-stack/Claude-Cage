import test from "node:test";
import assert from "node:assert/strict";
import {
  approvalTimeoutModes,
  channelSegmentLabel,
  defaultApprovalSettings,
  normalizeApprovalSettings,
  parseWaitSeconds,
  waitSecondsLabel,
} from "./host-approval-settings.mjs";

test("approval settings fall back to the defaults", () => {
  assert.deepEqual(normalizeApprovalSettings(null), { ...defaultApprovalSettings });
  assert.deepEqual(approvalTimeoutModes, ["pending", "allow", "deny"]);
  const saved = normalizeApprovalSettings({ timeout: "allow", wait_seconds: 45, min_wait_seconds: 30, max_wait_seconds: 1800 });
  assert.equal(saved.timeout, "allow");
  assert.equal(saved.wait_seconds, 45);
  assert.equal(normalizeApprovalSettings({ timeout: "sometimes" }).timeout, "pending");
  assert.equal(normalizeApprovalSettings({ wait_seconds: 5 }).wait_seconds, 30);
  assert.equal(normalizeApprovalSettings({ wait_seconds: 99999 }).wait_seconds, 1800);
});

test("the wait accepts whole seconds from 30 s to 30 min", () => {
  assert.equal(parseWaitSeconds("30"), 30);
  assert.equal(parseWaitSeconds(" 1800 "), 1800);
  for (const text of ["29", "1801", "60.5", "-60", "", "2m"]) {
    assert.equal(parseWaitSeconds(text), null, text);
  }
});

test("waits and segments read plainly", () => {
  assert.equal(waitSecondsLabel(45), "45 秒");
  assert.equal(waitSecondsLabel(120), "2 分钟");
  assert.equal(waitSecondsLabel(90), "1 分 30 秒");
  assert.equal(channelSegmentLabel(2), "端口转发");
  assert.equal(channelSegmentLabel(9), "未知");
});
