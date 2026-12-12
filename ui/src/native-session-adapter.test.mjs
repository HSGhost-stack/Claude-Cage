import test from "node:test";
import assert from "node:assert/strict";
import { defaultLaunch, projectGroupsBySource } from "./project-agents.mjs";
import { terminalPresentation, withAgentLabels } from "./agents.mjs";
import { initialHidden, sessionCatalog } from "./session-visibility.mjs";
import { desktopOwner, nativeChat, terminalIdentity } from "./native-session-adapter.mjs";

const provider = { builtin: true, id: "paper", title: "Paper", terminal: { kind: "native-paper", command: "ink" } };
const plugin = { id: "oak", title: "Tree", terminal: { kind: "agent", command: "oak-run" } };
const agents = [plugin, provider];

test("the native protocol and plugin rows use declared identities, independent of registration order", () => {
  const session = { id: "same", source: "desktop", account_id: "team", account_label: "One" };
  const reader = { ...plugin, sources: [{ id: "window", kind: "desktop" }] };
  const record = { ...session, agent_id: "oak", account_label: "Two" };
  const groups = sessionCatalog({ agents, readers: [reader], sessions: [session, record] });
  assert.deepEqual(groups.map(item => [item.id, item.accounts.at(-1)]), [["oak", ["team", "Two"]], ["paper", ["team", "One"]]]);
  const chat = { agent: plugin.id, source: "window", kind: "desktop", id: "same", account: "team" };
  const row = { cli_session_id: session.id, historySession: session };
  const visible = projectGroupsBySource([row], [session], [reader], agents, [chat], initialHidden([], [provider.id]));
  assert.deepEqual(visible.map(item => item.title), ["Tree"]);
  assert.equal(visible[0].conversations[0], chat);
  assert.equal(nativeChat(session, provider).agent, provider.id);
  assert.equal(nativeChat(record, provider).agent, plugin.id);
  assert.equal(defaultLaunch({ agents, cli: { default: provider.id } }, {}, [], false).kind, "native-paper");
  assert.equal(desktopOwner({ running_source: "cli", claude_desktop: true }), false);
  assert.equal(desktopOwner({ running_source: "desktop" }), true);
});

test("a plugin and a native terminal can share an account ID without sharing its label or number", () => {
  const tabs = [{ terminalKind: "agent", agent: "oak", agent_account_id: "same" },
    { terminalKind: "native-paper", claude_account_id: "same" }, { terminalKind: "shell" }];
  const apps = agents.map((item, index) => ({ app: item.id, accounts: [{ id: "same", label: item.title, number: index+1 }] }));
  const shown = withAgentLabels(tabs, apps, agents);
  assert.deepEqual(shown.map(item => item.accountNumber), [1, 2, undefined]);
  assert.equal(terminalPresentation(tabs[0], apps, agents).detail, "Tree · Tree");
  assert.equal(shown[1].accountLabel, "Paper");
  assert.equal(shown[1].agent, undefined);
  assert.equal(terminalIdentity(shown[2], provider), null);
  assert.equal(shown[2], tabs[2]);
});
