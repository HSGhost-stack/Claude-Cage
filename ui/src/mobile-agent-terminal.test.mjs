import assert from "node:assert/strict";
import test from "node:test";
import { agentGroups, decodeOutput, hasAgents, inputPieces, nextPosition, projectTerminals, retryDelay, startAccount, terminalAccount, terminalID, terminalKeys, terminalPath } from "./mobile-cli/agent-terminal.mjs";

test("a project's agent terminals are those in its folders", () => {
  const terminals = [{ id: "a", workspace: "/p" }, { id: "b", workspace: "/p/sub" }, { id: "c", workspace: "/q" }];
  assert.deepEqual(projectTerminals(terminals, { path: "/p" }).map((t) => t.id), ["a"]);
  assert.deepEqual(projectTerminals(terminals, { path: "/p", folders: ["/p", "/p/sub"] }).map((t) => t.id), ["a", "b"]);
  assert.deepEqual(projectTerminals(undefined, { path: "/p" }), []);
  assert.deepEqual(projectTerminals(terminals, undefined), []);
});

test("a terminal started from the phone picks its account", () => {
  assert.equal(startAccount({ accounts: [] }), "");
  assert.equal(startAccount({}), "");
  assert.equal(startAccount({ accounts: [{ id: "1", ready: true }, { id: "2", ready: false }] }), "");
  assert.equal(startAccount({ accounts: [{ id: "1", ready: false }] }), "default");
});

test("output is decoded to bytes and read on from where it ended", () => {
  assert.deepEqual([...decodeOutput("")], []);
  assert.deepEqual([...decodeOutput(undefined)], []);
  // "你" in UTF-8, cut after its second byte: the bytes stay as they are.
  assert.deepEqual([...decodeOutput(Buffer.from([0xe4, 0xbd]).toString("base64"))], [0xe4, 0xbd]);
  assert.equal(new TextDecoder().decode(decodeOutput(Buffer.from("hello 你好\r\n").toString("base64"))), "hello 你好\r\n");
  assert.equal(nextPosition(null, { end: 0 }), 0);
  assert.equal(nextPosition(7, { end: 12 }), 12);
  assert.equal(nextPosition(7, {}), 7);
  assert.equal(nextPosition(7, { end: -1 }), 7);
});

test("typed input leaves in pieces that keep characters whole", () => {
  assert.deepEqual(inputPieces("ls\r"), ["ls\r", ""]);
  assert.deepEqual(inputPieces("abcdef", 4), ["abcd", "ef"]);
  const [first, rest] = inputPieces("abc😀def", 4);
  assert.equal(first, "abc");
  assert.equal(rest, "😀def");
  assert.equal(first + rest, "abc😀def");
});

test("reading again waits longer after each failure, to a limit", () => {
  assert.deepEqual([0, 1, 2, 3, 4, 50].map(retryDelay), [1000, 2000, 4000, 8000, 8000, 8000]);
});

test("terminal paths and keys", () => {
  assert.equal(terminalPath("a1b2c3d4e5f60708"), "/terminals/a1b2c3d4e5f60708");
  assert.ok(terminalID.test("a1b2c3d4e5f60708"));
  assert.ok(!terminalID.test("A1B2C3D4E5F60708") && !terminalID.test("a1b2") && !terminalID.test("12345678-1234-4321-aaaa-123456789abc"));
  assert.equal(new Set(terminalKeys.map(([label]) => label)).size, terminalKeys.length);
  assert.ok(terminalKeys.every(([, data]) => typeof data === "string" && data.length > 0));
});

test("a project lists each agent under its own name", () => {
  const codex = { id: "codex", title: "Codex", resume: true, accounts: [{ id: "a1", number: 1, title: "work", ready: true }] };
  const catalog = {
    agents: [codex, { id: "aider", title: "", accounts: [] }],
    terminals: [
      { id: "1", workspace: "/p", agent: "codex", agent_account_id: "a1" },
      { id: "2", workspace: "/q", agent: "codex" },
      { id: "3", workspace: "/p", agent: "gone", title: "Gone" },
      { id: "4", workspace: "/p", agent: "gone", title: "Gone 2" },
      { id: "5", workspace: "/p", agent: "codex" },
    ],
    unavailable_agents: [{ id: "antigravity", title: "Antigravity", reason: "只有桌面窗口" }, { id: "codex", title: "Codex" }, { title: "no id" }],
  };
  const groups = agentGroups(catalog, { path: "/p" });
  assert.deepEqual(groups.map((g) => [g.id, g.title, Boolean(g.agent), g.terminals.map((t) => t.id), g.reason]), [
    ["codex", "Codex", true, ["1", "5"], undefined],
    ["aider", "aider", true, [], undefined],
    ["gone", "gone", false, ["3", "4"], undefined],
    ["antigravity", "Antigravity", false, [], "只有桌面窗口"],
  ]);
  assert.equal(groups[0].agent, codex);
  assert.deepEqual(agentGroups(undefined, { path: "/p" }), []);
  assert.deepEqual(agentGroups({ agents: [], terminals: [] }, { path: "/p" }), []);
  // A host that knows no agents answers nothing; the lists stay Claude's.
  assert.equal(hasAgents(undefined), false);
  assert.equal(hasAgents({ agents: [], terminals: [] }), false);
  assert.equal(hasAgents({ agents: [codex] }), true);
  assert.equal(hasAgents({ agents: [], terminals: [{ id: "1" }] }), true);
  assert.equal(hasAgents({ unavailable_agents: [{ id: "antigravity" }] }), true);
});

test("a terminal names the account it runs as", () => {
  const agent = { accounts: [{ id: "a1", number: 1, title: "work" }, { id: "a2", number: 2, title: "" }] };
  assert.equal(terminalAccount(agent, { agent_account_id: "a1" }), "#1 work");
  assert.equal(terminalAccount(agent, { agent_account_id: "a2" }), "#2");
  assert.equal(terminalAccount(agent, { agent_account_id: "default" }), "");
  assert.equal(terminalAccount(agent, {}), "");
  assert.equal(terminalAccount(null, { agent_account_id: "a1" }), "");
});
