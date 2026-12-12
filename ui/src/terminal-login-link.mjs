// Match printed links in xterm's wrapped buffer. OSC 8 links also use this
// exact destination check before opening the guest's private login tab.
export const claudeLoginLink = /https:\/\/(?:claude\.ai|claude\.com|console\.anthropic\.com|platform\.claude\.com|platform\.anthropic\.com)\/(?:cai\/)?oauth\/authorize\/?\?[^\s"'<>\\\x1b]+/i;

export function isClaudeLoginLink(uri) {
  const match = claudeLoginLink.exec(uri);
  return uri.length <= 8192 && match?.[0] === uri;
}

// Agent declarations contain literal endpoints, never regular expressions.
// The host repeats the check against the current terminal's own adapter.
export function terminalLoginPattern(agent, endpoints) {
  if (!agent) return claudeLoginLink;
  if (!endpoints?.length) return null;
  const paths = endpoints.map(path => path.replace(/[.*+?^${}()|[\]\\]/g, "\\$&"));
  return new RegExp('(?:' + paths.join("|") + ')' + String.raw`\/?\?[^\s"'<>\\\x1b]+`);
}

export function isTerminalLoginLink(uri, pattern) {
  return Boolean(pattern && uri.length <= 8192 && pattern.exec(uri)?.[0] === uri);
}
