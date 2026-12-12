import test from "node:test";
import assert from "node:assert/strict";
import { availableDefault, providerRows, updateCLI } from "./cli-settings.mjs";
import { newChoices, settingsAgents } from "./mobile-cli/agent-conversations.mjs";
import { agentGroups } from "./mobile-cli/agent-terminal.mjs";

const agents = [{ id: "claude", terminal: {} }, { id: "other", terminal: {} }];
const plugin = { id: "other", title: "Other", sources: [{ id: "cli", kind: "cli", send: true }, { id: "desktop", kind: "desktop", send: true }] };
const catalog = {
  agents: [agents[1]], conversationAgents: [{ id: "claude", builtin: true, sources: [{ id: "cli", send: true }] }, plugin],
  cli: { default: "other", disabled: [] }, hiddenSources: [],
};
test("unavailable defaults require a new choice and disabling never silently switches agents", () => {
  const cli = catalog.cli;
  assert.equal(availableDefault(agents, cli), "other");
  assert.equal(availableDefault([agents[0]], cli), "");
  assert.equal(availableDefault([{ ...agents[1], problem: "missing" }], cli), "");
  const off = updateCLI(agents, cli, "other", false);
  assert.deepEqual(off, { default: "", disabled: ["other"] });
  assert.deepEqual(updateCLI(agents, off, "other", true), { default: "", disabled: [] });
});
test("phone prioritises default CLI without selecting it over a choice", () => {
  assert.deepEqual(newChoices(catalog).map(c => c.key), ["chat:other:cli:default", "terminal:other", "session:claude", "chat:other:desktop:default"]);
});
test("disabled or hidden CLI cannot reappear through a terminal; desktop stays usable", () => {
  for (const settings of [{ hiddenSources: ["claude:cli", "other:cli"] }, { cli: { disabled: ["claude", "other"] } }]) {
    const state = { ...catalog, ...settings };
    assert.deepEqual(newChoices(state).map(c => c.key), ["chat:other:desktop:default"]);
    assert.ok(!agentGroups(state, { path: "/p" })[0].agent);
    state.hiddenSources = [...state.hiddenSources, "other:desktop"];
    assert.deepEqual(newChoices(state), []);
  }
});
test("a terminal-only plugin gets a switch and keeps running terminals when hidden", () => {
  const state = { ...catalog, conversationAgents: [], hiddenSources: ["claude:cli", "other:cli"] };
  assert.deepEqual(settingsAgents(state)[0].sources.map(s => s.id), ["cli"]);
  assert.deepEqual(newChoices(state), []);
  assert.deepEqual(agentGroups(state, { path: "/p" }), []);
  state.terminals = [{ id: "open", workspace: "/p", agent: "other" }];
  const [group] = agentGroups(state, { path: "/p" });
  assert.equal(group.agent, null);
  assert.equal(group.owner.id, "other");
  assert.equal(group.terminals[0].id, "open");
});
test("CLI sources with plugin-defined IDs control the companion terminal", () => {
  const state = { ...catalog, hiddenSources: ["other:console", "claude:cli"],
    conversationAgents: [{ ...plugin, sources: [{ id: "console", kind: "cli", send: true }] }] };
  assert.equal(settingsAgents(state)[0].sources.length, 1);
  assert.deepEqual(newChoices(state), []);
});

test("provider diagnostics keep the selected CLI visible beside a conflict and an offline account", () => {
  assert.deepEqual(providerRows([{ id: "old-host" }]), []);
  const rows = providerRows([{ id: "lumen", providers: { terminal: "core", accounts: "login" }, provider_issues: [
    { capability: "terminal", plugin: "other", code: "duplicate_app", detail: "core" },
    { capability: "accounts", plugin: "login", code: "adapter_stopped" },
  ] }]);
  assert.deepEqual(rows.map(r => [r.agent, r.plugin, r.code]), [
    ["lumen", "core", ""], ["lumen", "login", "adapter_stopped"], ["lumen", "other", "duplicate_app"],
  ]);
});
