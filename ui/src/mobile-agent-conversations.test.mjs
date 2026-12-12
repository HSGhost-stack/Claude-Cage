import assert from "node:assert/strict";
import test from "node:test";
import { continueOptions, conversationPath, sourceGroups, validTarget } from "./mobile-cli/agent-conversations.mjs";
import { resultText, viewKey } from "./mobile-cli/plugin-views.mjs";
import { agentGroups, hasAgents } from "./mobile-cli/agent-terminal.mjs";

const codex = { id: "codex", title: "Codex", sources: [{ id: "cli", kind: "cli", title: "CLI", send: true, terminal: true }, { id: "desktop", kind: "desktop", title: "桌面版", desktop: true }] };

test("groups an agent's conversations by source, with headings only when both have some", () => {
  const list = [{ agent: "codex", source: "cli", id: "a" }, { agent: "codex", source: "desktop", id: "b" }, { agent: "other", source: "cli", id: "c" }];
  const both = sourceGroups(codex, list);
  assert.equal(both.headings, true);
  assert.deepEqual(both.groups.map(g => g.items.map(i => i.id)), [["a"], ["b"]]);
  const one = sourceGroups(codex, list.slice(0, 1));
  assert.equal(one.headings, false);
  assert.equal(one.groups.length, 1);
});

test("names conversation addresses safely", () => {
  assert.equal(conversationPath({ agent: "codex", account: "default", id: "019a:b" }), "/conversations/codex/default/019a%3Ab");
  assert.equal(validTarget({ agent: "codex", account: "default", id: "x" }), true);
  assert.equal(validTarget({ agent: "../x", account: "default", id: "x" }), false);
  assert.equal(validTarget(null), false);
});

test("offers the ways its source continues", () => {
  assert.deepEqual(continueOptions(codex, { source: "cli" }), { send: true, terminal: true, desktop: false });
  assert.deepEqual(continueOptions(codex, { source: "desktop" }), { send: false, terminal: false, desktop: true });
  assert.deepEqual(continueOptions(codex, null), { send: false, terminal: false, desktop: false });
});

test("lists a plugin-read agent even without a terminal", () => {
  const catalog = { agents: [], terminals: [], unavailable_agents: [], conversationAgents: [{ id: "claude", builtin: true }, codex],
    conversations: { "/p": [{ agent: "codex", source: "cli", id: "a" }] } };
  const groups = agentGroups(catalog, { path: "/p" });
  assert.equal(groups.length, 1);
  assert.equal(groups[0].reader.id, "codex");
  assert.equal(groups[0].conversations.length, 1);
  assert.equal(hasAgents(catalog), true);
  assert.equal(hasAgents({ conversationAgents: [{ id: "claude", builtin: true }] }), false);
});

test("shows what a quick action answered", () => {
  assert.equal(viewKey({ plugin: "git", id: "commit" }), "git/commit");
  assert.equal(resultText({ content: [{ type: "text", text: " done " }, { type: "image" }] }), "done");
  assert.equal(resultText({ content: [{ type: "text", text: "x".repeat(400) }] }).length, 301);
  assert.equal(resultText(null), "");
});

test("lists Claude's conversations by where they began", async () => {
  const { claudeGroups, desktopOrigin } = await import("./mobile-cli/agent-conversations.mjs");
  const both = claudeGroups([{ id: "a" }, { id: "b", source: "desktop" }, { id: "c", source: "cli" }]);
  assert.equal(both.headings, true);
  assert.deepEqual(both.groups.map(g => [g.id, g.items.map(i => i.id)]), [["cli", ["a", "c"]], ["desktop", ["b"]]]);
  assert.equal(claudeGroups([{ id: "a" }]).headings, false);
  assert.equal(desktopOrigin({ source: "desktop" }), true);
  assert.equal(desktopOrigin({ source: "desktop", also: "cli" }), false);
  assert.equal(desktopOrigin({ source: "cli" }), false);
});

test("a project's new offers Claude Code, sendable agent sources and terminals", async () => {
  const { newChoices, isNewTarget } = await import("./mobile-cli/agent-conversations.mjs");
  const catalog = {
    conversationAgents: [{ id: "claude", builtin: true }, codex, { id: "antigravity", title: "Antigravity", sources: [{ id: "desktop", title: "桌面版", send: true }] },
      { id: "broken", title: "Broken", problem: "not running", sources: [{ id: "cli", send: true }] }],
    agents: [{ id: "codex", title: "Codex" }],
  };
  assert.deepEqual(newChoices(catalog).map(c => [c.kind, c.title]),
    [["claude", "Claude Code"], ["conversation", "Codex"], ["conversation", "Antigravity"], ["terminal", "Codex"]]);
  assert.equal(newChoices({}).length, 1);
  assert.equal(isNewTarget({ id: "new" }), true);
  assert.equal(isNewTarget({ id: "abc" }), false);
});

test("sources kept out of the list leave the list and the new choices", async () => {
  const { claudeShown, newChoices, visibleClaudeSessions, visibleReader } = await import("./mobile-cli/agent-conversations.mjs");
  const hidden = ["claude:desktop", "codex:cli"];
  assert.deepEqual(visibleClaudeSessions([{ id: "a" }, { id: "b", source: "desktop" }], hidden).map(s => s.id), ["a"]);
  assert.equal(claudeShown(hidden), true);
  assert.equal(claudeShown(["claude:cli", "claude:desktop"]), false);
  assert.deepEqual(visibleReader(codex, hidden).sources.map(s => s.id), ["desktop"]);
  assert.equal(visibleReader(codex, ["codex:cli", "codex:desktop"]), null);
  const catalog = { conversationAgents: [codex], agents: [], hiddenSources: ["claude:cli", "codex:cli"] };
  assert.deepEqual(newChoices(catalog).map(c => c.kind), []);
  const groups = agentGroups({ conversationAgents: [codex], hiddenSources: ["codex:cli", "codex:desktop"], conversations: {} }, { path: "/p" });
  assert.equal(groups.length, 0);
});

test("new chat keeps the chosen account and source, including when sources are hidden", async () => {
  const { newChoices } = await import("./mobile-cli/agent-conversations.mjs");
  const agent = { ...codex, accounts: [{ id: "default" }, { id: "work", title: "工作" }],
    sources: codex.sources.map(s => ({ ...s, send: true })) };
  const catalog = { conversationAgents: [agent], hiddenSources: ["claude:cli"] };
  const choices = newChoices(catalog);
  assert.equal(new Set(choices.map(c => c.key)).size, 4);
  assert.equal(choices.at(-1).title, "Codex · 桌面版 · 工作");
  assert.deepEqual(choices.map(c => [c.source.id, c.account]),
    [["cli", "default"], ["cli", "work"], ["desktop", "default"], ["desktop", "work"]]);
  catalog.hiddenSources.push("codex:cli");
  assert.deepEqual(newChoices(catalog).map(c => c.source.id), ["desktop", "desktop"]);
});
