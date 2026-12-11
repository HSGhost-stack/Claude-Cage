// Claude Desktop and Claude account management, listed on the plugin page as
// two built-in parts that can be removed and installed again. This fork's
// addition; the application side is internal/workbench/claude_components.go.

export const claudeDesktopComponent = "claude-desktop";
export const claudeAccountsComponent = "claude-accounts";

// Titles and descriptions, in the form the plugin page keeps for its
// built-in plugins: source text that is translated when shown.
export const claudeComponentTexts = {
  [claudeDesktopComponent]: {
    title: "Claude Desktop",
    description: "在环境里运行 Claude 官方桌面应用。卸载后侧栏入口隐藏，登录与设置保留。",
    removal: "卸载会删除应用文件。登录、设置和项目留在环境中，重新安装后继续使用。",
  },
  [claudeAccountsComponent]: {
    title: "Claude 账号管理",
    description: "添加多个 Claude 账号，按额度分配和接续。卸载后侧栏入口隐藏，账号保留但不再生效。",
    removal: "已添加的账号会保留，但不再生效：新建的 Claude 终端使用环境原本的登录，也不再切换账号。重新安装后，账号和分组原样恢复。",
  },
};

// claudeComponentInstalled is false only when the application says the part
// was removed. Before the list is read, and with an application that has no
// such list, both parts are shown as they always were.
export function claudeComponentInstalled(components, name) {
  return !Array.isArray(components) || !components.some(item => item?.name === name && item.installed === false);
}

// What the market's card says each part adds, in the words it uses for plugins.
const contributes = { [claudeDesktopComponent]: { desktop_apps: [{}] }, [claudeAccountsComponent]: { views: [{}] } };
const item = name => ({ name, component: true, built_in: true, supported: true, enabled: true, permissions: [], tools: [], author: { official: true },
  contributes: contributes[name] });

// withClaudeComponentEntries adds the two parts to the plugin page's lists:
// an installed one after the other built-in plugins, a removed one among what
// can be installed. Nothing is added until the list has been read.
export function withClaudeComponentEntries(entries, components, icon = "") {
  if (!Array.isArray(components)) return entries;
  const known = components.filter(part => claudeComponentTexts[part?.name]);
  const installed = known.filter(part => part.installed !== false)
    .map(part => ({ name: part.name, component: true, plugin: item(part.name), offer: null, listing: null, reinstall: false, source: "builtin", icon }));
  const available = known.filter(part => part.installed === false)
    .map(part => ({ name: part.name, component: true, offer: item(part.name), source: "builtin", icon }));
  const names = new Set(known.map(part => part.name));
  const rest = entries.installed.filter(entry => !names.has(entry.name));
  const after = rest.findLastIndex(entry => entry.source === "builtin") + 1;
  return {
    installed: [...rest.slice(0, after), ...installed, ...rest.slice(after)],
    available: [...available, ...entries.available.filter(entry => !names.has(entry.name))],
  };
}
