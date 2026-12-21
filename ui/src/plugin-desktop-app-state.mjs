export const desktopAppPath = (plugin, app) =>
  `/desktop-apps/${encodeURIComponent(plugin)}/${encodeURIComponent(app)}`;

const vmLifecycleJobKinds = new Set([
  "rebuild",
  "start",
  "stop",
  "setup",
  "restore",
  "settings",
  "resources",
  "storage",
  "storage-recovery",
  "device-reset",
  "device-reset-restore",
  "guest-install",
  "environment-update",
]);

const sessionAllowedGlobalJobKinds = new Set([
  "claude-desktop-install",
  "claude-desktop-update",
  "claude-desktop-start",
  "claude-desktop-stop",
  "claude-desktop-remove",
  "desktop-instance-start",
  "desktop-instance-stop",
  "environment-tools",
  "tailscale-install",
  "safety",
  "network-recovery",
  "proxy",
  "proxy-update",
  "proxy-network",
  "project",
]);

export function desktopAppTargetKey(plugin, appID) {
  return `${plugin}/${appID}`;
}

export function isVMLifecycleJobRunning(job) {
  return Boolean(job?.running && vmLifecycleJobKinds.has(job.kind));
}

export function isOwnDesktopAppJob(job, plugin, appID, trackedJobID = "") {
  if (!job?.kind?.startsWith("desktop-app-")) return false;
  const target = desktopAppTargetKey(plugin, appID);
  if (job.target) return job.target === target;
  return Boolean(trackedJobID && job.id === trackedJobID);
}

export function isDesktopAppSessionAllowedDuringJob(job, plugin, appID) {
  if (!job?.running) return true;
  if (
    job.kind === "desktop-app-install" ||
    job.kind === "desktop-app-update" ||
    job.kind === "desktop-app-remove"
  ) {
    return Boolean(job.target && job.target !== desktopAppTargetKey(plugin, appID));
  }
  return sessionAllowedGlobalJobKinds.has(job.kind);
}

// Viewing a running window needs no start request. Only the session
// controls touch a display service, while package changes remain global.
// A network check can close egress without stopping the local environment.
export function desktopAvailability(status, plugin, appID) {
  const job = status?.job;
  // The built-in default window can run without independent desktop support.
  const view = Boolean(status?.vm_running && (!plugin || status.account_desktops_supported !== false) &&
    !status.storage_recovery?.required && !isVMLifecycleJobRunning(job));
  const idle = !job?.running;
  const otherPackage = job?.target && ["desktop-app-install", "desktop-app-update", "desktop-app-remove"].includes(job.kind);
  const session = view && Boolean(plugin
    ? isDesktopAppSessionAllowedDuringJob(job, plugin, appID)
    : idle || otherPackage);
  const ready = status?.ready !== false && !status?.environment_update_required;
  return { view, start: session && ready, stop: session, maintain: view && ready && idle };
}

export function derivePluginDesktopAppState({
  plugin,
  appID,
  status,
  state,
  submitting = false,
  jobID = "",
  visible = true,
  windowVisible = true,
}) {
  const job = status?.job;
  const access = desktopAvailability(status, plugin, appID);
  const globalJobRunning = Boolean(job?.running);
  const ownJob = isOwnDesktopAppJob(job, plugin, appID, jobID);
  const ownGlobalJobRunning = globalJobRunning && ownJob;
  const ownSessionBusy = Boolean(state?.busy);
  const sessionBlockedByGlobalJob =
    !access.start;
  const trackingGlobalJob = Boolean(jobID);
  const sessionBusy =
    submitting || ownSessionBusy || !(state?.running ? access.stop : access.start) || trackingGlobalJob;
  const maintenanceBusy =
    submitting || !access.maintain || ownSessionBusy || trackingGlobalJob;
  const otherGlobalJobRunning = globalJobRunning && !ownJob;
  const canPollStatus = Boolean(
    visible && windowVisible && access.view,
  );
  const pollIntervalMs = ownSessionBusy ? 800 : 5000;
  const progressMessage = ownGlobalJobRunning
    ? job?.message || ""
    : ownSessionBusy
      ? state?.message || ""
      : "";
  const progressHasDetails = Boolean(ownGlobalJobRunning && progressMessage);
  const refreshDisabled = submitting || !access.view;

  return {
    ownJob,
    ownGlobalJobRunning,
    ownSessionBusy,
    otherGlobalJobRunning,
    sessionBlockedByGlobalJob,
    sessionBusy,
    maintenanceBusy,
    canView: access.view,
    canPollStatus,
    pollIntervalMs,
    progressMessage,
    progressHasDetails,
    refreshDisabled,
  };
}

// Desktop plugins and account desktops require the same guest services.
// Other views from the same plugin still work in a cloud container.
export function pluginNavigation(pages, selected, status) {
  const supported = status?.account_desktops_supported !== false;
  const isApp = page => page.kind === "desktop-app";
  const items = supported ? pages : pages.map(page => isApp(page) ? { ...page, unsupported: true } : page);
  return {
    pages: items,
    openPage: items.find(page => page.key === selected && !page.unsupported),
    desktopAppPages: items.filter(page => isApp(page) && !page.unsupported),
  };
}
