// A desktop display that could not be resized to its pane reports it here,
// and the sidebar row of that application shows a warning. The frameless
// display itself stays uncovered.
//
// Each display is keyed by its API path: "/claude-desktop" for the default
// Claude Desktop, "/desktop-instances/<id>" for a numbered Desktop and
// "/desktop-apps/<plugin>/<app>" for a plugin's desktop application.
//
// A warning the user closes stays hidden while that application window is
// open, even if a later resize fails again. Resetting the key when the window
// closes lets the next window be judged afresh.

export const claudeDesktopSizeKey = "/claude-desktop";

const entries = new Map();
const listeners = new Set();
let version = 0;

const emit = () => {
  version++;
  for (const listener of [...listeners]) listener();
};

// retry is a function while the display failed to resize, and null once it
// succeeds or the display is no longer shown.
export function setDisplaySizeFailure(key, retry) {
  if (!key) return;
  const entry = entries.get(key);
  const next = typeof retry === "function" ? retry : null;
  if (!entry) {
    if (!next) return;
    entries.set(key, { retry: next, dismissed: false });
  } else {
    if (entry.retry === next) return;
    entry.retry = next;
  }
  emit();
}

export function dismissDisplaySizeWarning(key) {
  const entry = entries.get(key);
  if (!entry || entry.dismissed) return;
  entry.dismissed = true;
  emit();
}

// The application window closed: forget both its failure and its dismissal.
export function resetDisplaySizeWarning(key) {
  if (!entries.has(key)) return;
  const entry = entries.get(key);
  entries.delete(key);
  if (entry.retry && !entry.dismissed) emit();
}

// The retry function of a warning the sidebar should show, or null.
export function displaySizeWarning(key) {
  const entry = entries.get(key);
  return entry?.retry && !entry.dismissed ? entry.retry : null;
}

export function subscribeDisplaySizeWarnings(listener) {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

export const displaySizeWarningsVersion = () => version;
