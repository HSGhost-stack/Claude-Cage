// What the phone app around this page can do, and the computers it knows.
// Kept apart from the components so it can be tested without a browser.

// shellCan says whether the app lists a capability. An app too old to
// describe itself lists none.
export function shellCan(shell, capability) {
  return Array.isArray(shell?.capabilities) && shell.capabilities.includes(capability);
}

// deviceList is the computers to offer: the one shown first, then the
// other connected ones, then the saved ones not connected now.
export function deviceList(state) {
  const all = Array.isArray(state?.devices) ? state.devices.filter(device => device && typeof device.id === "string") : [];
  const rank = device => device.id === state.current ? 0 : device.connected === false ? 2 : 1;
  return all.map((device, index) => ({ ...device, index })).sort((a, b) => rank(a) - rank(b) || a.index - b.index)
    .map(({ index: _, ...device }) => device);
}

// canSwitch says whether the heading offers other computers.
export function canSwitch(shell, state) {
  return shellCan(shell, "device-select") && deviceList(state).length > 1;
}

// The reasons the app gives for showing its own interface, as the page
// says them. "not_configured" (an app that does not try) says nothing.
export const interfaceReasons = {
  host_old: "电脑上的 Cage 版本较旧，没有提供手机界面",
  unsigned: "电脑上的手机界面没有发布签名",
  bad_signature: "电脑上的手机界面签名不符",
  invalid: "电脑上的手机界面清单无效",
  download: "电脑上的手机界面下载失败",
  storage: "手机无法保存电脑的界面",
};

// interfaceNotice is the note shown when the page is the app's own
// interface for a reason worth telling; "" otherwise.
export function interfaceNotice(info) {
  if (info?.ui !== "bundled" || !interfaceReasons[info.reason]) return "";
  return info.reason;
}

// loadShellInfo reads, once, what the phone app says about this page: which
// interface it is and where plugin pages' files are served. Only the phone
// app serves /link-shell.json; elsewhere the answer is null.
let shellInfo = null;
export function loadShellInfo() {
  if (!shellInfo) {
    shellInfo = typeof window !== "undefined" && window.__cageShell && typeof fetch === "function"
      ? fetch("/link-shell.json", { credentials: "same-origin" }).then(r => r.ok ? r.json() : null).catch(() => null)
      : Promise.resolve(null);
  }
  return shellInfo;
}

// pluginViewsBase is where the app serves plugin pages, or "" when it does
// not.
export function pluginViewsBase(info) {
  return typeof info?.views === "string" && /^\/plugin-views\/[A-Za-z0-9_-]+\/$/.test(info.views) ? info.views : "";
}
