export const notificationModes = Object.freeze(["unfocused", "always", "off"]);

// Off until the user turns notifications on in Settings; enabling them is
// what asks the system for permission.
export const defaultNotificationPreferences = Object.freeze({
  turn_completion: "off",
  approval: "off",
  sound: true,
});

export function normalizeNotificationPreferences(raw) {
  const source = raw && typeof raw === "object" ? raw : {};
  return {
    turn_completion: notificationModes.includes(source.turn_completion)
      ? source.turn_completion
      : defaultNotificationPreferences.turn_completion,
    approval: notificationModes.includes(source.approval)
      ? source.approval
      : defaultNotificationPreferences.approval,
    sound: typeof source.sound === "boolean" ? source.sound : defaultNotificationPreferences.sound,
  };
}

// The way from the environment to this computer's tools stayed broken past
// a minute. It is told whatever the notification settings say, since calls
// from Claude fail meanwhile.
export const hostChannelDownKind = "host_channel_down";

// A plugin waits for the user in Cage's own window: a secret to add, a node
// or a release to allow. It is told whatever the settings say, as nothing
// happens until the user answers.
export const pluginRequestKind = "plugin_request";

export function notificationModeForEvent(prefs, kind) {
  if (kind === hostChannelDownKind || kind === pluginRequestKind) return "always";
  const normalized = normalizeNotificationPreferences(prefs);
  if (kind === "turn_completed") return normalized.turn_completion;
  if (kind === "approval_requested") return normalized.approval;
  return "off";
}

export function shouldDeliverNotification(prefs, event, viewState = {}) {
  if (!event || typeof event !== "object" || !event.kind) return false;
  const mode = notificationModeForEvent(prefs, event.kind);
  if (mode === "off") return false;
  if (mode === "always") return true;
  // "unfocused": suppress only when Cage is focused AND the user is already viewing this terminal.
  return !(Boolean(viewState.windowFocused) && Boolean(viewState.viewingTerminal));
}

export function buildNotificationContent(event, tr = (text, ...values) =>
  values.length ? text.replace(/\{(\d+)\}/g, (match, index) => (Number(index) < values.length ? String(values[index]) : match)) : text,
) {
  const parts = [event?.workspace_name, event?.terminal_title].filter((item) => typeof item === "string" && item.trim());
  const label = parts.join(" · ");
  if (event?.kind === hostChannelDownKind) {
    return {
      title: tr("与电脑工具的连接中断"),
      body: tr("第 {0} 段不通，自动恢复超过 1 分钟仍未成功。可在插件页重新加载，或重启环境。", Number(event.segment) || "?"),
    };
  }
  if (event?.kind === pluginRequestKind) {
    return { title: tr("插件等待你的确认"), body: tr("请回到 Cage 窗口处理插件的请求") };
  }
  if (event?.kind === "approval_requested") {
    return {
      title: tr("Claude Code 等待确认"),
      body: label ? tr("{0} · 点击前往终端处理", label) : tr("终端有操作等待确认，点击返回终端"),
    };
  }
  return {
    title: tr("Claude Code 已完成回复"),
    body: label ? tr("{0} · 点击返回终端", label) : tr("本轮回复已结束，点击返回终端"),
  };
}

export function createNotificationDeduplicator(limit = 256) {
  const seen = new Set();
  const order = [];
  return {
    admit(id) {
      if (typeof id !== "string" || !id) return true;
      if (seen.has(id)) return false;
      seen.add(id);
      order.push(id);
      if (order.length > limit) {
        seen.delete(order.shift());
      }
      return true;
    },
  };
}

export async function dispatchDesktopNotification(
  event,
  { prefs, viewState, nativeAvailable, native, tr, connectionId = "", dedup, webNotification = globalThis.Notification, onFocus } = {},
) {
  if (!event || !shouldDeliverNotification(prefs, event, viewState)) {
    return { delivered: false, reason: "suppressed" };
  }
  if (dedup && !dedup.admit(event.id)) {
    return { delivered: false, reason: "duplicate" };
  }
  const normalized = normalizeNotificationPreferences(prefs);
  const { title, body } = buildNotificationContent(event, tr);
  if (event.kind === hostChannelDownKind && nativeAvailable?.()) {
    // Flash the taskbar button; a window too old to know how gets a
    // notification instead.
    try {
      const flashed = await native("flashTaskbar", {});
      if (flashed?.flashed) return { delivered: true, flashed: true };
    } catch {
      // Fall through to a notification.
    }
  }
  if (nativeAvailable?.()) {
    return native("showNotification", {
      id: event.id || "",
      title,
      body,
      terminal_id: event.terminal_id || "",
      connection_id: connectionId || "",
      sound: normalized.sound,
    });
  }
  if (typeof webNotification === "function" && webNotification.permission === "granted") {
    const notice = new webNotification(title, {
      body,
      tag: event.id || undefined,
      silent: !normalized.sound,
    });
    if (onFocus) {
      notice.onclick = () => {
        globalThis.window?.focus?.();
        onFocus({ terminal_id: event.terminal_id || "", connection_id: connectionId || "" });
        notice.close?.();
      };
    }
    return { delivered: true, permission: "authorized" };
  }
  return { delivered: false, reason: "unavailable" };
}
