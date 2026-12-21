import { openSync, closeSync, readFileSync, writeFileSync, renameSync, rmSync } from "node:fs";
import { randomUUID } from "node:crypto";
import { setTimeout as delay } from "node:timers/promises";

// Rechecks repeat this operation. Leave an already saved homepage alone;
// publish a changed one only after the complete JSON has been written.
export function saveHomepage(file, url) {
  const data = JSON.stringify({ url });
  try {
    if (readFileSync(file, "utf8") === data) return;
  } catch (error) {
    if (error.code !== "ENOENT") throw error;
  }
  const tmp = file + "." + randomUUID() + ".tmp";
  const fd = openSync(tmp, "wx", 0o600);
  try {
    try { writeFileSync(fd, data); } finally { closeSync(fd); }
    renameSync(tmp, file);
  } finally { rmSync(tmp, { force: true }); }
}

export const isNativeNewTab = url => /^chrome:\/\/(newtab|new-tab-page|new-tab-page-third-party)\/?(?:[?#].*)?$/.test(url);

// Recheck the main frame after the network gate opens. A restored page
// (especially a form, OAuth window or plugin tab) must never be resubmitted.
export function startupHomeAllowed(tab, home, frame) {
  if (!tab || tab.login || tab.routeScoped || tab.incognito || tab.plugin || tab.openerId) return false;
  const blank = url => url === "about:blank" || isNativeNewTab(url);
  if (!frame) return blank(tab.url) || tab.url === home;
  if (frame.parentId) return false;
  if (blank(tab.url)) return blank(frame.url) && !frame.unreachableUrl;
  return tab.url === home && frame.unreachableUrl === home;
}

// Native new tabs arrive through discovery, outside the startup network
// gate. Keep one bounded job per target, even across repeated title/URL
// events. Never hold the browser's mutation queue while waiting for CDP.
export function nativeTabHomes({ targets, startupHomes, home, session, cdp, wait = delay }) {
  const jobs = new Map();
  const eligible = id => {
    const tab = targets.get(id);
    return !startupHomes.has(id) && isNativeNewTab(tab?.url) && startupHomeAllowed(tab, home());
  };
  async function restore(id, job) {
    const { signal } = job.controller;
    const current = () => !signal.aborted && eligible(id);
    const backoff = [250, 750, 1800];
    for (let attempt = 0; current(); attempt++) {
      try {
        const sid = await session(id);
        if (!current()) return;
        const { frameTree } = await cdp("Page.getFrameTree", {}, sid);
        if (!current()) return;
        const frame = frameTree?.frame;
        if (!frame) throw new Error("Browser main frame is not ready");
        const url = home();
        if (!startupHomeAllowed(targets.get(id), url, frame)) return;
        job.frame = frame.id;
        job.destination = url;
        const result = await cdp("Page.navigate", { url }, sid);
        if (result.errorText) throw new Error(result.errorText);
        return;
      } catch (error) {
        if (!current()) return;
        if (attempt === backoff.length) throw error;
        await wait(backoff[attempt], undefined, { signal });
      }
    }
  }
  function cancel(id) {
    jobs.get(id)?.controller.abort();
    // A late targetInfoChanged for the same document must not restart it.
    jobs.set(id, null);
  }
  return {
    update(id, committedFrame) {
      // Target.getTargets can briefly report an empty URL before the
      // targetInfoChanged for this commit. Let that event resume the job.
      if (jobs.get(id)?.provisional && isNativeNewTab(committedFrame?.url)) jobs.delete(id);
      if (!eligible(id) || (committedFrame && !isNativeNewTab(committedFrame.url))) {
        if (jobs.has(id) && (targets.get(id)?.url !== "" || committedFrame)) cancel(id);
        return;
      }
      if (jobs.has(id)) return;
      const job = { controller: new AbortController() };
      jobs.set(id, job);
      return restore(id, job).catch(error => {
        if (!job.controller.signal.aborted) throw error;
      }).finally(() => {
        if (jobs.get(id) === job && !job.provisional) jobs.set(id, null);
      });
    },
    navigating(id, frame, url) {
      const job = jobs.get(id);
      if (!job || (frame !== id && frame !== job.frame) || url === job.destination || isNativeNewTab(url)) return;
      if (job.destination) return cancel(id);
      // During new-tab initialization Chromium may provisionally navigate
      // to a search provider before committing a native page. Pause until
      // a main-frame commit distinguishes that from a real user navigation.
      job.provisional = true;
      job.controller.abort();
    },
    cancel,
    forget(id) {
      jobs.get(id)?.controller.abort();
      jobs.delete(id);
    },
    shutdown() {
      for (const job of jobs.values()) job?.controller.abort();
      jobs.clear();
    },
  };
}

// The agent serializes browser mutations. Keep the marker through transient
// CDP failures, but retire it once a user page has taken over or navigation
// succeeded. The target and the active tab can change during either await.
export async function restoreStartupHome(id, home, { pending, targets, active, session, cdp, changed }) {
  const current = () => pending.has(id) && active() === id;
  if (!current()) return;
  const sid = await session(id);
  if (!current()) return;
  const { frameTree } = await cdp("Page.getFrameTree", {}, sid);
  if (!current()) return;
  if (!frameTree?.frame) throw new Error("Browser main frame is not ready");
  if (startupHomeAllowed(targets.get(id), home, frameTree.frame)) {
    const result = await cdp("Page.navigate", { url: home }, sid);
    if (result.errorText) throw new Error(result.errorText);
  }
  if (pending.delete(id)) changed();
}
