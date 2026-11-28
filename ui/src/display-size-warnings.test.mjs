import assert from "node:assert/strict";
import test from "node:test";
import {
  claudeDesktopSizeKey,
  dismissDisplaySizeWarning,
  displaySizeWarning,
  displaySizeWarningsVersion,
  resetDisplaySizeWarning,
  setDisplaySizeFailure,
  subscribeDisplaySizeWarnings,
} from "./display-size-warnings.mjs";

test("a failed resize shows a warning that retries and goes away on success", () => {
  const key = "/desktop-instances/success";
  let retries = 0;
  const retry = () => retries++;
  assert.equal(displaySizeWarning(key), null);
  setDisplaySizeFailure(key, retry);
  assert.equal(displaySizeWarning(key), retry);
  displaySizeWarning(key)();
  assert.equal(retries, 1);
  setDisplaySizeFailure(key, null);
  assert.equal(displaySizeWarning(key), null);
});

test("a closed warning stays hidden until that window closes", () => {
  const key = "/desktop-apps/vendor/app";
  setDisplaySizeFailure(key, () => {});
  dismissDisplaySizeWarning(key);
  assert.equal(displaySizeWarning(key), null);
  // Later failures and successes of the same window stay quiet.
  setDisplaySizeFailure(key, null);
  setDisplaySizeFailure(key, () => {});
  assert.equal(displaySizeWarning(key), null);
  // The window closed and opened again: the next failure shows.
  resetDisplaySizeWarning(key);
  const retry = () => {};
  setDisplaySizeFailure(key, retry);
  assert.equal(displaySizeWarning(key), retry);
  resetDisplaySizeWarning(key);
});

test("displays are judged separately and only real changes notify the sidebar", () => {
  const other = "/desktop-instances/other";
  const calls = [];
  const unsubscribe = subscribeDisplaySizeWarnings(() => calls.push(displaySizeWarningsVersion()));
  const retry = () => {};
  setDisplaySizeFailure(claudeDesktopSizeKey, retry);
  setDisplaySizeFailure(claudeDesktopSizeKey, retry);
  setDisplaySizeFailure(other, null);
  assert.equal(calls.length, 1);
  assert.equal(displaySizeWarning(other), null);
  dismissDisplaySizeWarning(claudeDesktopSizeKey);
  dismissDisplaySizeWarning(claudeDesktopSizeKey);
  assert.equal(calls.length, 2);
  // Forgetting a hidden warning changes nothing the sidebar shows.
  resetDisplaySizeWarning(claudeDesktopSizeKey);
  resetDisplaySizeWarning(other);
  assert.equal(calls.length, 2);
  unsubscribe();
  setDisplaySizeFailure(other, retry);
  assert.equal(calls.length, 2);
  resetDisplaySizeWarning(other);
  assert.ok(calls.every((value, index) => index === 0 || value > calls[index - 1]));
});
