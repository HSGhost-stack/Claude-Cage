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

export function nodeLabel(credential, tr = text => text) {
  if (!credential?.node) return tr("跟随环境出口");
  const name = credential.node_name || credential.node;
  if (credential.node_state === "revoked") return name + " · " + tr("已收回许可，已切断");
  return name + (credential.node_online === false ? " · " + tr("离线") : "");
}
