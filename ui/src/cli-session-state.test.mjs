import assert from "node:assert/strict";
import { test } from "node:test";
import { reconcileSessionSnapshot, startSessionPolling } from "./cli-session-state.mjs";

const tick = () => new Promise(resolve => setImmediate(resolve));

test("an unchanged catalog keeps the original array and row references", () => {
  const previous = [{ id: "a", title: "A", active: true }, { id: "b", title: "B" }];
  const incoming = [{ id: "a", title: "A", active: true }, { id: "b", title: "B" }];
  assert.equal(reconcileSessionSnapshot(previous, incoming), previous);
  const changed = reconcileSessionSnapshot(previous, [{ id: "a", title: "A2", active: true }, { id: "b", title: "B" }]);
  assert.notEqual(changed, previous);
  assert.equal(changed[1], previous[1], "unchanged rows are reused");
});

test("a notice marks rows inactive without mutating the server snapshot", () => {
  const incoming = [{ id: "a", title: "A", active: true, running: true }];
  const [row] = reconcileSessionSnapshot([], incoming, true);
  assert.equal(row.active, false);
  assert.equal(row.running, false);
  assert.equal(incoming[0].active, true, "the response object stays untouched");
  assert.equal(reconcileSessionSnapshot([], [], true).length, 0);
});

test("polling shows loading only for the first or explicit refresh", async () => {
  const loading = [], scheduled = [];
  let requests = 0;
  const stop = startSessionPolling(async () => { requests++; return { sessions: [] }; }, {
    onLoading: value => loading.push(value), onResult: () => {}, onError: () => {},
  }, {
    schedule: callback => { scheduled.push(callback); return callback; },
    cancel: () => {},
  });
  assert.deepEqual(loading, [true], "initial load reports loading before the request resolves");
  await tick();
  assert.deepEqual(loading, [true, false]);
  assert.equal(requests, 1);
  scheduled.shift()();
  await tick();
  assert.equal(requests, 2);
  assert.deepEqual(loading, [true, false], "background polling stays silent");
  stop();
  scheduled.shift()();
  await tick();
  assert.equal(requests, 2, "cancelling stops the chain");
});

test("a failed poll keeps polling and reports the error", async () => {
  const errors = [], scheduled = [];
  let requests = 0;
  const stop = startSessionPolling(async () => {
    requests++;
    if (requests === 1) throw new Error("offline");
    return { sessions: [] };
  }, {
    onLoading: () => {}, onResult: () => {}, onError: error => errors.push(error.message),
  }, {
    schedule: callback => { scheduled.push(callback); return callback; },
    cancel: () => {},
  });
  await tick();
  assert.deepEqual(errors, ["offline"]);
  assert.equal(scheduled.length, 1);
  scheduled.shift()();
  await tick();
  assert.equal(requests, 2);
  stop();
});
