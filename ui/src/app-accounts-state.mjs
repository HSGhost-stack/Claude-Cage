// Item 7: the accounts of apps that plugins add. Pure helpers for the
// panel, kept apart so they can be tested without a browser.

// A reading older than this is shown as a historical one, as Claude's.
export const FRESH_SECONDS = 15 * 60;
// The panel reads each app's accounts at most this often while it is open.
export const REFRESH_SECONDS = 60;

// pluginApps are the apps of the list that a plugin adds: Claude keeps its
// own panel.
export function pluginApps(apps) {
  return (apps || []).filter((app) => !app.builtin);
}

// Keep account maintenance available when CLI launches are disabled.
// A desktop whose adapter lacks quota readings cannot switch automatically.
export function appAccountActions(app, registry) {
  const agent = registry?.agents?.find(entry => entry.id === app.app);
  return {
    terminal: Boolean(app.cli && !registry?.cli?.disabled?.includes(app.app)),
    autoSwitch: Boolean(app.desktop && agent?.capabilities?.includes("auto_switch")),
  };
}

// windowRows are an account's readings in display order: time windows
// first, then models, the model in use first among them.
export function windowRows(account, now) {
  const rows = (account?.windows || []).map((w) => ({
    key: w.key,
    label: w.label || w.key,
    kind: w.kind,
    remaining: Math.max(0, Math.min(100, Number(w.remaining_percent) || 0)),
    resetsAt: w.resets_at > now ? w.resets_at : 0,
    // The window has reset since it was read: what was left then says
    // nothing about now, as Claude's panel shows such a reading.
    expired: w.resets_at > 0 && w.resets_at <= now,
    observedAt: w.observed_at || 0,
    stale: !w.observed_at || now - w.observed_at > FRESH_SECONDS,
    current: w.kind === "model" && !!account?.scope && w.key === account.scope,
  }));
  return rows.sort((a, b) => (a.kind === b.kind ? 0 : a.kind === "window" ? -1 : 1) || Number(b.current) - Number(a.current) || a.label.localeCompare(b.label));
}

// commandLine is how the terminal opens one of the app's accounts. When a
// Claude account has the app's name, that account wins the plain form.
export function commandLine(app, name = "<name>") {
  if (!app?.command) return "";
  return `cage ${app.command_shadowed ? "--app " : ""}${app.command} ${name}`;
}

// refreshDue reports whether the open panel should read the app again.
export function refreshDue(last, now) {
  return !last || now - last >= REFRESH_SECONDS;
}

// moved is the account order with id moved by delta places.
export function moved(accounts, id, delta) {
  const ids = (accounts || []).map((a) => a.id);
  const from = ids.indexOf(id);
  const to = from + delta;
  if (from < 0 || to < 0 || to >= ids.length) return null;
  ids.splice(to, 0, ...ids.splice(from, 1));
  return ids;
}

// accountTitle is how an account is named in the panel.
export function accountTitle(account) {
  return account?.label || account?.name || account?.email || (account?.number ? `#${account.number}` : "");
}

// desktopPageKey is the key of the plugin page that shows an app's default
// window, as pluginPages names it; empty when the app has no desktop app.
export function desktopPageKey(app) {
  return app?.desktop_plugin && app?.desktop_app_id ? `app:${app.desktop_plugin}/${app.desktop_app_id}` : "";
}

// appDesktopGroups pairs each app that opens a desktop app with the page of
// its default window. These apps list their windows with Claude's, above
// the plugin pages; an app whose desktop app is not available has none.
export function appDesktopGroups(apps, pages) {
  const groups = [];
  for (const app of apps || []) {
    const key = desktopPageKey(app);
    const page = key && (pages || []).find((entry) => entry.key === key && entry.kind === "desktop-app");
    if (app.desktop && page) groups.push({ app, page });
  }
  return groups;
}

// appAccountDesktopPath is the address of an account's own window.
export function appAccountDesktopPath(app, account) {
  return `/app-accounts/${encodeURIComponent(app)}/${encodeURIComponent(account)}/desktop`;
}
