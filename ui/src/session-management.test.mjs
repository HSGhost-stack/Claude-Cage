import test from "node:test";
import assert from "node:assert/strict";
import { chatChoices, chatKey, desktopChoices, historyHandoff, projectGroupsBySource } from "./project-agents.mjs";
import { sessionAccountLabels } from "./account-privacy-state.mjs";
import { handoffRequest } from "./agents.mjs";
import { archiveRows, changeArchive } from "./cli-session-state.mjs";
import { sessionCatalog, visibilityKey } from "./session-visibility.mjs";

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
  assert.deepEqual(desktopChoices([agent], [{ ...pages[0], unsupported: true }], apps, true), []);
  const list = desktopChoices([{ ...agent, id:"internal", builtin:true }, agent], pages, apps, false);
  assert.deepEqual(list.map(item => item.account), ["", "work", "home"]);
  assert.ok(list.every(item => item.agent === "reader"));
  const preferred = [{ ...apps[0], preferred_desktop: "work" }];
  assert.deepEqual(desktopChoices([agent], pages, preferred, true).map(item => item.account), ["", "default", "work", "home"]);
  const early = desktopChoices([{ ...agent, id: "internal", builtin: true }, agent], [{ ...pages[0], accountsPending: true }], null, true);
  assert.equal(early[0].account, "default");
  assert.ok(!early[0].pending);
  assert.equal(early[1].account, "");
  assert.ok(early[1].pending);
});

test("changing privacy relabels cached history, menu choices and filters by agent without changing action IDs", () => {
  const email = "real@example.test";
  const apps = [{ app: "reader", accounts: [{ ...accounts[0], number: 4 }, accounts[1]] },
    { app: "other", accounts: [{ id: "work", number: 8 }, { id: "joined", source: "default", number: 2 }] }];
  const readers = apps.map(({ app }) => ({ id: app, sources: [{ id: "app", kind: "desktop", send: true }],
    accounts: [{ id: "work", title: email }, { id: "default", title: email }] }));
  const sessions = [{ id: "s", agent_id: "reader", account_id: "work", account_label: email }];
  const rows = [{ cli_session_id: "s", historySession: sessions[0] }];
  const tabs = [{ agent: "other", agent_account_id: "lost@example.test", accountLabel: email }];
  const choices = chatChoices(readers);
  const keys = choices.map(chatKey);
  const tr = (text, title) => text.replace("{0}", title);
  for (const hide of [false, true, false]) {
    const label = sessionAccountLabels(apps, hide, tr);
    const [group] = projectGroupsBySource(rows, sessions, readers, [agent], [], null, label);
    assert.equal(group.rows[0].accountLabel, hide ? "#04" : email);
    const names = choices.map(c => label(c.agent, c.account, c.account_title));
    assert.deepEqual(names, hide ? ["#04", "默认账号", "#08", "#02"] : Array(4).fill(email));
    const catalog = sessionCatalog({ readers, apps, sessions, tabs, accountLabel: label });
    assert.equal(new Map(catalog[0].accounts).get("work"), hide ? "#04" : email);
    assert.equal(new Map(catalog[1].accounts).get("default"), hide ? "#02" : email);
    if (hide) {
      for (const item of catalog) for (const [, name] of item.accounts) assert.doesNotMatch(name, /@|joined|work/);
      assert.doesNotMatch(sessionAccountLabels(null, true, tr)("reader", email, email), /@/);
    }
    assert.deepEqual(choices.map(chatKey), keys);
    const handoff = historyHandoff({ ...chat, account_title: email }, registry, apps);
    assert.equal(label(handoff.agent, handoff.agent_account_id, handoff.accountTitle), hide ? "#04" : email);
    assert.equal(handoffRequest(handoff, "home").id, "work");
    assert.equal(sessions[0].account_label, email);
  }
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
