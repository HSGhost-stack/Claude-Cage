import assert from "node:assert/strict";
import test from "node:test";
import { canSwitch, deviceList, interfaceNotice, shellCan } from "./mobile-cli/device-shell.mjs";

const shell = { version: 2, capabilities: ["host-ui", "device-select", "device-rename"] };

test("an app that does not describe itself offers nothing", () => {
  assert.equal(shellCan(undefined, "device-select"), false);
  assert.equal(shellCan({ version: 1 }, "device-select"), false);
  assert.equal(shellCan(shell, "device-forget"), false);
  assert.equal(shellCan(shell, "device-rename"), true);
});

test("lists the shown computer first, then connected, then saved ones", () => {
  const state = { current: "b", devices: [
    { id: "s", name: "Saved", connected: false }, { id: "a", name: "A", connected: true }, { id: "b", name: "B", connected: true }, null,
  ] };
  assert.deepEqual(deviceList(state).map(d => d.id), ["b", "a", "s"]);
  assert.equal(canSwitch(shell, state), true);
  assert.equal(canSwitch(shell, { current: "b", devices: [{ id: "b" }] }), false);
  assert.equal(canSwitch({ capabilities: [] }, state), false);
});

test("tells only the reasons worth telling", () => {
  assert.equal(interfaceNotice({ ui: "bundled", reason: "host_old" }), "host_old");
  assert.equal(interfaceNotice({ ui: "bundled", reason: "not_configured" }), "");
  assert.equal(interfaceNotice({ ui: "host", reason: "" }), "");
  assert.equal(interfaceNotice(null), "");
});
