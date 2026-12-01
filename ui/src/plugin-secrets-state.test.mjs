import test from "node:test";
import assert from "node:assert/strict";
import { consoleHost, describeInject, nodeLabel, releaseReminder, splitHosts } from "./plugin-secrets-state.mjs";

test("hosts split on commas and spaces, inject rules and nodes read plainly", () => {
  assert.deepEqual(splitHosts(" API.example.com, *.fal.run，x.io  "), ["api.example.com", "*.fal.run", "x.io"]);
  assert.equal(describeInject({ type: "header", name: "Authorization", prefix: "Bearer " }), "请求头 Authorization: Bearer …");
  assert.equal(describeInject({ type: "json", field: "api_key" }), "JSON 字段 api_key");
  assert.equal(nodeLabel({ node: "" }), "跟随环境出口");
  assert.equal(nodeLabel({ node: "a", node_name: "东京", node_state: "revoked" }), "东京 · 已收回许可，已切断");
  assert.equal(nodeLabel({ node: "a", node_name: "东京", node_state: "approved", node_online: false }), "东京 · 离线");
});

test("a value handed out is reminded of before it is replaced; one never handed out is not", () => {
  assert.equal(releaseReminder({ ever_released: false, plugin: "mesh" }, true), "");
  assert.equal(releaseReminder({ ever_released: true, plugin: "mesh" }, true), "这个值曾经交给插件「mesh」（在环境内可见），在服务商处作废之前仍然有效。");
  assert.equal(releaseReminder({ ever_released: true, plugin: "mesh", console_url: "https://console.vendor.com/keys" }, false),
    "这个值曾经交给插件「mesh」，在服务商处作废之前仍然有效。 请到服务商处作废旧值：console.vendor.com");
  assert.equal(consoleHost("http://evil.example.com/"), "");
  assert.equal(consoleHost("https://console.vendor.com:8443/x"), "console.vendor.com:8443");
});
