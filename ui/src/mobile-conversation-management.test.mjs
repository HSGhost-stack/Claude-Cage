import test from "node:test";
import assert from "node:assert/strict";
import { conversationEdit, conversationHandoffTargets, editedConversations } from "./mobile-cli/agent-conversations.mjs";

const target = { agent: "plug", account: "work", id: "a:2", workspace: "/one", source: "window", updated_at: 4 };
const other = { ...target, account: "home", updated_at: 7 };
const catalog = { management: true, ready: true, conversations: {
  "/one": [other, target], "/two": [{ ...target, workspace: "/two", source: "cli" }],
} };

test("phone edits the selected plugin conversation with its project and source", () => {
  const path = "/conversations/plug/work/a%3A2";
  const body = { source: "window", workspace: "/one" };
  for (const [kind, patch] of [["pin", { pinned: false }], ["rename", { title: "Updated" }]]) {
    assert.deepEqual(conversationEdit(catalog, target, kind, patch), { path: path + "/metadata", body: { ...body, ...patch } });
  }
  assert.deepEqual(conversationEdit(catalog, target, "archive", {}), { path: path + "/archive", body });
});

test("a stale dialog, unavailable host, or running conversation cannot archive", () => {
  for (const changes of [{ ready: false }, { management: false }, { conversations: {} },
    { conversations: { "/one": [{ ...target, running: true }] } }]) {
    assert.equal(conversationEdit({ ...catalog, ...changes }, target, "archive", {}), null);
  }
  assert.equal(conversationEdit(catalog, { ...target, source: "cli" }, "archive", {}), null);
  assert.equal(conversationEdit(catalog, { ...target, id: "new" }, "archive", {}), null);
});

test("confirmed edits update all cached copies and preserve other accounts", () => {
  const pinned = editedConversations(catalog.conversations, target, "pin", { pinned: true });
  assert.equal(pinned["/one"][0].account, "work");
  assert.equal(pinned["/two"][0].pinned, true);
  const renamed = editedConversations(pinned, target, "rename", { title: "Design" });
  assert.equal(renamed["/two"][0].title, "Design");
  const unpinned = editedConversations(renamed, target, "pin", { pinned: false });
  assert.equal(unpinned["/one"][0].account, "home");
  assert.equal(unpinned["/one"][1].title, "Design");
  assert.deepEqual(editedConversations(unpinned, target, "archive", {}), { "/one": [other], "/two": [] });
  assert.equal(target.title, undefined);
  assert.equal(target.pinned, undefined);
});

const reader = {
  id: "plug", sources: [{ id: "window", kind: "desktop" }, { id: "shell", kind: "cli" }],
  handoff_targets: [{ id: "work" }, { id: "personal" }, { id: "joined", source: "default" }],
};
const handoffCatalog = { ready: true, conversationAgents: [reader] };
const view = { source: "window" };

test("handoff uses host-verified targets, excluding self and a joined default account", () => {
  assert.deepEqual(conversationHandoffTargets(handoffCatalog, target, view).map(a => a.id), ["personal", "joined"]);
  assert.deepEqual(conversationHandoffTargets(handoffCatalog, { ...target, account: "default" }, view).map(a => a.id), ["work", "personal"]);
  assert.deepEqual(conversationHandoffTargets(handoffCatalog, { ...target, id: "new" }, view), []);
});

test("handoff requires a usable CLI and an idle conversation with a known visible source", () => {
  for (const changes of [{ ready: false }, { conversationAgents: [{ ...reader, handoff_targets: undefined }] },
    { conversationAgents: [{ ...reader, builtin: true }] }, { cli: { disabled: ["plug"] } },
    { hiddenSources: ["plug:cli"] }, { hiddenSources: ["plug:shell"] }, { hiddenSources: ["plug:window"] }]) {
    assert.deepEqual(conversationHandoffTargets({ ...handoffCatalog, ...changes }, target, view), []);
  }
  for (const changes of [{ source: "unknown" }, { running: true }, { notice: "unavailable" }, { turns: [{ status: "queued" }] }]) {
    assert.deepEqual(conversationHandoffTargets(handoffCatalog, target, { ...view, ...changes }), []);
  }
});
