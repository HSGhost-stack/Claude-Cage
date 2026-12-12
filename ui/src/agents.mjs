// The agents Cage knows, as GET /api/agents lists them: Claude, and every
// application a plugin or a built-in declaration describes. Pure helpers,
// kept apart so they can be tested without a browser. Nothing here names
// an application: what an agent offers comes from its capabilities.

import { loginTerminal, nativeProvider, terminalIdentity } from "./native-session-adapter.mjs";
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

// Providers opt in independently of their CLI and desktop capabilities.
export function tokenStatsAgents(agents) {
  return (agents || []).filter((agent) => can(agent, "token_stats"));
}

// tokenUsageEndpoint is where an agent's counts are read; Claude's own
// record has no agent in its path.
export function tokenUsageEndpoint(agent) {
  return agent && !agent.builtin ? "/agents/" + encodeURIComponent(agent.id) + "/token-usage" : "/token-usage";
}

// A terminal's scheduling ID can refer to the default home joined to
// the account list. Readers always address that home as "default".
function handoffSource(tab) {
  return tab.agent_account_source === AGENT_ACCOUNT_DEFAULT ? AGENT_ACCOUNT_DEFAULT : tab.agent_account_id;
}

export function hasExactConversation(tab) {
  return Boolean(isAgentTab(tab) && !tab.closed && tab.workspace && handoffSource(tab) &&
    tab.source && tab.conversation && tab.conversation !== "new");
}

export function handoffTargets(tab, apps) {
  if (!hasExactConversation(tab)) return [];
  const app = (apps || []).find((entry) => entry.app === tab.agent);
  const current = handoffSource(tab);
  return (app?.accounts || []).filter((account) => account.enabled && account.status === "ready" &&
    account.id !== current && account.id !== tab.agent_account_id &&
    !(current === AGENT_ACCOUNT_DEFAULT && account.source === AGENT_ACCOUNT_DEFAULT));
}

// Never ask a plugin to guess the conversation from its most recent file.
export function handoffRequest(tab, target) {
  if (!hasExactConversation(tab) || !target) return null;
  return { app: tab.agent, action: "handoff_by_id", id: handoffSource(tab),
    target, workspace: tab.workspace, conversation: tab.conversation, source: tab.source };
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

// Both protocols share one display model. Keep the raw tab untouched so
// relabeling a tab cannot change which host endpoint receives its actions.
export function terminalPresentation(tab, apps, agents, tr) {
  const native = nativeProvider(agents);
  const identity = terminalIdentity(tab, native);
  if (!identity) return null;
  const { id, account, source } = identity;
  const title = agents?.find(agent => agent.id === id)?.title || (id === native.id ? native.title : id);
  const profile = account && apps?.find(app => app.app === id)?.accounts?.find(item => item.id === account);
  const login = loginTerminal(tab);
  const label = accountTitle(profile) || (login ? tr("新账号登录") : account && id === native.id ? tr("{0} 账号", title) : "");
  const startup = source === "default";
  const detail = login ? tr("登录 · {0}", label) : startup && label ? tr("{0} · {1}（启动时账号）", title, label)
    : [title, label].filter(Boolean).join(" · ");
  return { label, number: profile?.number, detail, startup };
}

export function withAgentLabels(tabs, apps, agents, tr) {
  return tabs.map(tab => {
    const info = terminalPresentation(tab, apps, agents, tr);
    return info ? { ...tab, agentTab: true, accountLabel: info.label || undefined, accountNumber: info.number } : tab;
  });
}
