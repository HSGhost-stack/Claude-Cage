// Pure helpers of what plugins add to the phone, kept apart so they can be
// tested without a browser.

// viewKey names a plugin's view on the phone: "<plugin>/<view>".
export const viewKey = view => view.plugin + "/" + view.id;

// resultText is what an action's tool answered, as a short text to show.
export function resultText(result) {
  const text = (result?.content || []).filter(part => part?.type === "text" && typeof part.text === "string").map(part => part.text).join("\n").trim();
  return text.length > 300 ? text.slice(0, 300) + "…" : text;
}

// Only a provider that already reads this source may open automatically.
// Standalone renderers (and all renderers of the host's own sessions)
// need an explicit choice. Never pass a transcript, title, home or path.
export function conversationViews(catalog, row, base) {
  if (!base || !row?.id || row.id === "new" || !catalog?.ready || catalog.refreshFailed ||
    !catalog.capabilities?.includes("conversation.views")) return null;
  const reader = catalog.conversationAgents?.find(agent => agent.id === row.agent);
  const source = reader?.sources?.find(entry => entry.id === row.source);
  if (!source || reader.problem || catalog.hiddenSources?.includes(row.agent + ":" + row.source)) return null;
  const pages = catalog.views?.filter(view => view.kind === "page" && view.agent === row.agent && view.entry && !view.unavailable);
  if (!pages?.length) return null;
  const owner = reader.builtin ? "" : source.provider;
  const own = pages.filter(view => view.plugin === owner);
  const context = { agent: row.agent, source: row.source, id: row.id,
    account: reader.builtin ? row.account_id || (row.default_home ? "default" : "") : row.account };
  return { pages, context, owner, automatic: own.length === 1 ? viewKey(own[0]) : "" };
}
