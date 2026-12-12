import test from "node:test";
import assert from "node:assert/strict";
import { initialHidden, readHidden, sessionCatalog, sessionVisible, visibilityKey, withDefaultAliases } from "./session-visibility.mjs";

test("seed disabled CLI and removed desktop independently; a saved empty selection is explicit", () => {
  const hidden = initialHidden(["other"], ["claude"]);
  assert.equal(sessionVisible(hidden, "other", "cli"), false);
  assert.equal(sessionVisible(hidden, "other", "desktop"), true);
  assert.equal(sessionVisible(hidden, "claude", "desktop"), false);
  assert.equal(sessionVisible(hidden, "claude", "cli"), true);
  assert.equal(readHidden(null), null);
  assert.deepEqual(readHidden("[]"), new Set());
  assert.deepEqual(readHidden(JSON.stringify([...hidden])), hidden);
  assert.throws(() => readHidden('["entry",null]'));
});

test("toggling a whole source keeps independent per-account selections and other agents intact", () => {
  const hidden = new Set([visibilityKey("other", "cli", "work")]);
  const cli = visibilityKey("other", "cli");
  hidden.add(cli);
  assert.equal(sessionVisible(hidden, "other", "cli", "personal"), false);
  assert.equal(sessionVisible(hidden, "other", "desktop", "work"), true);
  assert.equal(sessionVisible(hidden, "another", "cli", "work"), true);
  hidden.delete(cli);
  assert.equal(sessionVisible(hidden, "other", "cli", "personal"), true);
  assert.equal(sessionVisible(hidden, "other", "cli", "work"), false);
});

test("catalog joins terminal-only, reader-only, and historical accounts with stable IDs", () => {
  const groups = sessionCatalog({
    agents: [{ id: "term", terminal: {} }, { id: "empty" }, { id: "both", title: "Both", terminal: {} }],
    readers: [
      { id: "desk", sources: [{ id: "ui", kind: "desktop" }] },
      { id: "both", sources: [{ id: "custom", kind: "cli" }, { id: "window", kind: "desktop" }],
        accounts: [{ id: "default" }, { id: "work", title: "Work" }] },
    ],
    apps: [{ app: "both", accounts: [{ id: "work", label: "Work" }, { id: "two", label: "Work" }] }],
    sessions: [{ source: "desktop", account_id: "old", account_label: "Previous" }],
    tabs: null,
  });
  assert.deepEqual(groups.map(({ id, kinds }) => [id, ...kinds]), [
    ["term", "cli"], ["both", "cli", "desktop"], ["desk", "desktop"], ["claude", "desktop"],
  ]);
  assert.deepEqual(groups[1].accounts, [["default", ""], ["work", "Work"], ["two", "Work"]]);
  assert.deepEqual(groups[3].accounts[1], ["old", "Previous"]);
});

test("a joined default home uses one account switch across readers and terminals", () => {
  const apps = [{ app: "desk", accounts: [{ id: "joined", source: "default", label: "Me" }, { id: "team" }] }];
  const [group] = sessionCatalog({ apps, tabs: [{ agent: "desk", agent_account_id: "joined" }] });
  assert.deepEqual(group.accounts, [["default", "Me"], ["team", ""]]);
  const stored = new Set([visibilityKey("desk", "cli", "default")]);
  const hidden = withDefaultAliases(stored, apps);
  assert.equal(stored.size, 1);
  assert.equal(sessionVisible(hidden, "desk", "cli"), false);
  assert.equal(sessionVisible(hidden, "desk", "cli", "joined"), false);
  assert.equal(sessionVisible(hidden, "desk", "desktop", "joined"), true);
  assert.equal(sessionVisible(hidden, "desk", "cli", "team"), true);
  const [remaining] = sessionCatalog({ agents: [{ id: "desk", terminal: {} }], visibility: { hidden: stored } });
  assert.equal(remaining.accounts[0][0], "default");
});
