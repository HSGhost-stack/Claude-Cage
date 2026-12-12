import { sessionSummary } from "./session-catalog.mjs";

// Pure helpers of every agent's conversations on the phone, kept apart so
// they can be tested without a browser.

const plain = /^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$/;

// conversationPath is a conversation's address under /api/mobile.
export function conversationPath(target) {
  return "/conversations/" + [target.agent, target.account, target.id].map(encodeURIComponent).join("/");
}

// validTarget says whether a remembered route still names a conversation.
export function validTarget(value) {
  return Boolean(value && typeof value === "object" && [value.agent, value.account, value.id].every(part => typeof part === "string" && plain.test(part)));
}

export const conversationKey = c => c.agent + "/" + c.account + "/" + c.id;

// The caller may be confirming a dialog opened before the latest poll.
// Recheck the exact row, including the workspace and source, before writing.
export function conversationEdit(catalog, target, kind, patch) {
  if (!catalog?.management || !catalog.ready || !validTarget(target) || isNewTarget(target) || !target.source || !target.workspace) return null;
  const row = catalog.conversations?.[target.workspace]?.find(item => conversationKey(item) === conversationKey(target) &&
    item.source === target.source);
  if (!row || (kind === "archive" && row.running)) return null;
  const path = conversationPath(target) + (kind === "archive" ? "/archive" : "/metadata");
  return { path, body: { workspace: target.workspace, source: target.source, ...patch } };
}

// Apply a confirmed edit to each cached project showing the same history.
// A provider can expose the same conversation through more than one source.
export function editedConversations(map, target, kind, patch) {
  const matches = item => conversationKey(item) === conversationKey(target);
  const next = { ...map };
  for (const [workspace, rows] of Object.entries(next)) {
    if (!rows.some(matches)) continue;
    if (kind === "archive") next[workspace] = rows.filter(item => !matches(item));
    else {
      const updated = rows.map(item => matches(item) ? { ...item, ...patch } : item);
      if (kind === "pin") updated.sort((a, b) => Number(Boolean(b.pinned)) - Number(Boolean(a.pinned)) || b.updated_at - a.updated_at);
      next[workspace] = updated;
    }
  }
  return next;
}

// sourceGroups arranges one agent's conversations by where they come from,
// in the order the agent declares its sources. Groups with nothing are
// left out; with a single group left, the list needs no headings.
export function sourceGroups(agent, conversations) {
  const sources = agent?.sources?.length ? agent.sources : [{ id: "", title: "" }];
  const groups = sources.map(source => ({ source, items: (conversations || []).filter(c => c.agent === agent.id && (c.source === source.id || !source.id)) }));
  const known = new Set(sources.map(source => source.id));
  const other = (conversations || []).filter(c => c.agent === agent.id && !known.has(c.source) && sources[0].id);
  if (other.length) groups[0].items = [...groups[0].items, ...other];
  const filled = groups.filter(group => group.items.length);
  return { groups: filled, headings: filled.length > 1 };
}

// sourceTitle names a source for a heading or a mark.
export function sourceTitle(agent, id) {
  return agent?.sources?.find(source => source.id === id)?.title || id;
}

// projectConversations are the conversations listed for a project.
export function projectConversations(map, project) {
  return (map && project && map[project.path]) || [];
}

// continueOptions are the ways a conversation's page offers to continue it:
// send in place (the conversation then says when it can take a message), a
// terminal, or the desktop window.
export function continueOptions(agent, conversation) {
  const source = agent?.sources?.find(entry => entry.id === conversation?.source) || null;
  return {
    send: Boolean(source?.send),
    terminal: Boolean(source?.terminal),
    desktop: Boolean(source?.desktop),
  };
}

// mergeTranscript keeps the last transcript when the computer answers that
// nothing changed (no body).
export function mergeTranscript(previous, next) {
  return next || previous;
}

// A session from the desktop first asks where to continue. Source IDs
// may differ from their kinds, even for a host-native session provider.
export function desktopOrigin(session, reader) {
  const kind = source => reader?.sources?.find(entry => entry.id === source)?.kind || source;
  return kind(session?.source) === "desktop" && kind(session.also) !== "cli";
}

export function visibleSessions(catalog, project) {
  const reader = catalog?.conversationAgents?.find(agent => agent.builtin);
  const folders = project?.folders?.length ? project.folders : [project?.path];
  return (catalog?.sessions || []).filter(session => folders.includes(session.workspace))
    .map(session => sessionSummary(session, reader))
    .filter(session => !isHidden(catalog.hiddenSources, session.agent, session.source));
}

export const isCLI = source => (source.kind || source.id) === "cli";

// A terminal can be offered by a different plugin than its history reader.
// Both launch entries must follow the same preference, even for a CLI
// whose plugin provides only a terminal.
export function canStartTerminal(catalog, id) {
  const hidden = catalog?.hiddenSources;
  if (catalog?.refreshFailed || catalog?.cli?.disabled?.includes(id) || isHidden(hidden, id, "cli")) return false;
  const sources = catalog?.conversationAgents?.find(a => a.id === id)?.sources?.filter(isCLI);
  return !sources?.length || sources.some(source => !isHidden(hidden, id, source.id));
}

// Handoff resumes this exact transcript in a new CLI terminal. Only the
// host can supply eligible accounts, including any alias for the default.
export function conversationHandoffTargets(catalog, target, view) {
  if (!catalog?.ready || !validTarget(target) || isNewTarget(target) || !view?.source || view.notice ||
    view.running || ["running", "queued"].includes(view.turns?.at(-1)?.status) ||
    !canStartTerminal(catalog, target.agent) || isHidden(catalog.hiddenSources, target.agent, view.source)) return [];
  const reader = catalog.conversationAgents?.find(agent => agent.id === target.agent);
  if (!reader || reader.builtin || reader.problem || !reader.sources?.some(source => source.id === view.source)) return [];
  return (reader.handoff_targets || []).filter(account => account.id && account.id !== target.account &&
    !(target.account === "default" && account.source === "default"));
}

export function settingsAgents(catalog) {
  const readers = [...(catalog?.conversationAgents || [])];
  for (const agent of catalog?.agents || []) {
    const index = readers.findIndex(a => a.id === agent.id);
    const reader = readers[index] || agent;
    if (reader.sources?.some(isCLI)) continue;
    const merged = { ...reader, sources: [...(reader.sources || []), { id: "cli", kind: "cli", title: "CLI" }] };
    if (index < 0) readers.push(merged);
    else readers[index] = merged;
  }
  return readers;
}

// The host-native session endpoint, source-specific chat adapters and
// terminals are separate ways to start. Never manufacture a default entry.
export function newChoices(catalog) {
  if (catalog?.refreshFailed) return [];
  const hidden = catalog?.hiddenSources;
  const choices = [];
  for (const agent of catalog?.conversationAgents || []) {
    if (agent.problem) continue;
    const terminal = canStartTerminal(catalog, agent.id);
    const sendable = (agent.sources || []).filter(source => source.send && !isHidden(hidden, agent.id, source.id)
      && (!isCLI(source) || terminal));
    if (agent.builtin) {
      if (sendable.some(isCLI)) {
        choices.push({ kind: "session", key: "session:" + agent.id, agent, title: agent.title || agent.id });
      }
      continue;
    }
    for (const source of sendable) {
      const accounts = agent.accounts?.length ? agent.accounts : [{ id: "default" }];
      const title = [agent.title || agent.id, sendable.length > 1 && (source.title || source.id)].filter(Boolean).join(" · ");
      for (const account of accounts) {
        choices.push({ kind: "conversation", key: ["chat", agent.id, source.id, account.id].join(":"),
          agent, source, account: account.id, title: accounts.length > 1 ? title + " · " + (account.title || account.id) : title });
      }
    }
  }
  for (const agent of catalog?.agents || []) {
    if (agent.problem || !canStartTerminal(catalog, agent.id)) continue;
    choices.push({ kind: "terminal", key: "terminal:" + agent.id, agent, title: agent.title || agent.id });
  }
  const preferred = catalog?.cli?.default;
  const first = choice => choice.agent.id === preferred && (choice.kind !== "conversation" || isCLI(choice.source));
  return preferred ? choices.sort((a, b) => Number(first(b)) - Number(first(a))) : choices;
}

// newTarget is the conversation a new chat becomes once its first message
// is sent: "new" until the computer names it.
export const isNewTarget = target => target?.id === "new";

// Sources the user keeps out of the project list, as the computer saves
// them: "agent:source".
export const sourceKey = (agent, source) => agent + ":" + source;
export function isHidden(hidden, agent, source) {
  return Array.isArray(hidden) && hidden.includes(sourceKey(agent, source));
}

// visibleReader is an agent with only the sources shown, or null when none
// is.
export function visibleReader(agent, hidden) {
  const sources = (agent?.sources || []).filter(source => !isHidden(hidden, agent.id, source.id));
  return sources.length ? { ...agent, sources } : null;
}
