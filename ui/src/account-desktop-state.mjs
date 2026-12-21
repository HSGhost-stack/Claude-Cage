import { legacyProvider } from "./native-session-adapter.mjs";

export const desktopTitle = (a) =>
  a.number ? `#${String(a.number).padStart(2, "0")} ${a.label}` : a.label;

export function addDesktopBeside(panes, account, defaultEntry) {
  const current = panes.length ? panes : defaultEntry ? [defaultEntry] : [];
  if (current.some((pane) => pane.id === account.id)) return current;
  if (account.id === "default") return [account, ...current.slice(0, 1)];
  return current.length ? [current[0], account] : [account];
}

export function removeDesktopPane(panes, id) {
  const next = panes.filter((pane) => pane.id !== id);
  if (next.length === 1 && next[0].id === "default") return [];
  return next;
}

export function pasteActiveDesktopPane({ activePaneID, defaultControl, controls, text, onUnavailable }) {
  const target = activePaneID === "default" ? defaultControl : controls?.get(activePaneID);
  if (target?.pasteText(text)) return true;
  onUnavailable?.();
  return false;
}

export function activeDesktopPaneID(panes, focusedID = "") {
  if (!Array.isArray(panes) || !panes.length) return "default";
  return panes.some((pane) => pane.id === focusedID)
    ? focusedID
    : panes[panes.length - 1].id;
}

export function hasDefaultDesktop(catalog) {
  if (!catalog) return true;
  return !catalog.default_removed && !catalog.redirects?.default;
}

export function visibleDesktopCount(catalog) {
  const instances = catalog?.instances ?? catalog?.accounts ?? [];
  const others = instances.filter((item) => item.id !== "default");
  return (hasDefaultDesktop(catalog) ? 1 : 0) + others.length;
}

export function canDeleteDesktop(catalog) {
  return Boolean(catalog?.supported) && visibleDesktopCount(catalog) > 1;
}

export function isMultiDesktopMode(catalog) {
  return Boolean(catalog?.supported) && visibleDesktopCount(catalog) > 1;
}

export function soleDesktopInstance(catalog) {
  if (isMultiDesktopMode(catalog)) return null;
  const instances = catalog?.instances ?? catalog?.accounts ?? [];
  if (hasDefaultDesktop(catalog)) {
    return instances.find((item) => item.id === "default") || { id: "default", number: 0, label: "" };
  }
  return instances.find((item) => item.id !== "default") || null;
}

export function flatDesktopTooltip(instance, defaultLabel = "默认 Desktop", title = legacyProvider.desktop_title) {
  if (!instance) return title;
  const label = (instance.label || "").trim();
  const hasDetail = Boolean(instance.number > 0 || (label && label !== defaultLabel && label !== "默认 Desktop"));
  return hasDetail ? `${title} · ${desktopTitle(instance)}` : title;
}

export function mergedDefaultInstance(catalog) {
  const target = catalog?.redirects?.default;
  if (!target || !Array.isArray(catalog?.instances)) return null;
  return catalog.instances.find((item) => item.id === target) || null;
}

export function fallbackDesktopInstance(catalog) {
  const merged = mergedDefaultInstance(catalog);
  if (merged) return merged;
  if (!catalog?.default_removed || !Array.isArray(catalog?.instances)) return null;
  const others = catalog.instances.filter((item) => item.id !== "default");
  return others.find((item) => item.running) || others[0] || null;
}

export function reconcileAccountDesktopPanes(oldPanes, catalog, viewingDefault = false) {
  if (!catalog?.instances) return oldPanes;
  if (!oldPanes.length) {
    if (!viewingDefault) return oldPanes;
    const merged = mergedDefaultInstance(catalog);
    return merged && merged.id !== "default" ? [merged] : oldPanes;
  }
  if (oldPanes.length === 1 && catalog.redirects?.[oldPanes[0].id] === "default") return [];
  const seen = new Set();
  const updated = [];
  for (const pane of oldPanes) {
    const id = catalog.redirects?.[pane.id] || pane.id;
    if (id === "default" && !hasDefaultDesktop(catalog)) continue;
    const item = catalog.instances.find((a) => a.id === id) || (pane.id === id && id === "default" ? pane : null);
    if (!item || seen.has(id)) continue;
    // A reused display ID cannot transfer an open browser to a different account.
    if (pane.browser_profile && pane.account_id && id === pane.id && item.account_id !== pane.account_id) continue;
    // A native last-tab close ends a standalone display without a host stop job.
    if (pane.browser_only && pane.running && id === pane.id && item.running === false) continue;
    seen.add(id);
    updated.push(item);
  }
  return updated;
}

export function desktopClipboardState({ ready, focused, visible, windowVisible, native }) {
  const connected = Boolean(ready && focused && native);
  return {
    connected,
    pollingVisible: Boolean(connected && visible && windowVisible),
  };
}

// Guest PulseAudio mixes playback and captures microphone input across the
// whole environment (default Desktop, numbered account Desktops, account
// browsers, and plugin desktop apps), so viewing an isolated Desktop pane
// keeps the workbench speaker and microphone bridges active (#1290).
export function workbenchAudioEnabled({
  running,
  storageRecovery,
  environmentUpdateRequired,
  connectionError,
}) {
  return Boolean(
    running && !storageRecovery && !environmentUpdateRequired && !connectionError,
  );
}

// The workbench's own clipboard connection gives way to the desktop in front,
// which opens its own: both share one backend slot, and each connecting
// would take it from the other again and again.
export function workbenchYieldsClipboard({ accountDesktopShown, managementPage, page, pluginDesktopRunning }) {
  if (accountDesktopShown) return true;
  return managementPage === "plugin-view" && page?.kind === "desktop-app" && Boolean(pluginDesktopRunning?.[page.key]);
}

export function claudeDesktopUpdateEventAction({ job, dialogOpen, prompting }) {
  if (prompting || dialogOpen) return "ignore";
  if (job?.running) {
    if (job.kind === "claude-desktop-update" || job.kind === "claude-desktop-install") {
      return "ignore";
    }
    return "busy";
  }
  return "prompt";
}

// #1529: a numbered Desktop pane's account toolbar can be collapsed to give
// the remote display its height. The choice is a per-instance viewer
// preference: expanded unless this client stored "collapsed" for the id.
const desktopToolbarPrefix = "cage.desktop-toolbar-collapsed:";
export const desktopToolbarStorageKey = (id, scope = (key) => key) => scope(desktopToolbarPrefix + id);

export function readDesktopToolbarCollapsed(key, storage) {
  try {
    return (storage ?? globalThis.localStorage)?.getItem(key) === "1";
  } catch {
    return false;
  }
}

export function saveDesktopToolbarCollapsed(key, collapsed, storage) {
  try {
    const target = storage ?? globalThis.localStorage;
    if (collapsed) target?.setItem(key, "1");
    else target?.removeItem(key);
  } catch { /* The toolbar stays usable without storage; it just is not remembered. */ }
}

export function desktopMergeNoticeTarget(previousRedirect, catalog) {
  const nextRedirect = catalog?.redirects?.default || "";
  if (!nextRedirect || nextRedirect === previousRedirect) return null;
  return mergedDefaultInstance(catalog);
}
