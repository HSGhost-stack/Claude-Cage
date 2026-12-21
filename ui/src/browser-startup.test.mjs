import assert from "node:assert/strict";
import test from "node:test";
import { scheduleStartupHome } from "./browser-startup.mjs";

function startup(reload) {
  const timers = new Set(), delays = [], errors = [];
  const stop = scheduleStartupHome("active", reload, error => errors.push(error), {
    schedule(callback, delay) {
      timers.add(callback);
      delays.push(delay);
      return callback;
    },
    cancel: callback => timers.delete(callback),
  });
  const tick = () => {
    assert.equal(timers.size, 1);
    const [callback] = timers;
    timers.delete(callback);
    return callback();
  };
  return { stop, tick, timers, delays, errors };
}

test("a transient startup 503 retries the same tab and stops after success", async () => {
  const ids = [];
  const run = startup(async id => {
    ids.push(id);
    if (ids.length === 1) throw { status: 503 };
  });
  await run.tick();
  await run.tick();
  assert.deepEqual(ids, ["active", "active"]);
  assert.deepEqual(run.delays, [0, 400]);
  assert.deepEqual(run.errors, []);
  assert.equal(run.timers.size, 0);
});

test("startup backs off to a fixed limit, reports the final error once and skips permanent failures", async () => {
  for (const status of [undefined, 409, 502, 503, 403]) {
    const error = Object.assign(new Error("failed"), { status });
    const run = startup(async () => { throw error; });
    for (let i = 0; i < 5 && run.timers.size; i++) await run.tick();
    assert.deepEqual(run.delays, status === 403 ? [0] : [0, 400, 1000, 2000, 4000]);
    assert.deepEqual(run.errors, [error]);
    assert.equal(run.timers.size, 0);
  }
});

test("changing tab or network cancels queued, waiting and in-flight startup attempts", async () => {
  const mount = startup(() => assert.fail("discarded mount"));
  mount.stop();
  assert.equal(mount.timers.size, 0);
  const waiting = startup(async () => { throw { status: 503 }; });
  await waiting.tick();
  waiting.stop();
  assert.equal(waiting.timers.size, 0);
  let reject, signal;
  const run = startup((_, requestSignal) => {
    signal = requestSignal;
    return new Promise((_, fail) => { reject = fail; });
  });
  const response = run.tick();
  assert.equal(run.timers.size, 0);
  run.stop();
  assert.ok(signal.aborted);
  reject(new Error("late failure"));
  await response;
  assert.equal(run.timers.size, 0);
  assert.deepEqual(run.errors, []);
});
