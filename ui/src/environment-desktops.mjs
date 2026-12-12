import { nativeProvider } from "./native-session-adapter.mjs";
import { desktopAppPath } from "./plugin-desktop-app-state.mjs";

// The built-in adapter also receives update requests from the guest.
export const nativeDesktopPath = "/claude-desktop";

export function desktopUpdatePrompt(title, tr) {
  return {
    title: tr("更新 {0}？", title),
    body: tr("请先保存应用内的工作。更新会关闭应用，安装官方最新版本后重新打开；登录与设置继续保留。"),
    confirm: tr("更新应用"),
  };
}

// Only desktop pages registered by the host can supply package actions.
// Multiple harnesses may share one desktop installation.
export function desktopPackages(agents, pages = [], nativeInstalled = true) {
  const items = new Map();
  if (nativeInstalled && (!agents || agents.some(item => item.builtin && item.capabilities?.includes("desktop")))) {
    const provider = nativeProvider(agents);
    const path = nativeDesktopPath;
    items.set(path, { path, status: path, title: provider.desktop_title || provider.title + " Desktop", native: true });
  }
  for (const page of pages) {
    if (page.kind !== "desktop-app" || !page.plugin || !page.app?.id) continue;
    const path = desktopAppPath(page.plugin, page.app.id);
    items.set(path, { path, status: path + "/status", title: page.title || page.app.title || page.app.id });
  }
  return [...items.values()];
}

export async function installedDesktops(packages, request) {
  const result = await Promise.all(packages.map(async item => {
    try {
      const state = await request(item.status);
      return state?.installed ? { ...item, state } : null;
    } catch { return null; } // An unavailable adapter must not hide other installed packages.
  }));
  return result.filter(Boolean);
}

// A page snapshot can predate a start or stop in another window. Only grant
// permission to interrupt a running desktop after the user explicitly agrees.
// The host rechecks under its maintenance lock and owns the restart.
export async function requestDesktopUpdate(desktop, request, onConfirm, tr) {
  const state = await request(desktop.status + (desktop.native ? "?fresh=true" : ""));
  if (state?.busy) throw new Error(tr("另一个操作仍在进行，请稍候"));
  if (!state?.installed) throw new Error(tr("未找到对应的桌面程序，请检查插件是否已启用。"));
  const running = state.running || state.any_running;
  if (running && !(await onConfirm(desktopUpdatePrompt(desktop.title, tr)))) return null;
  return request(desktop.path + "/update", running ? { restart_running: true } : {});
}
