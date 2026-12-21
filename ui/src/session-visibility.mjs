import { nativeProvider, sessionAgent, terminalIdentity } from "./native-session-adapter.mjs";
import { accountTitle } from "./app-accounts-state.mjs";

// Missing account IDs represent the default home. The shorter key is the
// parent switch, so temporarily hiding a source preserves its account choices.
export const visibilityKey = (agent, kind, account) =>
  JSON.stringify(account == null ? [agent, kind] : [agent, kind, account || "default"]);

export function sessionVisible(hidden, agent, kind, account) {
  return !agent || !hidden?.size || (!hidden.has(visibilityKey(agent, kind)) &&
    !hidden.has(visibilityKey(agent, kind, account || "default")));
}

// A plugin can register its default login as a managed account. Terminal
// records then refer to that account ID, but readers use "default". Apply
// the same preference to both without persisting an obsolete alias.
export function withDefaultAliases(hidden, apps) {
  const result = new Set(hidden);
  for (const app of apps || []) {
    const account = app.accounts?.find(entry => entry.source === "default");
    if (!account) continue;
    for (const kind of ["cli", "desktop"]) {
      if (hidden.has(visibilityKey(app.app, kind, "default"))) result.add(visibilityKey(app.app, kind, account.id));
    }
  }
  return result;
}

export function initialHidden(disabled = [], removedDesktops = []) {
  const hidden = new Set(disabled.map(id => visibilityKey(id, "cli")));
  for (const id of removedDesktops) hidden.add(visibilityKey(id, "desktop"));
  return hidden;
}

export function readHidden(raw) {
  if (raw == null) return null;
  const entries = JSON.parse(raw);
  if (!Array.isArray(entries) || !entries.every(item => typeof item === "string")) throw new Error("storage");
  return new Set(entries);
}

// Include agents with no terminal and accounts known only through history.
// Names are for display only and never form part of a saved preference.
export function sessionCatalog({ agents, readers, apps, sessions, tabs, visibility, accountLabel }) {
  const provider = nativeProvider(agents, readers);
  const groups = new Map();
  const defaults = new Map();
  const group = (id, title) => {
    if (!groups.has(id)) groups.set(id, { id, title: title || id, kinds: new Set(), accounts: new Map() });
    return groups.get(id);
  };
  const add = (item, id, title) => {
    if (!id || id === defaults.get(item.id)) id = "default";
    if (!item.accounts.get(id)) item.accounts.set(id, id === "default" && title === "默认账号" ? "" : title || "");
  };
  for (const agent of agents || []) {
    const item = group(agent.id, agent.title);
    if (agent.terminal) item.kinds.add("cli");
    if (agent.desktop_app_id || agent.capabilities?.includes("desktop")) item.kinds.add("desktop");
  }
  for (const reader of readers || []) {
    const item = group(reader.id, reader.title);
    for (const source of reader.sources || []) item.kinds.add(source.kind);
    for (const account of reader.accounts || []) add(item, account.id, account.title);
  }
  for (const app of apps || []) {
    const item = group(app.app, app.title);
    for (const account of app.accounts || []) {
      if (account.source === "default") defaults.set(app.app, account.id);
      add(item, account.id, accountTitle(account));
    }
  }
  for (const session of sessions || []) {
    const id = sessionAgent(session, provider);
    const item = group(id, id === provider.id ? provider.title : session.agent_title);
    item.kinds.add(session.kind || session.source || "cli");
    add(item, session.account_id || session.account, session.account_label || session.account_title);
  }
  for (const tab of tabs || []) {
    const identity = terminalIdentity(tab, provider);
    if (!identity) continue;
    const item = group(identity.id, identity.id === provider.id ? provider.title : null);
    item.kinds.add("cli");
    add(item, identity.account, tab.accountLabel);
  }
  return [...groups.values()].filter(item => item.kinds.size).map(item => {
    const accounts = [...item.accounts].filter(([id]) => id !== "default");
    // A hidden default must remain reachable after removal of the last named account.
    const defaultHidden = [...item.kinds].some(kind => visibility?.hidden.has(visibilityKey(item.id, kind, "default")));
    if (accounts.length || defaultHidden) accounts.unshift(["default", item.accounts.get("default")]);
    return { ...item, accounts: accountLabel
      ? accounts.map(([id, name]) => [id, accountLabel(item.id, id, name)]) : accounts };
  });
}
