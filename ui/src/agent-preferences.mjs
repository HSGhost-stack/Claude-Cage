// Only older hosts without the registry settings map use these fields.
// Current hosts expose every adapter, including bundled ones, by registry ID.
const legacyFields = { command: "claude_terminal_command", reuse_login: "reuse_claude_login" };
const legacyAdapter = (agent, settings) => !settings?.agent_preferences && agent.builtin;

function readPreference(agent, settings) {
  if (legacyAdapter(agent, settings)) {
    return { command: settings?.[legacyFields.command], reuse_login: settings?.[legacyFields.reuse_login] };
  }
  return settings?.agent_preferences?.[agent.id] || {};
}

const defaultCommand = agent => agent.terminal?.command || agent.command || "";

export function usesDefaultAgentCommand(agent, settings) {
  if (!agent) return true;
  const command = readPreference(agent, settings).command?.trim();
  return !command || command === defaultCommand(agent);
}

export function configurableAgents(agents, current) {
  return (agents || []).filter(agent => !agent.problem && (legacyAdapter(agent, current) ||
    (current?.agent_preferences && (agent.terminal?.command || agent.capabilities?.includes("private_login")))));
}

export function agentPreference(agent, settings) {
  const value = readPreference(agent, settings);
  return {
    command: value.command ?? defaultCommand(agent),
    privateLogin: !value.reuse_login,
    hasLogin: legacyAdapter(agent, settings) ? typeof value.reuse_login === "boolean" : agent.capabilities?.includes("private_login"),
  };
}

export function editAgentPreference(agent, draft, field, value) {
  if (legacyAdapter(agent, draft)) return [legacyFields[field], value];
  const preferences = { ...draft.agent_preferences };
  const item = { ...preferences[agent.id], [field]: value };
  if (item.command === defaultCommand(agent)) delete item.command;
  if (!item.reuse_login) delete item.reuse_login;
  if (Object.keys(item).length) preferences[agent.id] = item;
  else delete preferences[agent.id];
  return ["agent_preferences", preferences];
}
