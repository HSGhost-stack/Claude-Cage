import assert from "node:assert/strict";
import test from "node:test";
import { agentAccountChoices, agentAccounts, agentTabAccount, agentTerminalRequest, agentTitle, can, handoffRequest, handoffTargets, isAgentTab, needsLaunchForm, terminalAgents, tokenStatsAgents, tokenUsageEndpoint, withAgentLabels } from "./agents.mjs";

const claude = { id: "claude", title: "Claude", builtin: true, accounts: true, terminal: { kind: "claude", resume: true }, capabilities: ["terminal", "accounts"] };
const codex = { id: "codex", title: "Codex", builtin: false, accounts: true, terminal: { kind: "agent", resume: true }, capabilities: ["terminal", "resume", "accounts"] };
const plain = { id: "aider", title: "Aider", builtin: false, accounts: false, terminal: { kind: "agent" }, capabilities: ["terminal"] };
const desktopOnly = { id: "antigravity", title: "Antigravity", builtin: false, accounts: false, capabilities: ["desktop"] };
const broken = { ...plain, id: "broken", problem: "未安装" };

const apps = [{
  app: "codex", title: "Codex", accounts: [
    { id: "a1", number: 1, label: "Work", enabled: true, status: "ready" },
    { id: "a2", number: 2, name: "spare", enabled: true, status: "login_required" },
    { id: "a3", number: 3, label: "Off", enabled: false, status: "ready" },
  ],
}];

test("the terminal menu offers every declared agent that can run a terminal, and leaves Claude its own entry", () => {
  assert.deepEqual(terminalAgents([claude, codex, plain, desktopOnly, broken]).map((agent) => agent.id), ["codex", "aider"]);
  assert.deepEqual(terminalAgents(null), []);
  assert.equal(can(codex, "resume"), true);
  assert.equal(can(plain, "resume"), false);
  assert.equal(can(null, "terminal"), false);
});

test("an agent's terminal starts with an enabled account, the scheduling's pick or the application's own sign-in", () => {
  assert.deepEqual(agentAccounts(codex, apps).map((account) => account.id), ["a1", "a2"]);
  assert.deepEqual(agentAccounts(plain, apps), []);
  assert.deepEqual(agentAccountChoices(codex, apps).map((choice) => [choice.value, choice.kind]),
    [["auto", "auto"], ["a1", "account"], ["a2", "account"], ["default", "default"]]);
  assert.deepEqual(agentAccountChoices(codex, apps).filter((choice) => choice.kind === "account").map((choice) => [choice.title, choice.ready]),
    [["Work", true], ["spare", false]]);
  // Before the list is read, and for an agent without accounts, only the
  // application's own sign-in is there to start with.
  assert.deepEqual(agentAccountChoices(codex, null).map((choice) => choice.value), ["default"]);
  assert.deepEqual(agentAccountChoices(plain, apps).map((choice) => choice.value), ["default"]);
  // A list that has taken the application's own sign-in in does not offer it twice.
  const joined = [{ app: "codex", accounts: [{ id: "default", number: 1, enabled: true, status: "ready", source: "default" }] }];
  assert.deepEqual(agentAccountChoices(codex, joined).map((choice) => choice.value), ["auto", "default"]);
});

test("the launch form shows only when there is something to choose", () => {
  assert.equal(needsLaunchForm(codex, apps), true);
  assert.equal(needsLaunchForm(codex, []), true);
  assert.equal(needsLaunchForm({ ...codex, terminal: { kind: "agent" } }, []), false);
  assert.equal(needsLaunchForm(plain, apps), false);
});

test("a terminal request names the agent and only what was chosen", () => {
  assert.deepEqual(agentTerminalRequest("/work", { agent: "codex" }), { workspace: "/work", kind: "agent", agent: "codex" });
  assert.deepEqual(agentTerminalRequest("/work", { agent: "codex", account: "a1", resume: true }),
    { workspace: "/work", kind: "agent", agent: "codex", agent_account_id: "a1", agent_resume: true });
});

test("an agent's tab carries its account's label and number, as Claude's tabs do", () => {
  const tab = { id: "terminal:1", kind: "terminal", terminalKind: "agent", agent: "codex", agent_account_id: "a2" };
  const own = { id: "terminal:2", kind: "terminal", terminalKind: "agent", agent: "codex", agent_account_id: "default" };
  const shell = { id: "terminal:3", kind: "terminal", terminalKind: "shell" };
  assert.equal(isAgentTab(tab), true);
  assert.equal(isAgentTab(shell), false);
  assert.deepEqual(agentTabAccount(tab, apps), { label: "spare", number: 2 });
  assert.deepEqual(agentTabAccount(own, apps), { label: "", number: undefined });
  assert.equal(agentTitle(tab, [claude, codex]), "Codex");
  assert.equal(agentTitle(tab, null), "codex");
  const [first, second, third] = withAgentLabels([tab, own, shell], apps);
  assert.deepEqual([first.agentTab, first.accountLabel, first.accountNumber], [true, "spare", 2]);
  assert.deepEqual([second.agentTab, second.accountLabel, second.accountNumber], [true, undefined, undefined]);
  assert.equal(third, shell);
});

test("token counts are offered for the agents whose plugin reads them", () => {
  const agents = [
    { id: "claude", builtin: true, capabilities: ["token_stats"] },
    { id: "codex", title: "Codex", capabilities: ["terminal", "token_stats"] },
    { id: "other", capabilities: ["terminal"] },
  ];
  assert.deepEqual(tokenStatsAgents(agents).map((agent) => agent.id), ["claude", "codex"]);
  assert.deepEqual(tokenStatsAgents(null), []);
  assert.equal(tokenUsageEndpoint(agents[0]), "/token-usage");
  assert.equal(tokenUsageEndpoint(undefined), "/token-usage");
  assert.equal(tokenUsageEndpoint({ id: "codex" }), "/agents/codex/token-usage");
  assert.equal(tokenUsageEndpoint({ id: "a b" }), "/agents/a%20b/token-usage");
});

test("a conversation moves to the agent's other signed-in accounts", () => {
  const apps = [{ app: "codex", accounts: [
    { id: "one", number: 1, enabled: true, status: "ready" },
    { id: "two", number: 2, enabled: true, status: "ready" },
    { id: "three", number: 3, enabled: false, status: "ready" },
    { id: "four", number: 4, enabled: true, status: "login" },
    { id: "five", number: 5, enabled: true, status: "ready", source: "default" },
  ] }];
  const tab = { terminalKind: "agent", agent: "codex", agent_account_id: "one", workspace: "/p", conversation: "older", source: "desktop" };
  assert.deepEqual(handoffTargets(tab, apps).map((account) => account.id), ["two", "five"]);
  // The application's own sign-in is not its own target.
  const own = { ...tab, agent_account_id: "five", agent_account_source: "default" };
  assert.deepEqual(handoffTargets(own, apps).map((account) => account.id), ["one", "two"]);
  assert.deepEqual(handoffTargets({ ...tab, agent: "unknown" }, apps), []);
  assert.deepEqual(handoffTargets({ terminalKind: "claude", agent: "codex" }, apps), []);
  const exact = { app: "codex", action: "handoff_by_id", id: "one", target: "two", workspace: "/p", conversation: "older", source: "desktop" };
  assert.deepEqual(handoffRequest(tab, "two"), exact);
  assert.deepEqual(handoffRequest(own, "two"), { ...exact, id: "default" });
  for (const missing of [{ workspace: "" }, { source: "" }, { conversation: undefined }, { conversation: "new" },
    { closed: true }, { agent_account_id: "" }]) {
    assert.deepEqual(handoffTargets({ ...tab, ...missing }, apps), []);
    assert.equal(handoffRequest({ ...tab, ...missing }, "two"), null);
  }
});
