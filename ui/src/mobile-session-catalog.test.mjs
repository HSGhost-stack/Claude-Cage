import assert from "node:assert/strict";
import test from "node:test";
import { desktopAppOf, desktopAppsOf, desktopEntryAccount, desktopForConversation, desktopForSession, historySession, readAgentDirectory, sessionSummary } from "./mobile-cli/session-catalog.mjs";
import { newChoices, visibleSessions } from "./mobile-cli/agent-conversations.mjs";

test("phone entry never guesses the default window from an inconsistent account snapshot", () => {
  const work = { id: "a".repeat(24), title: "Work" };
  const app = { id: "reader", accounts: [work], preferred_desktop: "b".repeat(24) };
  assert.equal(desktopEntryAccount(app), null);
  assert.equal(desktopEntryAccount({ ...app, accounts: undefined }), null);
  assert.equal(desktopEntryAccount({ ...app, preferred_desktop: work.id }), work);
  assert.equal(desktopEntryAccount({ id: "standalone" }).id, "");
  assert.equal(desktopEntryAccount({ ...app, preferred_desktop: "" }).id, "");
  assert.equal(desktopForConversation([app], { agent: app.id, account: "default" }).account, "");
  assert.equal(desktopForConversation([app], { agent: app.id, account: work.id }).account, work.id);
});

const native = { id: "reader", title: "Reader", builtin: true, sources: [{ id: "shell", kind: "cli", send: true }] };

test("session desktop continuation requires an exact owner and preserves it on reopen", () => {
  const owner = "a".repeat(24), other = "b".repeat(24);
  const apps = [{ ...native, default_account_id: owner }];
  const target = desktopForSession(apps, { account_id: owner }, native);
  assert.deepEqual(target, { app: native.id, account: owner, title: native.title });
  assert.deepEqual(desktopAppOf(target), target);
  for (const session of [{}, { account_id: other }, { default_home: true }, { agent_id: "other", account_id: owner }]) {
    assert.equal(desktopForSession(apps, session, native), null);
  }
  assert.equal(desktopForSession([native], { account_id: owner }, native), null);
  assert.equal(desktopForSession([], { account_id: owner }, native), null);
  const unbound = [{ ...native, default_account_id: "default" }];
  assert.equal(desktopForSession(unbound, { account_id: other }, native), null);
  assert.equal(desktopForSession(unbound, {}, native), null);
  assert.equal(desktopForSession(unbound, { default_home: true }, native).account, "default");
});

test("legacy sessions are offered only when the host lacks the directory API", async () => {
  const unsupported = async () => { throw Object.assign(new Error("unsupported"), { status: 404 }); };
  const directory = await readAgentDirectory(unsupported);
  assert.equal(directory.legacy, true);
  assert.deepEqual(newChoices({ conversationAgents: directory.agents }).map(c => c.agent.id), ["claude"]);
  assert.equal(desktopAppsOf(null, directory)[0].builtin, true);
  assert.deepEqual(desktopAppsOf({ apps: [] }, directory), []);
  const empty = await readAgentDirectory(async () => ({ agents: [] }));
  assert.deepEqual(newChoices({ conversationAgents: empty.agents }), []);
  assert.deepEqual(desktopAppsOf(null, empty), []);
  await assert.rejects(readAgentDirectory(async () => { throw new Error("not connected"); }), /not connected/);
});

test("declared sessions use the provider ID for ordering, enablement and visibility", () => {
  const catalog = { conversationAgents: [native], agents: [{ id: "test" }], cli: { default: "test" },
    sessions: [{ id: "1", workspace: "/p" }, { id: "2", workspace: "/q" }] };
  assert.deepEqual(newChoices(catalog).map(c => c.agent.id), ["test", "reader"]);
  for (const changes of [
    { refreshFailed: true },
    { cli: { disabled: ["reader", "test"] } },
    { hiddenSources: ["reader:shell", "test:cli"] },
    { agents: [], conversationAgents: [{ ...native, sources: [] }] },
    { agents: [], conversationAgents: [{ ...native, problem: "offline" }] },
  ]) assert.deepEqual(newChoices({ ...catalog, ...changes }), []);
  assert.deepEqual(visibleSessions({ ...catalog, hiddenSources: ["reader:shell"] }, { path: "/p" }), []);
  const sessions = visibleSessions({ ...catalog, cli: { disabled: ["reader"] } }, { path: "/p" });
  assert.deepEqual(sessions.map(item => item.id), ["1"]);
  assert.equal(sessions[0].agent, "reader");
  assert.equal(sessions[0].pluginHistory, undefined);
  assert.equal(historySession({ id: "1", agent: "test" }, "/p").pluginHistory, true);
  assert.equal(sessionSummary({ claude_desktop: true }, native).running_source, "desktop");
  assert.equal(sessionSummary({ running_source: "cli", claude_desktop: true }, native).running_source, "cli");
});

test("desktop targets follow their declaration and never fall back to a different account", () => {
  const id = "0123456789abcdef01234567";
  const apps = desktopAppsOf({ apps: [{ id: "reader" }, { id: "extra", title: "Extra", accounts: [{ id }] }] }, { agents: [native] });
  assert.equal(apps[0].builtin, true);
  assert.equal(apps[1].builtin, undefined);
  assert.deepEqual(desktopForConversation(apps, { agent: "extra", account: id }), { app: "extra", title: "Extra", account: id });
  assert.equal(desktopForConversation(apps, { agent: "extra", account: "default" }).account, "");
  assert.equal(desktopForConversation(apps, { agent: "extra", account: "unknown" }), null);
  assert.equal(desktopForConversation(apps, { agent: "missing", account: "default" }), null);
  assert.equal(desktopAppOf({ app: "tools.test_reader" }).app, "tools.test_reader");
  assert.equal(desktopAppOf({ app: "../extra", account: id }), null);
  assert.equal(desktopAppOf({ app: "extra", account: "../other" }), null);
});
