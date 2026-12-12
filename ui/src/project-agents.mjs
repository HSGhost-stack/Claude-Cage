import { agentAccounts } from "./agents.mjs";
import { defaultTerminalAccount } from "./terminal-menu-state.mjs";

// Agent ids live in the registry. Only the built-in adapter uses the
// original Claude account/session protocol.
export function defaultLaunch(registry, profiles, apps, official) {
  const id = registry.cli?.default;
  if (!id || !registry.agents || registry.cli.disabled?.includes(id)) return null;
  const agent = registry.agents.find(item => item.id === id);
  if (!agent?.terminal || agent.problem) return null;
  if (agent.builtin) {
    if (!official) return { kind: "claude", title: agent.title };
    if (!profiles.accounts) return null;
    const accounts = profiles.accounts.filter(account => !account.browser_profile || account.email);
    const account = defaultTerminalAccount(accounts.filter(item => item.enabled));
    if (account === "login") return null;
    return { kind: "claude", title: agent.title, account, handoff: account === "auto" && profiles.scheduling?.switch_policy === "allow" };
  }
  if (!registry.terminal?.some(item => item.id === id)) return null;
  const app = apps?.find(entry => entry.app === id);
  if (agent.accounts && !app) return null;
  const accounts = agentAccounts(agent, apps);
  if (app?.accounts?.length && !accounts.some(account => account.status === "ready")) return null;
  return { kind: "agent", title: agent.title, options: { agent: id, account: accounts.length ? "" : "default" } };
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

export function projectGroupsBySource(rows, sessions, readers, registry, conversations) {
  const groups = new Map();
  const titles = new Map((registry || []).map(agent => [agent.id, agent.title]));
  const readersByID = new Map((readers || []).map(reader => [reader.id, reader]));
  const sessionByID = new Map(sessions.map(session => [session.id, session]));
  function groupFor(id, kind, source) {
    const key = JSON.stringify([id, kind, source]);
    if (!groups.has(key)) {
      const reader = readersByID.get(id);
      const title = reader?.title || titles.get(id) || id;
      const sourceTitle = reader?.sources?.find(item => item.id === source)?.title;
      groups.set(key, { key, id, kind, sourceTitle, title, rows: [], conversations: [] });
    }
    return groups.get(key);
  }
  for (const row of rows) {
    const session = sessionByID.get(row.cli_session_id);
    const builtin = session || row.cli_session_id || row.terminalKind === "claude" || row.terminalKind === "claude-login";
    const id = builtin ? "claude" : row.agent || "";
    const kind = session?.source || (id ? "cli" : "");
    const declared = readersByID.get(id)?.sources?.filter(item => item.kind === kind);
    const source = declared?.length === 1 ? declared[0].id : kind;
    groupFor(id, kind, source).rows.push(row.historySession && session?.account_label
      ? { ...row, claudeLabel: session.account_label } : row);
  }
  for (const item of conversations || []) {
    groupFor(item.agent, item.kind, item.source).conversations.push(item);
  }
  const order = new Map(["claude", ...(readers || []).filter(a => !a.builtin).map(a => a.id)]
    .map((id, index) => [id, index]));
  const rank = group => !group.id ? Infinity : order.get(group.id) ?? order.size;
  return [...groups.values()].sort((a, b) => rank(a) - rank(b) ||
    a.id.localeCompare(b.id) || Number(b.kind === "cli") - Number(a.kind === "cli"));
}
