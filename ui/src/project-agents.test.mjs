import test from "node:test";
import assert from "node:assert/strict";
import { defaultLaunch, chatChoices, chatKey, projectGroupsBySource } from "./project-agents.mjs";

const builtin = { id: "claude", title: "Claude", builtin: true, terminal: { kind: "claude" } };
const terminal = { id: "example", title: "Example", terminal: { kind: "agent" } };
const reader = { ...terminal, accounts: [{ id: "default" }, { id: "work", title: "Work" }],
  sources: [{ id: "shell", kind: "cli", title: "CLI", send: true },
    { id: "desktop", kind: "desktop", send: true }, { id: "archive", kind: "desktop" }] };
const registry = { agents: [builtin, terminal], terminal: [terminal], cli: { default: "example", disabled: [] } };

test("the project plus uses a configured agent, never a different agent on failure", () => {
  assert.deepEqual(defaultLaunch(registry), { kind: "agent", title: "Example", options: { agent: "example", account: "default" } });
  assert.equal(defaultLaunch({ ...registry, cli: { default: "missing" } }), null);
  assert.equal(defaultLaunch({ ...registry, cli: { default: "example", disabled: ["example"] } }), null);
  assert.equal(defaultLaunch({ ...registry, terminal: [] }), null);
  assert.equal(defaultLaunch({ ...registry, agents: [{ ...terminal, problem: "not installed" }] }), null);
});

test("a quick launch respects each agent's account scheduler", () => {
  const multi = { ...registry, agents: [{ ...terminal, accounts: true }] };
  const apps = [{ app: terminal.id, accounts: [{ enabled: true, status: "changed" }] }];
  assert.equal(defaultLaunch(multi, {}, apps), null);
  // An offline adapter can still have saved accounts in /app-accounts.
  assert.equal(defaultLaunch(registry, {}, apps).options.account, "default");
  apps[0].accounts[0].status = "ready";
  assert.equal(defaultLaunch(multi, {}, apps).options.account, "");
  const claude = { ...registry, cli: { default: "claude" } };
  assert.equal(defaultLaunch(claude, { accounts: [] }, [], true), null);
  assert.deepEqual(defaultLaunch(claude, { accounts: apps[0].accounts, scheduling: { switch_policy: "allow" } }, [], true),
    { kind: "claude", title: "Claude", account: "auto", handoff: true });
});

test("chat choices are scoped to agent, source and account, hiding only disabled CLI launches", () => {
  const readers = [builtin, reader, { ...reader, id: "bad", problem: "offline" }];
  const all = chatChoices(readers);
  assert.equal(new Set(all.map(chatKey)).size, 4);
  assert.deepEqual(chatChoices(readers, ["example"]).map(chat => [chat.source, chat.account]),
    [["desktop", "default"], ["desktop", "work"]]);
  assert.notEqual(chatKey({ ...all[0], workspace: "/a" }), chatKey({ ...all[0], workspace: "/b" }));
});

test("the project keeps history, live terminals, desktop sessions and shell distinct", () => {
  const history = { id: "abc", source: "desktop", running: true, account_label: "work" };
  const rows = [{ id: "plain", terminalKind: "shell" }, { id: "agent", agent: "example" },
    { id: "session:abc", cli_session_id: "abc", historySession: history, sessionRunningElsewhere: true }];
  const chats = ["default", "work"].map(account => ({ id: "abc", source: "desktop", kind: "desktop", agent: "example", account }));
  const groups = projectGroupsBySource(rows, [history], [reader], registry.agents, chats);
  assert.deepEqual(groups.map(group => [group.id, group.kind, group.rows.length, group.conversations.length]),
    [["claude", "desktop", 1, 0], ["example", "cli", 1, 0], ["example", "desktop", 0, 2], ["", "", 1, 0]]);
  assert.equal(groups[0].rows[0].sessionRunningElsewhere, true);
  assert.equal(groups[0].rows[0].accountLabel, "work");
  assert.equal(rows[2].sessionRunningElsewhere, true);
});
