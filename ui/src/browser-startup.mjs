// A single effect owns the active startup tab. Wait for each response before
// scheduling another request, including when the guest is still starting.
export function scheduleStartupHome(id, reload, onError, { schedule = setTimeout, cancel = clearTimeout } = {}) {
  const controller = new AbortController();
  const { signal } = controller;
  const delays = [400, 1000, 2000, 4000];
  let retries = 0;
  const attempt = async () => {
    if (signal.aborted) return;
    try {
      await reload(id, signal);
    } catch (error) {
      if (signal.aborted) return;
      const transient = !error.status || [408, 409, 429].includes(error.status) || error.status >= 500;
      if (transient && retries < delays.length) timer = schedule(attempt, delays[retries++]);
      else onError(error);
    }
  };
  // A mount immediately followed by cleanup must not issue a duplicate POST.
  let timer = schedule(attempt, 0);
  return () => { cancel(timer); controller.abort(); };
}
