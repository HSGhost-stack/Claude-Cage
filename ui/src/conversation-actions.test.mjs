import test from "node:test";
import assert from "node:assert/strict";
import { actionSource, confirmedConversationAction } from "./conversation-actions.mjs";

const action = { id: "branch", title: "Branch", confirm: "Create a branch?", input: "Name" };
const source = { id: "cli", provider: "history-reader", actions: [action] };
const reader = { id: "example", sources: [source, { id: "desktop" }] };
const target = { agent: "example", account: "dev", id: "test:1" };
const view = { ...target, source: "cli" };

test("only an idle matching transcript has source actions", () => {
  assert.equal(actionSource(reader, target, view, "/project"), source);
  for (const changes of [{ id: "different" }, { account: "other" }, { agent: "other" }, { source: "desktop" }, { active: true },
    { running: true }, { notice: "unavailable" }, { turns: [{ status: "queued" }] }]) {
    assert.equal(actionSource(reader, target, { ...view, ...changes }, "/project"), null);
  }
  for (const changes of [{ problem: "stopped" }, { builtin: true }, { sources: [] }]) {
    assert.equal(actionSource({ ...reader, ...changes }, target, view, "/project"), null);
  }
  assert.equal(actionSource(reader, target, view, ""), null);
  assert.equal(actionSource(reader, { ...target, id: "new" }, { ...view, id: "new" }, "/project"), null);
});

test("confirmed action submits the exact descriptor for a provider and source", () => {
  assert.deepEqual(confirmedConversationAction(source, "branch", "/project", " Fork ", "uuid"), {
    action, workspace: "/project", provider: "history-reader", source: "cli", input: "Fork", confirmed: true, request_id: "uuid",
  });
  for (const value of ["", "  ", "a".repeat(257), "one\ntwo"]) {
    assert.equal(confirmedConversationAction(source, "branch", "/project", value, "uuid"), null);
  }
  assert.equal(confirmedConversationAction(source, "unknown", "/project", "", "uuid"), null);
  const simple = { ...source, actions: [{ ...action, input: "" }] };
  assert.ok(confirmedConversationAction(simple, "branch", "/project", "", "uuid"));
  assert.equal(confirmedConversationAction(simple, "branch", "/project", "unexpected", "uuid"), null);
});
