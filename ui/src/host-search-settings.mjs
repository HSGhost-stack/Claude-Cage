// The search role as the settings page shows it: which provider answers
// Claude's project searches, and why the search tools are not offered when
// they are not.

export const searchReasons = Object.freeze(["off", "program_missing", "provider_unavailable", "not_serving"]);

const defaultTr = (text, ...values) =>
  values.length ? text.replace(/\{(\d+)\}/g, (match, index) => (Number(index) < values.length ? String(values[index]) : match)) : text;

export function normalizeSearchView(raw) {
  const source = raw && typeof raw === "object" ? raw : {};
  const providers = Array.isArray(source.providers)
    ? source.providers.filter((p) => p && typeof p.name === "string" && p.name)
    : [];
  if (!providers.some((p) => p.built_in)) providers.unshift({ name: "search", built_in: true });
  const provider = typeof source.provider === "string" && providers.some((p) => p.name === source.provider) ? source.provider : providers[0].name;
  return {
    provider,
    providers,
    available: source.available === true,
    reason: searchReasons.includes(source.reason) ? source.reason : "",
    common: Array.isArray(source.common) ? source.common.filter((r) => typeof r === "string") : [],
    rules: typeof source.rules === "string" ? source.rules : "",
  };
}

export function providerLabel(provider, tr = defaultTr) {
  if (provider.built_in) return tr("内置搜索");
  return provider.display_name || provider.name;
}

export function searchReasonLabel(reason, tr = defaultTr) {
  switch (reason) {
    case "off":
      return tr("内置搜索已在插件页停用");
    case "program_missing":
      return tr("没有找到随 Cage 安装的搜索程序 rg，请重新安装 Cage。在此之前 Claude 会用它自己的搜索方式。");
    case "provider_unavailable":
      return tr("所选的搜索插件没有运行");
    case "not_serving":
      return tr("主机工具未开启");
    default:
      return "";
  }
}
