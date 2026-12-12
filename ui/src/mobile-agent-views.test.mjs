import test from "node:test";
import assert from "node:assert/strict";
import { conversationFeatures, mobileWirePath, needsRouteUpgrade } from "./mobile-cli/session-catalog.mjs";
import { conversationViews } from "./mobile-cli/plugin-views.mjs";
import { conversationPath } from "./mobile-cli/agent-conversations.mjs";

const page = { plugin: "sample-history", agent: "sample", id: "phone", kind: "page", entry: "chat.html" };
const row = { agent: "sample", account: "user", id: "thread:1:2", source: "term", workspace: "/work", title: "private" };
const agent = { id: "sample", sources: [{ id: "term", provider: page.plugin }], handoff_targets: [{ id: "second" }] };
const catalog = { ready: true, capabilities: ["conversation.views"], views: [page], conversationAgents: [agent] };
const base = "/plugin-views/test/";

test("route encoding is mobile-only and never rewrites other identifiers or tokens", () => {
  const path = conversationPath(row);
  assert.equal(path, "/conversations/sample/user/thread%3A1%3A2");
  assert.equal(needsRouteUpgrade(catalog, path), true);
  assert.equal(needsRouteUpgrade(catalog, "/conversations/sample/user/normal"), false);
  assert.equal(needsRouteUpgrade({ capabilities: ["conversation.route-tilde"] }, path), false);
  for (const suffix of ["", "/send", "/metadata", "/handoff", "/archive", "/restore", "?known=rev%3A2"]) {
    assert.equal(mobileWirePath(path + suffix), "/conversations/sample/user/thread~1~2" + suffix);
  }
  for (const path of ["/conversations?workspace=x%3A1", "/other/a/b/c%3A1", "/conversations/a%3Ab/b/c"]) {
    assert.equal(mobileWirePath(path), path);
  }
});

test("capabilities override legacy flags without dropping provider data", () => {
  const directory = { management: true, agents: [agent] };
  const legacy = conversationFeatures(directory);
  assert.equal(legacy.management, true);
  assert.equal(legacy.conversationAgents[0].handoff_targets.length, 1);
  assert.equal(legacy.capabilities.includes("conversation.views"), false);
  assert.equal(conversationFeatures(directory, [page]).capabilities.includes("conversation.views"), true);
  assert.equal(conversationFeatures({ ...directory, capabilities: [] }, [page]).capabilities.includes("conversation.views"), false);
  for (const capabilities of [[], null, "conversation.views", ["conversation.views"]]) {
    const current = conversationFeatures({ ...directory, capabilities });
    assert.equal(current.management, false);
    assert.deepEqual(current.conversationAgents[0].handoff_targets, []);
    assert.equal(current.conversationAgents[0].sources, agent.sources);
  }
  assert.equal(agent.handoff_targets.length, 1);
});

test("automatic views require an exact source owner and pass minimal context", () => {
  const result = conversationViews(catalog, row, base);
  assert.equal(result.automatic, "sample-history/phone");
  assert.deepEqual(result.context, { agent: "sample", account: "user", id: "thread:1:2", source: "term" });
  assert.equal(conversationViews({ ...catalog, views: [page, { ...page, id: "other" }] }, row, base).automatic, "");
  assert.equal(conversationViews({ ...catalog, views: [{ ...page, plugin: "separate" }] }, row, base).automatic, "");
  const native = conversationViews({ ...catalog, conversationAgents: [{ ...agent, builtin: true }] }, { ...row, account_id: "native" }, base);
  assert.equal(native.automatic, "");
  assert.equal(native.context.account, "native");
});

test("missing shell, hidden or unavailable readers and unavailable views keep standard UI", () => {
  assert.equal(conversationViews(catalog, row, ""), null);
  for (const override of [{ id: "new" }, { source: "unexpected" }, { agent: "unexpected" }]) {
    assert.equal(conversationViews(catalog, { ...row, ...override }, base), null);
  }
  for (const override of [{ ready: false }, { refreshFailed: true }, { capabilities: [] }, { hiddenSources: ["sample:term"] },
    { conversationAgents: [{ ...agent, problem: "offline" }] }, { views: [] },
    ...[{ agent: "wrong" }, { unavailable: true }, { kind: "card" }, { entry: "" }].map(fields => ({ views: [{ ...page, ...fields }] }))]) {
    assert.equal(conversationViews({ ...catalog, ...override }, row, base), null);
  }
});
