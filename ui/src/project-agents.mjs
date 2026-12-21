import { accountTitle, desktopPageKey } from "./app-accounts-state.mjs";
import { nativeProvider, sessionAgent, terminalIdentity } from "./native-session-adapter.mjs";
import { sessionVisible } from "./session-visibility.mjs";
import { agentAccounts, can, handoffTargets } from "./agents.mjs";
import { defaultTerminalAccount } from "./terminal-menu-state.mjs";

// Agent ids live in the registry. Only the built-in adapter uses the
// original Claude account/session protocol.
export function defaultLaunch(registry, profiles, apps, official) {
  const id = registry.cli?.default;
  if (!id || !registry.agents || registry.cli.disabled?.includes(id)) return null;
  const agent = registry.agents.find(item => item.id === id);
  if (!agent?.terminal || agent.problem) return null;
  if (agent.builtin) {
    if (!official) return { kind: agent.terminal.kind, title: agent.title };
    if (!profiles.accounts) return null;
    const accounts = profiles.accounts.filter(account => !account.browser_profile || account.email);
    const account = defaultTerminalAccount(accounts.filter(item => item.enabled));
    if (account === "login") return null;
    return { kind: agent.terminal.kind, title: agent.title, account, handoff: account === "auto" && profiles.scheduling?.switch_policy === "allow" };
  }
  if (!registry.terminal?.some(item => item.id === id)) return null;
  const app = apps?.find(entry => entry.app === id);
  if (agent.accounts && !app) return null;
  const accounts = agentAccounts(agent, apps);
  if (agent.accounts && app?.accounts?.length && !accounts.some(account => account.status === "ready")) return null;
  return { kind: "agent", title: agent.title, options: { agent: id, account: accounts.length ? "" : "default" } };
}

// A desktop may be installed independently of a terminal or a history reader.
// Only offer a project shortcut if there is an actual window to open.
export function desktopChoices(agents, pages, apps, builtinInstalled) {
  const choices = [];
  for (const agent of agents || []) {
    if (agent.problem || !can(agent, "desktop")) continue;
    const page = pages.find(page => page.key === desktopPageKey(agent) && !page.unsupported);
    if (agent.builtin ? !builtinInstalled : !page) continue;
    const base = { agent: agent.id, builtin: agent.builtin, title: agent.title };
    if (agent.builtin) {
      choices.push({ ...base, account: "default" });
      continue;
    }
    // An empty account follows the application preference. "default" is
    // reserved for the original window, including chats that belong to it.
    choices.push({ ...base, account: "", pending: page.accountsPending });
    if (apps?.find(app => app.app === agent.id)?.preferred_desktop) {
      choices.push({ ...base, account: "default" });
    }
    for (const account of agentAccounts(agent, apps)) {
      if (account.source === "default" || account.status !== "ready") continue;
      choices.push({ ...base, account: account.id, label: accountTitle(account) });
    }
  }
  return choices;
}

export function chatChoices(readers, disabled = []) {
  const choices = [];
  for (const reader of readers || []) {
    if (reader.builtin || reader.problem) continue;
    for (const source of reader.sources || []) {
      if (!source.send || (source.kind === "cli" && disabled.includes(reader.id))) continue;
      const accounts = reader.accounts?.length ? reader.accounts : [{ id: "default" }];
      for (const account of accounts) {
        choices.push({ agent: reader.id, account: account.id, account_title: account.title, id: "new",
          source: source.id, kind: source.kind, sourceTitle: source.title, agentTitle: reader.title || reader.id });
      }
    }
  }
  return choices;
}

// History ids are scoped to one agent and account. New chats additionally
// need a project and source to keep their drafts separate.
export const chatKey = item => JSON.stringify([item.agent, item.account, item.id, item.workspace, item.source]);

// A history row must never go through the terminal's "latest" fallback.
export function historyHandoff(chat, registry, apps) {
  const agent = registry.terminal?.find(item => item.id === chat.agent);
  if (!can(agent, "handoff_by_id") || chat.running || !chat.source || !chat.id || chat.id === "new") return null;
  const tab = { terminalKind: "agent", agent: chat.agent, agent_account_id: chat.account,
    accountTitle: chat.account_title, workspace: chat.workspace, source: chat.source, conversation: chat.id, title: chat.title };
  return handoffTargets(tab, apps).length ? tab : null;
}

export function projectGroupsBySource(rows, sessions, readers, registry, conversations, hidden, accountLabel) {
  const provider = nativeProvider(registry, readers);
  const groups = new Map();
  const titles = new Map((registry || []).map(agent => [agent.id, agent.title]));
  const readersByID = new Map((readers || []).map(reader => [reader.id, reader]));
  const sessionByID = new Map(sessions.map(session => [session.id, session]));
  function groupFor(id, kind, source) {
    const key = JSON.stringify([id, kind, source]);
    if (!groups.has(key)) {
      const reader = readersByID.get(id);
      const title = titles.get(id) || reader?.title || id;
      const sourceTitle = reader?.sources?.find(item => item.id === source)?.title;
      groups.set(key, { key, id, kind, sourceTitle, title, rows: [], conversations: [] });
    }
    return groups.get(key);
  }
  for (const row of rows) {
    const session = sessionByID.get(row.cli_session_id);
    const identity = terminalIdentity(row, provider);
    const id = session ? sessionAgent(session, provider) : identity?.id || "";
    const kind = session?.kind || session?.source || (id ? "cli" : "");
    const account = session?.account_id || session?.account || identity?.account;
    // A live tab is still the user's way to reach and close its terminal.
    if ((row.historySession || row.closed) && !sessionVisible(hidden, id, kind, account)) continue;
    const declared = readersByID.get(id)?.sources?.filter(item => item.kind === kind);
    const source = declared?.length === 1 ? declared[0].id : kind;
    const label = session?.account_label || session?.account_title;
    groupFor(id, kind, source).rows.push(row.historySession && (label || account)
      ? { ...row, accountLabel: accountLabel ? accountLabel(id, account, label) : label } : row);
  }
  for (const item of conversations || []) {
    if (!sessionVisible(hidden, item.agent, item.kind, item.account)) continue;
    groupFor(item.agent, item.kind, item.source).conversations.push(item);
  }
  const order = new Map();
  for (const { id } of [...(registry || []), ...(readers || [])]) {
    if (!order.has(id)) order.set(id, order.size);
  }
  const rank = group => !group.id ? Infinity : order.get(group.id) ?? order.size;
  return [...groups.values()].sort((a, b) => rank(a) - rank(b) ||
    a.id.localeCompare(b.id) || Number(b.kind === "cli") - Number(a.kind === "cli"));
}
