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

// desktopOrigin says whether a Claude conversation began in Claude Desktop
// and has not gone on in a terminal: opening it then offers a choice
// instead of moving it to a terminal.
export function desktopOrigin(session) {
  return session?.source === "desktop" && session.also !== "cli";
}

// claudeGroups arranges a project's Claude conversations by where they
// began: the terminal's, then Claude Desktop's. Headings only with both.
export function claudeGroups(sessions) {
  const cli = (sessions || []).filter(session => session.source !== "desktop");
  const desktop = (sessions || []).filter(session => session.source === "desktop");
  const groups = [{ id: "cli", items: cli }, { id: "desktop", items: desktop }].filter(group => group.items.length);
  return { groups, headings: groups.length > 1 };
}

export const isCLI = source => (source.kind || source.id) === "cli";

// A terminal can be offered by a different plugin than its history reader.
// Both launch entries must follow the same preference, even for a CLI
// whose plugin provides only a terminal.
export function canStartTerminal(catalog, id) {
  const hidden = catalog?.hiddenSources;
  if (catalog?.cli?.disabled?.includes(id) || isHidden(hidden, id, "cli")) return false;
  const sources = catalog?.conversationAgents?.find(a => a.id === id)?.sources?.filter(isCLI);
  return !sources?.length || sources.some(source => !isHidden(hidden, id, source.id));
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

// The project offers the built-in CLI, then
// each agent source the phone can start a conversation of by sending the
// first message (its plugin continues conversations), then each agent's
// terminal. An agent with both is offered both ways.
export function newChoices(catalog) {
  const hidden = catalog?.hiddenSources;
  const builtin = catalog?.conversationAgents?.find(a => a.builtin);
  const choices = canStartTerminal(catalog, "claude") ? [{ kind: "claude", key: "claude", title: builtin?.title || "Claude Code" }] : [];
  for (const agent of catalog?.conversationAgents || []) {
    if (agent.builtin || agent.problem) continue;
    const sendable = (agent.sources || []).filter(source => source.send && !isHidden(hidden, agent.id, source.id)
      && (!isCLI(source) || !catalog.cli?.disabled?.includes(agent.id)));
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
    if (!canStartTerminal(catalog, agent.id)) continue;
    choices.push({ kind: "terminal", key: "terminal:" + agent.id, agent, title: agent.title || agent.id });
  }
  const preferred = catalog?.cli?.default;
  const first = choice => choice.kind === "claude" ? preferred === "claude"
    : choice.agent.id === preferred && (choice.kind === "terminal" || isCLI(choice.source));
  return preferred ? choices.sort((a, b) => Number(first(b)) - Number(first(a))) : choices;
}

// newTarget is the conversation a new chat becomes once its first message
// is sent: "new" until the computer names it.
export const isNewTarget = target => target?.id === "new";

// Sources the user keeps out of the project list, as the computer saves
// them: "agent:source", e.g. "claude:desktop" or "codex:cli".
export const sourceKey = (agent, source) => agent + ":" + source;
export function isHidden(hidden, agent, source) {
  return Array.isArray(hidden) && hidden.includes(sourceKey(agent, source));
}

// visibleClaudeSessions are Claude's conversations of the sources shown:
// a conversation begun in Claude Desktop is "desktop", any other "cli".
export function visibleClaudeSessions(sessions, hidden) {
  return (sessions || []).filter(session => !isHidden(hidden, "claude", session.source === "desktop" ? "desktop" : "cli"));
}

// claudeShown says whether the list shows Claude at all.
export const claudeShown = hidden => !isHidden(hidden, "claude", "cli") || !isHidden(hidden, "claude", "desktop");

// visibleReader is an agent with only the sources shown, or null when none
// is.
export function visibleReader(agent, hidden) {
  const sources = (agent?.sources || []).filter(source => !isHidden(hidden, agent.id, source.id));
  return sources.length ? { ...agent, sources } : null;
}
