import assert from "node:assert/strict";
import test from "node:test";
import { capabilityIds, formatList, normalizeCapabilityView, normalizeEgress, parseHosts, parsePorts } from "./host-capability-settings.mjs";

test("the capability view keeps red lines refused and drops what it does not know", () => {
  const view = normalizeCapabilityView({
    capabilities: [
      { id: "delete_files", mode: "allow", default: "ask", allow_on_timeout: true, assignable: true },
      { id: "host_info", mode: "allow", default: "deny", red_line: true },
      { id: "egress", mode: "allow", default: "ask", no_always: true },
      { id: "teleport", mode: "allow" },
    ],
    assigned: [{ program: "frob.exe", capability: "dev_tools" }, { program: "x", capability: "nope" }],
    ports: [18080, 0, 70000],
    lan_hosts: ["10.20.30.40", ""],
  });
  assert.deepEqual(view.capabilities.map((c) => [c.id, c.mode]), [["delete_files", "allow"], ["host_info", "deny"], ["egress", "ask"]]);
  assert.equal(view.capabilities[2].no_always, true);
  assert.equal(view.capabilities[0].allow_on_timeout, true);
  assert.deepEqual(view.assigned, [{ program: "frob.exe", capability: "dev_tools" }]);
  assert.deepEqual(view.ports, [18080]);
  assert.deepEqual(view.lanHosts, ["10.20.30.40"]);
  assert.deepEqual(normalizeCapabilityView(null), { capabilities: [], assigned: [], ports: [], lanHosts: [] });
  assert.equal(capabilityIds.length, 14);
});

test("port and host lists are read from what the user types", () => {
  assert.deepEqual(parsePorts("18080, 5173，18080"), [5173, 18080]);
  assert.deepEqual(parsePorts(""), []);
  assert.equal(parsePorts("18080, abc"), null);
  assert.equal(parsePorts("70000"), null);
  assert.deepEqual(parseHosts("10.20.30.40  10.0.0.5:3690,10.20.30.40"), ["10.20.30.40", "10.0.0.5:3690"]);
  assert.equal(formatList([1, 2]), "1, 2");
});

test("the egress protection state is read conservatively", () => {
  assert.deepEqual(normalizeEgress({ state: "ok", supported: true }), { state: "ok", detail: "", message: "", supported: true });
  assert.equal(normalizeEgress({ state: "weird", supported: true }).state, "broken");
  assert.equal(normalizeEgress(null).state, "broken");
  assert.equal(normalizeEgress({ supported: false }).state, "unsupported");
  assert.equal(normalizeEgress({ state: "mismatch", message: "x" }).message, "x");
});
