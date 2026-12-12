import { canStartTerminal, visibleReader } from "./agent-conversations.mjs";
// Pure helpers of the phone's agent terminal, kept apart so they can be
// tested without a browser.

// A terminal's identifier as the host makes it.
export const terminalID = /^[0-9a-f]{16}$/;

// The most typed input one request carries, under the host's own limit
// (bytes; a character is at most four).
export const INPUT_CHARACTERS = 8000;

// Keys a phone's keyboard lacks, with what each sends.
export const terminalKeys = [
  ["Esc", "\x1b"], ["Tab", "\t"], ["Ctrl+C", "\x03"], ["Ctrl+D", "\x04"],
  ["←", "\x1b[D"], ["↑", "\x1b[A"], ["↓", "\x1b[B"], ["→", "\x1b[C"], ["⏎", "\r"],
];

export const terminalPath = (id) => "/terminals/" + encodeURIComponent(id);

// projectTerminals are the open agent terminals that belong to a project:
// started in its folder or in one of the folders bound to it.
export function projectTerminals(terminals, project) {
  const folders = project?.folders?.length ? project.folders : [project?.path];
  return (terminals || []).filter((terminal) => folders.includes(terminal.workspace));
}

// agentGroups arranges a project's side of the catalog by agent, so each
// agent is listed under its own name, with what is open
// and a way to start more. First the agents a terminal can be started of,
// each with its open terminals; then terminals whose agent cannot start
// one now (its plugin was turned off while they run), which can still be
// opened; last the agents the host names as out of the phone's reach, with
// the host's reason.
export function agentGroups(catalog, project) {
  const open = projectTerminals(catalog?.terminals, project);
  const groups = (catalog?.agents || []).filter(agent => !agent.problem && canStartTerminal(catalog, agent.id)).map((agent) => ({
    id: agent.id, title: agent.title || agent.id, agent, terminals: open.filter((terminal) => terminal.agent === agent.id),
  }));
  const known = new Set(groups.map((group) => group.id));
  for (const terminal of open) {
    if (known.has(terminal.agent)) continue;
    const id = terminal.agent || "";
    let group = groups.find((entry) => entry.id === id && !entry.agent);
    if (!group) {
      // A hidden launcher still owns the title and account labels of its
      // open terminals. Keep that metadata separate from launch permission.
      const owner = catalog?.agents?.find(agent => agent.id === id);
      groups.push(group = { id, title: owner?.title || id || terminal.title || "", agent: null, owner, terminals: [] });
    }
    group.terminals.push(terminal);
  }
  for (const entry of catalog?.unavailable_agents || []) {
    if (!entry?.id || groups.some((group) => group.id === entry.id)) continue;
    groups.push({ id: entry.id, title: entry.title || entry.id, agent: null, terminals: [], reason: entry.reason || "" });
  }
  // Agents whose conversations a plugin reads have them listed too.
  const listed = catalog?.conversations?.[project?.path] || [];
  for (const all of catalog?.conversationAgents || []) {
    if (all.builtin) continue;
    // Sources the user keeps out of the list are left out; an agent with
    // none left and nothing else to offer is not listed at all.
    const reader = visibleReader(all, catalog?.hiddenSources);
    let group = groups.find((entry) => entry.id === all.id);
    if (!reader) {
      if (group && !group.agent && !group.terminals.length) groups.splice(groups.indexOf(group), 1);
      continue;
    }
    if (!group) groups.push(group = { id: reader.id, title: reader.title || reader.id, agent: null, terminals: [] });
    group.reader = reader;
    group.conversations = listed.filter((item) => item.agent === reader.id && reader.sources.some((source) => source.id === item.source));
  }
  return groups;
}

// hasAgents says whether the catalog names any agent besides the session provider, which
// is when the lists say whose conversations each part holds.
export function hasAgents(catalog) {
  return Boolean(catalog?.agents?.length || catalog?.terminals?.length || catalog?.unavailable_agents?.length ||
    catalog?.conversationAgents?.some((agent) => !agent.builtin));
}

// terminalAccount is the name of the account a terminal runs as, to tell
// two terminals of one agent apart: "#2 work", or "" when the agent has a
// single sign-in or the account is no longer listed.
export function terminalAccount(agent, terminal) {
  const account = (agent?.accounts || []).find((entry) => entry.id === terminal?.agent_account_id);
  if (!account) return "";
  return ("#" + account.number + " " + (account.title || "")).trim();
}

// startAccount is the account a terminal started from the phone runs as:
// the scheduling's pick, or the application's own sign-in when the agent
// has accounts and none of them can be used yet.
export function startAccount(agent) {
  const accounts = agent?.accounts || [];
  return accounts.length && !accounts.some((account) => account.ready) ? "default" : "";
}

// decodeOutput turns a piece of output, sent as base64, into its bytes.
// The terminal decodes the bytes itself, across pieces that end inside a
// character.
export function decodeOutput(data) {
  if (!data) return new Uint8Array(0);
  const text = atob(data);
  const bytes = new Uint8Array(text.length);
  for (let i = 0; i < text.length; i++) bytes[i] = text.charCodeAt(i);
  return bytes;
}

// nextPosition is where the next read starts: the end of this piece, or
// the last position when the answer names none.
export function nextPosition(position, out) {
  return Number.isSafeInteger(out?.end) && out.end >= 0 ? out.end : position;
}

// inputPieces splits typed input into the piece to send now and the rest,
// never between the two halves of one character.
export function inputPieces(pending, limit = INPUT_CHARACTERS) {
  if (pending.length <= limit) return [pending, ""];
  let cut = limit;
  const code = pending.charCodeAt(cut - 1);
  if (code >= 0xd800 && code <= 0xdbff) cut--;
  return [pending.slice(0, cut), pending.slice(cut)];
}

// retryDelay is how long to wait before reading again after a failure:
// longer each time, to a limit.
export function retryDelay(failures) {
  return Math.min(8000, 1000 * 2 ** Math.min(failures, 3));
}
