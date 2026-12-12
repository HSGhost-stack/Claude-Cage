import test from "node:test";
import assert from "node:assert/strict";
import { configurableAgents, editAgentPreference, agentPreference, usesDefaultAgentCommand } from "./agent-preferences.mjs";

const bundled = { id: "base", builtin: true, terminal: { command: "base" }, capabilities: ["private_login"] };
const shell = { id: "shell", terminal: { command: "shell --start" } };
const panel = { id: "panel", capabilities: ["private_login"] };
const settings = { agent_preferences: { base: { command: "base --first" } } };

test("only settings backed by the selected agent are offered", () => {
  const all = [bundled, shell, panel, { id: "none" }, { ...shell, problem: "offline" }];
  assert.deepEqual(configurableAgents(all, settings), [bundled, shell, panel]);
  assert.equal(agentPreference(bundled, settings).command, "base --first");
  assert.ok(!agentPreference(shell, settings).hasLogin);
  assert.ok(agentPreference(panel, settings).hasLogin);
  assert.ok(!agentPreference({ ...bundled, capabilities: [] }, settings).hasLogin);
  assert.ok(!usesDefaultAgentCommand(bundled, settings));
  assert.ok(usesDefaultAgentCommand(shell, settings));
  assert.ok(usesDefaultAgentCommand(undefined, null));
});

test("bundled and plugin agents share one ID map and reset to registry defaults", () => {
  const draft = structuredClone(settings);
  const change = (agent, field, value) => {
    const [name, next] = editAgentPreference(agent, draft, field, value);
    assert.equal(name, "agent_preferences");
    draft[name] = next;
  };
  change(bundled, "command", "custom");
  change(shell, "command", "custom --flag");
  change(panel, "reuse_login", true);
  assert.equal(agentPreference(shell, draft).command, "custom --flag");
  assert.equal(agentPreference(bundled, draft).command, "custom");
  assert.ok(!agentPreference(panel, draft).privateLogin);
  assert.ok(agentPreference(bundled, draft).privateLogin);
  change(bundled, "reuse_login", true);
  change(bundled, "command", bundled.terminal.command);
  assert.ok(usesDefaultAgentCommand(bundled, draft));
  assert.deepEqual(draft.agent_preferences.base, { reuse_login: true });
  change(bundled, "reuse_login", false);
  change(shell, "command", shell.terminal.command);
  change(panel, "reuse_login", false);
  assert.deepEqual(draft.agent_preferences, {});
  assert.deepEqual(settings.agent_preferences, { base: { command: "base --first" } });
});

test("legacy field aliases are used only for hosts without the ID map", () => {
  const old = { claude_terminal_command: "wrapper --old", reuse_claude_login: true };
  const agent = { ...bundled, capabilities: [] };
  assert.deepEqual(configurableAgents([agent, shell, panel], old), [agent]);
  assert.deepEqual(agentPreference(agent, old), { command: "wrapper --old", hasLogin: true, privateLogin: false });
  assert.ok(!usesDefaultAgentCommand(agent, old));
  assert.deepEqual(editAgentPreference(agent, old, "command", "base"), ["claude_terminal_command", "base"]);
  assert.deepEqual(editAgentPreference(agent, old, "reuse_login", false), ["reuse_claude_login", false]);
  const reset = { ...old, agent_preferences: {} };
  assert.ok(usesDefaultAgentCommand(agent, reset));
  assert.ok(agentPreference(agent, reset).privateLogin);
});
