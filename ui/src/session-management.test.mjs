import test from "node:test";
import assert from "node:assert/strict";
import { desktopChoices, historyHandoff, projectGroupsBySource } from "./project-agents.mjs";
import { handoffRequest } from "./agents.mjs";
import { archiveRows, changeArchive } from "./cli-session-state.mjs";
import { visibilityKey } from "./session-visibility.mjs";

const agent = { id: "reader", accounts: true, title: "Reader", capabilities: ["handoff_by_id", "desktop"],
  desktop_plugin: "window", desktop_app_id: "reader" };
const registry = { terminal: [agent] };
const accounts = ["work", "home"].map(id => ({ id, label: id, enabled: true, status: "ready" }));
const apps = [{ app: agent.id, accounts }];
const chat = { agent: agent.id, account: "work", id: "first", source: "app", kind: "desktop", workspace: "/project" };

test("only offer handoff to ready accounts when exact resume is available", () => {
  const tab = historyHandoff(chat, registry, apps);
  assert.deepEqual(handoffRequest(tab, "home"), { app: "reader", action: "handoff_by_id", id: "work",
    target: "home", workspace: "/project", conversation: "first", source: "app" });
  assert.equal(historyHandoff(chat, registry, [{ app: agent.id, accounts: [accounts[0]] }]), null);
  assert.equal(historyHandoff(chat, { terminal: [] }, apps), null);
  assert.equal(historyHandoff(chat, { terminal: [{...agent, capabilities: ["handoff"]}] }, apps), null);
  assert.equal(historyHandoff({ ...chat, running: true }, registry, apps), null);
});

test("desktop choices require a registered window and do not need an enabled CLI", () => {
  assert.deepEqual(desktopChoices([agent], [], apps, true), []);
  const pages = [{ key: "app:window/reader" }];
  const list = desktopChoices([{ ...agent, id:"internal", builtin:true }, agent], pages, apps, false);
  assert.deepEqual(list.map(item => item.account), ["default", "work", "home"]);
  assert.ok(list.every(item => item.agent === "reader"));
});

test("hide one source/account without touching another account, a running tab, or history", () => {
  const hidden = new Set([visibilityKey("reader", "desktop", "work"), visibilityKey("reader", "cli")]);
  const rows = [{ id:"live", agent:"reader" },{ id:"old", agent:"reader",closed:true }];
  const history = [chat, {...chat, account:"home"}];
  const groups = projectGroupsBySource(rows, [], [], [agent], history, hidden);
  assert.deepEqual(groups.flatMap(g => g.rows.map(row => row.id)), ["live"]);
  assert.deepEqual(groups.flatMap(g => g.conversations.map(row => row.account)), ["home"]);
  assert.equal(projectGroupsBySource(rows, [], [], [agent], history, new Set())[1].conversations.length, 2);
});

test("mixed archive selection restores the matching provider and never purges plugin history", async () => {
  const rows = archiveRows({ sessions: [{id:"first"}], conversations:[chat, {...chat, account:"home"}] });
  assert.equal(new Set(rows.map(x => x.id)).size, 3);
  const calls = [];
  const run = (row, action) => changeArchive(row, action, path => calls.push("native"+path), path => calls.push(path));
  for (const row of rows) await run(row, "restore");
  await assert.rejects(run(rows[1],"purge"));
  assert.deepEqual(calls, ["native/sessions/first/restore", "/conversations/reader/work/first/restore", "/conversations/reader/home/first/restore"]);
});
