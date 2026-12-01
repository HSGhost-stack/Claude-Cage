// Helpers of the 「密钥」 page that need no React.

export function splitHosts(text) {
  return String(text || "").split(/[\s,，]+/).map(host => host.trim().toLowerCase()).filter(Boolean);
}

export function describeInject(inject, tr = text => text) {
  if (!inject) return "";
  if (inject.type === "header") return tr("请求头") + " " + inject.name + (inject.prefix ? `: ${inject.prefix}…` : "");
  if (inject.type === "query") return tr("查询参数") + " " + inject.name;
  if (inject.type === "json") return tr("JSON 字段") + " " + inject.field;
  return "";
}

// consoleHost is the host of a provider console address, shown plainly
// beside the button that opens it.
export function consoleHost(address) {
  try {
    const url = new URL(address);
    return url.protocol === "https:" ? url.host : "";
  } catch { return ""; }
}

// releaseReminder is the warning shown before a value that was handed out
// is replaced or revoked; empty for one that never was.
export function releaseReminder(credential, guest, tr = (text, ...values) => values.reduce((out, value, index) => out.replace("{" + index + "}", value), text)) {
  if (!credential?.ever_released) return "";
  const plugin = credential.plugin || "";
  const base = guest ? tr("这个值曾经交给插件「{0}」（在环境内可见），在服务商处作废之前仍然有效。", plugin) : tr("这个值曾经交给插件「{0}」，在服务商处作废之前仍然有效。", plugin);
  const host = consoleHost(credential.console_url);
  return host ? base + " " + tr("请到服务商处作废旧值：{0}", host) : base;
}

export function nodeLabel(credential, tr = text => text) {
  if (!credential?.node) return tr("跟随环境出口");
  const name = credential.node_name || credential.node;
  if (credential.node_state === "revoked") return name + " · " + tr("已收回许可，已切断");
  return name + (credential.node_online === false ? " · " + tr("离线") : "");
}
