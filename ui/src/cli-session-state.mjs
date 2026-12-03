import { sameState } from "./workspace-state.mjs";

function inactiveSession(session) {
  return session.active === false && session.running === false
    ? session : { ...session, active: false, running: false };
}

// Keep the server's order, but reuse unchanged rows and the original array so
// a fresh JSON response alone does not trigger a workbench render.
export function reconcileSessionSnapshot(previous, incoming, inactive = false) {
  let changed = previous?.length !== incoming.length;
  const next = incoming.map((session, index) => {
    const value = inactive ? inactiveSession(session) : session;
    const old = previous?.[index];
    if (sameState(old, value)) return old;
    changed = true;
    return value;
  });
  return changed ? next : previous;
}

// The first load (including a user-triggered refresh) shows feedback; routine
// polling is silent. Schedule after completion so requests never overlap.
export function startSessionPolling(request, { onResult, onError, onLoading }, {
  interval = 5000, schedule = setTimeout, cancel = clearTimeout,
} = {}) {
  let live = true, timer;
  const load = async (foreground = false) => {
    if (!live) return;
    if (foreground) onLoading?.(true);
    try {
      const result = await request();
      if (live) onResult(result);
    } catch (error) {
      if (live) onError(error);
    } finally {
      if (live && foreground) onLoading?.(false);
    }
    if (live) timer = schedule(() => void load(), interval);
  };
  void load(true);
  return () => { live = false; cancel(timer); };
}
