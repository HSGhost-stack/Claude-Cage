// Only the original session/terminal protocol omits its provider identity.
// Never assign that fallback to an explicitly identified plugin or a shell.
export const legacyProvider = { id: "claude", title: "Claude", desktop_title: "Claude Desktop", terminal: { kind: "claude" } };

export function nativeProvider(agents, readers) {
  return agents?.find(agent => agent.builtin) || readers?.find(reader => reader.builtin) || legacyProvider;
}

export function sessionAgent(session, provider) {
  return session.agent_id || session.agent || provider.id;
}

export function desktopOwner(session) {
  return session?.running_source ? session.running_source === "desktop" : Boolean(session?.claude_desktop);
}

export function loginTerminal(tab) {
  return (tab?.terminalKind || tab?.kind) === "claude-login";
}

export function terminalIdentity(tab, provider = legacyProvider) {
  if (!tab) return null;
  const kind = tab.terminalKind || tab.kind;
  if (tab.agent) return { id: tab.agent, account: tab.agent_account_id, source: tab.agent_account_source };
  if (tab.cli_session_id || tab.claude_account_id || loginTerminal(tab) ||
      kind === legacyProvider.terminal.kind || (kind && kind === provider.terminal?.kind && kind !== "agent")) {
    return { id: provider.id, account: tab.claude_account_id, source: tab.claude_account_source };
  }
  return null;
}

export function nativeTerminalRequest(workspace, kind, account, handoff) {
  return { workspace, kind, ...(account && { claude_account_id: account }),
    ...(handoff !== undefined && { auto_handoff: handoff }) };
}

export function nativeChat(session, provider) {
  return { ...session, builtin: true, agent: sessionAgent(session, provider), account: session.account_id || "default",
    account_title: session.account_label, kind: session.source };
}
