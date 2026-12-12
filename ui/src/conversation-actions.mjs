// Match the live transcript rather than a remembered project row. A plugin
// can serve more than one source, each with a different set of actions.
export function actionSource(reader, target, view, workspace) {
  if (!workspace || !target?.id || target.id === "new" || target.builtin || reader?.builtin || reader?.problem ||
      !view?.source || target.agent !== reader?.id || target.id !== view.id || target.account !== view.account ||
      target.agent !== view.agent || view.running || view.active || view.notice ||
      ["running", "queued"].includes(view.turns?.at(-1)?.status)) return null;
  const source = reader?.sources?.find(entry => entry.id === view.source);
  if (!source?.provider || !Array.isArray(source.actions) || !source.actions.length) return null;
  return source;
}

export function confirmedConversationAction(source, actionID, workspace, value, requestID) {
  const action = source?.actions?.find(entry => entry.id === actionID);
  const input = value.trim();
  if (!action?.title || !action.confirm || !source.provider || !workspace || !requestID ||
      Boolean(input) !== Boolean(action.input) || [...input].length > 256 || /[\r\n]/.test(input)) return null;
  return { workspace, source: source.id, provider: source.provider, action, confirmed: true, request_id: requestID,
    ...(input ? { input } : {}) };
}
