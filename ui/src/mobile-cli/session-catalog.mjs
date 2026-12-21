import { desktopOwner, legacyProvider, sessionAgent } from "../native-session-adapter.mjs";

// The original phone protocol had one session provider and a desktop
// endpoint with no app parameter. Only use its defaults on hosts without
// the catalog endpoints. An explicit empty list has no implied providers.
const legacyReader = {
  ...legacyProvider, builtin: true, sources: [
    { id: "cli", kind: "cli", title: "CLI", send: true, terminal: true },
    { id: "desktop", kind: "desktop", title: "桌面版", terminal: true, desktop: true },
  ],
};

export async function readAgentDirectory(request) {
  try {
    return await request("/agents");
  } catch (error) {
    if (error.status !== 404 && error.status !== 405) throw error;
    return { agents: [legacyReader], legacy: true };
  }
}

export function desktopAppsOf(result, directory) {
  const provider = directory?.agents?.find(agent => agent.builtin);
  if (!result?.apps) return directory?.legacy && provider ? [{ id: provider.id, title: provider.desktop_title || provider.title, builtin: true }] : [];
  // Before the flag was added, only the session directory named the built-in app.
  return result.apps.map(app => app.builtin == null && app.id === provider?.id ? { ...app, builtin: true } : app);
}

export function sessionSummary(session, reader) {
  const sourceID = source => source && (reader?.sources?.find(entry => entry.id === source)?.id ||
    reader?.sources?.find(entry => entry.kind === source)?.id || source);
  return { ...session, agent: sessionAgent(session, reader || legacyProvider), source: sourceID(session.source || "cli"), also: sourceID(session.also),
    running_source: session.running_source ?? (desktopOwner(session) ? "desktop" : "") };
}

// Native history is served by /cli/sessions even when its rows now carry
// an agent id. Only rows from /conversations use the account-scoped API.
export const historySession = (item, workspace) => ({ ...item, workspace, pluginHistory: true });

export function desktopAppOf(value) {
  if (!value || typeof value.app !== "string" || !/^[a-z0-9][a-z0-9._-]{0,63}$/.test(value.app)) return null;
  const account = typeof value.account === "string" && /^(?:[0-9a-f]{24}|default)$/.test(value.account) ? value.account : "";
  if (value.account && !account) return null;
  return { app: value.app, account, title: typeof value.title === "string" ? value.title.slice(0, 80) : "" };
}

// Only an absent preference means the original window. A stale preference
// must not turn into an empty account in /desktop/open.
export function desktopEntryAccount(app) {
  if (!app.preferred_desktop) return { id: "" };
  return app.accounts?.find(a => a.id === app.preferred_desktop && a.enabled !== false && a.source !== "default") ?? null;
}

export function desktopForConversation(apps, target) {
  if (!target?.agent || !target.account) return null;
  const app = apps?.find(entry => entry.id === target.agent);
  if (!app) return null;
  // Keep an explicit default owner on the wire so opening the display can
  // fail safely if the binding changed since the catalog was fetched.
  const bound = app.default_account_id === target.account;
  const account = target.account === "default" && !bound && !app.builtin ? "" : target.account;
  if (account && !bound && !app.accounts?.some(entry => entry.id === account)) return null;
  return desktopAppOf({ app: app.id, account, title: app.title });
}

export function desktopForSession(apps, session, provider) {
  if (!session || !provider?.builtin) return null;
  const agent = sessionAgent(session, provider);
  if (agent !== provider.id) return null;
  const account = session.account_id || (session.default_home ? "default" : "");
  return desktopForConversation(apps, { agent, account });
}

// Hosts that predate capabilities reported management and eligible
// accounts individually. An explicit list, including [], is authoritative.
export function conversationFeatures(directory, views) {
  const caps = directory?.capabilities;
  const capabilities = Array.isArray(caps) ? caps.filter(name => typeof name === "string")
    : caps === undefined ? [
      ...(views?.some(view => view.agent) ? ["conversation.views"] : []),
      ...(directory?.management === true ? ["conversation.management"] : []),
      ...(directory?.agents?.some(agent => agent.handoff_targets?.length) ? ["conversation.handoff"] : []),
    ] : [];
  const agents = directory?.agents || [];
  return {
    capabilities, management: capabilities.includes("conversation.management"),
    conversationAgents: capabilities.includes("conversation.handoff") ? agents
      : agents.map(agent => agent.handoff_targets ? { ...agent, handoff_targets: [] } : agent),
  };
}

// Map only the ID in a conversation URL. Query strings (including known
// tokens), source IDs, provider IDs and desktop requests stay untouched.
export function mobileWirePath(path) {
  return path.replace(/^(\/conversations\/[A-Za-z0-9_-]+\/[A-Za-z0-9_-]+\/)([^/?]+)/,
    (_, prefix, id) => prefix + id.replace(/%3a|:/gi, "~"));
}


// A missing host decoder cannot be fixed by a UI update. Report it
// before issuing a request that an old peer would reject as not found.
export function needsRouteUpgrade(catalog, path) {
  return !catalog?.capabilities?.includes("conversation.route-tilde") && path !== mobileWirePath(path);
}
