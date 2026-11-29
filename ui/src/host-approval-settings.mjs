// What an unanswered question about this computer comes to, in the order
// the settings page offers them.
export const approvalTimeoutModes = Object.freeze(["pending", "allow", "deny"]);

export const defaultApprovalSettings = Object.freeze({
  timeout: "pending",
  wait_seconds: 120,
  min_wait_seconds: 30,
  max_wait_seconds: 1800,
});

export function normalizeApprovalSettings(raw) {
  const source = raw && typeof raw === "object" ? raw : {};
  const bound = (value, fallback) => (Number.isInteger(value) && value > 0 ? value : fallback);
  const min = bound(source.min_wait_seconds, defaultApprovalSettings.min_wait_seconds);
  const max = Math.max(min, bound(source.max_wait_seconds, defaultApprovalSettings.max_wait_seconds));
  const wait = bound(source.wait_seconds, defaultApprovalSettings.wait_seconds);
  return {
    timeout: approvalTimeoutModes.includes(source.timeout) ? source.timeout : defaultApprovalSettings.timeout,
    wait_seconds: Math.min(max, Math.max(min, wait)),
    min_wait_seconds: min,
    max_wait_seconds: max,
  };
}

// parseWaitSeconds reads what the user typed: whole seconds within range,
// or null.
export function parseWaitSeconds(text, settings = defaultApprovalSettings) {
  const trimmed = String(text ?? "").trim();
  if (!/^\d+$/.test(trimmed)) return null;
  const seconds = Number(trimmed);
  if (seconds < settings.min_wait_seconds || seconds > settings.max_wait_seconds) return null;
  return seconds;
}

const defaultTr = (text, ...values) =>
  values.length ? text.replace(/\{(\d+)\}/g, (match, index) => (Number(index) < values.length ? String(values[index]) : match)) : text;

export function waitSecondsLabel(seconds, tr = defaultTr) {
  const minutes = Math.floor(seconds / 60);
  const rest = seconds % 60;
  if (minutes === 0) return tr("{0} 秒", rest);
  if (rest === 0) return tr("{0} 分钟", minutes);
  return tr("{0} 分 {1} 秒", minutes, rest);
}

// The parts of the way from the environment to this computer's tools, as
// the backend numbers them.
export function channelSegmentLabel(segment, tr = defaultTr) {
  switch (segment) {
    case 1:
      return tr("环境内的中继");
    case 2:
      return tr("端口转发");
    case 3:
      return tr("电脑上的工具服务");
    case 4:
      return tr("电脑上启动程序");
    default:
      return tr("未知");
  }
}
