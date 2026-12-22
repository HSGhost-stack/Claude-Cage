// Item 7: the accounts of apps that plugins add. Pure helpers for the
// panel, kept apart so they can be tested without a browser.
import { desktopAvailability } from "./plugin-desktop-app-state.mjs";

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

// Preferences and launch arguments live on the host. Editing them doesn't
// require a running guest or a desktop page that has finished loading.
export function appDesktopAccess(app, status, pageAvailable = true) {
  const configure = Boolean(app.desktop && status?.account_desktops_supported !== false);
  const live = configure && pageAvailable ? status : null;
  return { configure, ...desktopAvailability(live, app.desktop_plugin, app.desktop_app_id) };
}

// A dual-mode app may sign in from a terminal even without desktop services.
export function canAddAppAccount(app, running, desktopStart) {
  const desktopLogin = app.login?.length ? app.login.includes("desktop") : app.desktop;
  return Boolean(running && !app.problem && (!desktopLogin || desktopStart));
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
export function moved(accounts, id, delta, pinned) {
  // A shortcut must not implicitly change the sequential scheduler's order.
  if (pinned) {
    const rest = moved(accounts.filter(a => a.id !== pinned), id, delta);
    let i = 0;
    return rest && accounts.map(a => a.id === pinned ? pinned : rest[i++]);
  }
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

// The display copy retains the IDs used for actions. Joining a detected
// identity still uses the original value, never the placeholder.
export function privateAppAccounts(apps, tr) {
  return apps?.map(app => ({
    ...app,
    accounts: app.accounts?.map(account => ({
      ...account, label: account.number ? "#" + String(account.number).padStart(2, "0") : tr("{0} 账号", app.title),
      name: "", email: "", organization: "",
    })),
  })) ?? apps;
}

// Only an unqualified application open follows this preference.
export function preferredDesktop(app) {
  return app?.accounts?.find(a => a.id === app.preferred_desktop && a.enabled && a.source !== "default");
}

// Project the same window order in the sidebar and the account cards. A null
// row represents the original window before it has a managed account ID.
// Never add that placeholder to the account registry or send it to the host.
export function desktopAccountRows(app, includeOriginal = false) {
  const accounts = app.accounts || [];
  if (!app.desktop || app.builtin) return accounts;
  const original = accounts.find(a => a.source === "default");
  const first = preferredDesktop(app) || original;
  return [
    ...(first ? [first] : []),
    ...(includeOriginal && !original ? [null] : []),
    ...accounts.filter(a => a !== first),
  ];
}

export function detectedLogin(app) {
  return app.default?.status === "ready" && !app.default.listed &&
    !app.accounts?.some(a => a.source === "default") ? app.default : null;
}

export function originalAccountEdit(app, view, fields) {
  return { app: app.app, action: "configure_default", identity: view.email,
    ...(view.label ? { label: view.label } : {}), ...fields };
}

// Detected logins have no host-side ID until the user explicitly joins.
// Partition their local labels by environment, plugin and identity without
// putting the account's email address in a storage key.
export async function detectedLabelKey(app, storageScope) {
  const email = detectedLogin(app)?.email;
  if (!app.desktop || !storageScope || !email || !globalThis.crypto?.subtle) return "";
  const identity = JSON.stringify([storageScope, app.app, desktopPageKey(app), email]);
  const bytes = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(identity));
  return "cage-desktop-label:" + Array.from(new Uint8Array(bytes), b => b.toString(16).padStart(2, "0")).join("");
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
    const page = key && (pages || []).find((entry) => entry.key === key && entry.kind === "desktop-app" && !entry.unsupported);
    if (app.desktop && page) groups.push({ app, page });
  }
  return groups;
}

// Only the unqualified entry needs to resolve an identity. A missing
// snapshot (including a failed refresh) is not an empty account list.
export function appEntryTarget(page, { apps, error }, agents) {
  if (page.kind !== "desktop-app") return { page };
  if (page.unsupported) return null;
  const app = appDesktopGroups(apps, [page])[0]?.app;
  if (!app) {
    const owners = agents?.filter(agent => desktopPageKey(agent) === page.key);
    if (owners?.length && owners.every(agent => agent.accounts === false)) return { page };
    if (owners?.some(agent => agent.accounts)) return null;
  }
  if (!apps || error || app?.error) return null;
  if (!app?.preferred_desktop) return { page };
  const account = preferredDesktop(app);
  return account && !app.problem ? { app: app.app, id: account.id } : null;
}

// appAccountDesktopPath is the address of an account's own window.
export function appAccountDesktopPath(app, account) {
  return `/app-accounts/${encodeURIComponent(app)}/${encodeURIComponent(account)}/desktop`;
}
