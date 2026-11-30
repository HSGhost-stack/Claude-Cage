import test from "node:test";
import assert from "node:assert/strict";
import { describeInject, nodeLabel, splitHosts } from "./plugin-secrets-state.mjs";

test("hosts split on commas and spaces, inject rules and nodes read plainly", () => {
  assert.deepEqual(splitHosts(" API.example.com, *.fal.run，x.io  "), ["api.example.com", "*.fal.run", "x.io"]);
  assert.equal(describeInject({ type: "header", name: "Authorization", prefix: "Bearer " }), "请求头 Authorization: Bearer …");
  assert.equal(describeInject({ type: "json", field: "api_key" }), "JSON 字段 api_key");
  assert.equal(nodeLabel({ node: "" }), "跟随环境出口");
  assert.equal(nodeLabel({ node: "a", node_name: "东京", node_state: "revoked" }), "东京 · 已收回许可，已切断");
  assert.equal(nodeLabel({ node: "a", node_name: "东京", node_state: "approved", node_online: false }), "东京 · 离线");
});
