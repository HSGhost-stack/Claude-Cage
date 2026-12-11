// The agents Cage knows, as GET /api/agents lists them: Claude, and every
// application a plugin or a built-in declaration describes. Pure helpers,
// kept apart so they can be tested without a browser. Nothing here names
// an application: what an agent offers comes from its capabilities.

import { accountTitle } from "./app-accounts-state.mjs";

// The kind of a terminal that runs a declared agent's program.
export const AGENT_TERMINAL = "agent";
// Account choices of a terminal request besides an account's own ID.
export const AGENT_ACCOUNT_AUTO = "auto";
export const AGENT_ACCOUNT_DEFAULT = "default";

// can reports whether an agent has a capability.
export function can(agent, capability) {
  return Boolean(agent?.capabilities?.includes(capability));
}

// terminalAgents are the agents the terminal menu offers besides Claude,
// which keeps its own entry: those with a terminal program that can run.
export function terminalAgents(agents) {
  return (agents || []).filter((agent) => !agent.builtin && agent.terminal?.kind === AGENT_TERMINAL && !agent.problem);
}

// agentAccounts are the accounts a terminal of the agent can start with:
// the enabled ones of its list, in the list's order.
export function agentAccounts(agent, apps) {
  if (!agent?.accounts) return [];
  const app = (apps || []).find((entry) => entry.app === agent.id);
  return (app?.accounts || []).filter((account) => account.enabled);
}

// agentAccountChoices are the options of the account picker: the
// scheduling's pick when there are accounts to pick from, each account,
// then the application's own sign-in unless the list already has it.
export function agentAccountChoices(agent, apps) {
  const accounts = agentAccounts(agent, apps);
  const choices = [];
  if (accounts.length > 0) choices.push({ value: AGENT_ACCOUNT_AUTO, kind: "auto" });
  for (const account of accounts) {
    choices.push({ value: account.id, kind: "account", account, title: accountTitle(account), ready: account.status === "ready" });
  }
  if (!accounts.some((account) => account.source === AGENT_ACCOUNT_DEFAULT)) {
    choices.push({ value: AGENT_ACCOUNT_DEFAULT, kind: "default" });
  }
  return choices;
}

// needsLaunchForm reports whether starting the agent's terminal has
// anything to choose: an account, or continuing the last conversation.
export function needsLaunchForm(agent, apps) {
  return Boolean(agent?.terminal?.resume) || agentAccounts(agent, apps).length > 0;
}

// agentTerminalRequest is the body that asks for an agent's terminal.
export function agentTerminalRequest(workspace, { agent, account, resume } = {}) {
  return {
    workspace,
    kind: AGENT_TERMINAL,
    agent,
    ...(account && { agent_account_id: account }),
    ...(resume && { agent_resume: true }),
  };
}

// tokenStatsAgents are the agents besides Claude whose token counts Cage
// collects: those whose accounts plugin reads them.
export function tokenStatsAgents(agents) {
  return (agents || []).filter((agent) => !agent.builtin && can(agent, "token_stats"));
}

// tokenUsageEndpoint is where an agent's counts are read; Claude's own
// record has no agent in its path.
export function tokenUsageEndpoint(agent) {
  return agent ? "/agents/" + encodeURIComponent(agent.id) + "/token-usage" : "/token-usage";
}

// handoffTargets are the accounts a tab's conversation can move to: the
// agent's other accounts that are enabled and signed in.
export function handoffTargets(tab, apps) {
  if (!isAgentTab(tab)) return [];
  const app = (apps || []).find((entry) => entry.app === tab.agent);
  const current = tab.agent_account_id || AGENT_ACCOUNT_DEFAULT;
  return (app?.accounts || []).filter((account) => account.enabled && account.status === "ready" &&
    account.id !== current && !(current === AGENT_ACCOUNT_DEFAULT && account.source === AGENT_ACCOUNT_DEFAULT));
}

// handoffRequest is the body that moves a tab's conversation to target.
export function handoffRequest(tab, target) {
  return { app: tab.agent, action: "handoff", id: tab.agent_account_id || AGENT_ACCOUNT_DEFAULT, target, workspace: tab.workspace || "" };
}

// isAgentTab reports whether a terminal tab runs a declared agent.
export function isAgentTab(tab) {
  return tab?.terminalKind === AGENT_TERMINAL && Boolean(tab.agent);
}

// agentTabAccount names the account an agent's tab runs as: its title and
// number, empty for the application's own sign-in.
export function agentTabAccount(tab, apps) {
  if (!isAgentTab(tab) || !tab.agent_account_id) return { label: "", number: undefined };
  const app = (apps || []).find((entry) => entry.app === tab.agent);
  const account = (app?.accounts || []).find((entry) => entry.id === tab.agent_account_id);
  return { label: account ? accountTitle(account) : "", number: account?.number || undefined };
}

// agentTitle is the name of the agent a tab runs, as its declaration has
// it; the tab's own word when the agent is no longer listed.
export function agentTitle(tab, agents) {
  return (agents || []).find((agent) => agent.id === tab?.agent)?.title || tab?.agent || "";
}

// withAgentLabels gives each agent tab the label and number the tab strip
// shows for an account, as Claude's tabs carry theirs.
export function withAgentLabels(tabs, apps) {
  return tabs.map((tab) => {
    if (!isAgentTab(tab)) return tab;
    const { label, number } = agentTabAccount(tab, apps);
    return { ...tab, agentTab: true, ...(label && { claudeLabel: label }), ...(number && { claudeAccountNumber: number }) };
  });
}
