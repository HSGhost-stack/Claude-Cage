import React, { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import {
  ArrowLeft, Blocks, Check, ChevronDown, ChevronRight, CircleAlert, Clock, Copy, Download, FileCode2, Folder, FolderOpen, Globe2,
  Keyboard, LoaderCircle, Monitor, PanelLeft, Plug, Power, RefreshCw, RotateCcw, Search, Settings, ShieldCheck, Smartphone, SquareTerminal, Store, Trash2, TriangleAlert, Wrench,
} from "lucide-react";
import { api, writeClipboard } from "./api";
import { getClientContext, isRemoteClient, runtimeURL } from "./client-context.mjs";
import { useWindowVisibility } from "./window-visibility";
import { sameState } from "./workspace-state.mjs";
import "./host-plugins.css";
import { activeInterfaceLanguage, translate, useTranslation } from "./interface-language.mjs";
import { formatMarketAuthor, localizedPluginText } from "./plugin-i18n.mjs";
import { localizeBackendMessage } from "./backend-message.mjs";
import { DisplaySizeWarning } from "./display-size-warning";
import { desktopAvailability } from "./plugin-desktop-app-state.mjs";
import { desktopAppPath } from "./plugin-desktop-app";
import { PluginDesktopAppLaunchSettings } from "./desktop-launch-args";
import { claudeComponentTexts } from "./claude-components-state.mjs";
import { ClaudeComponentPage, RemovedClaudeComponents, claudeComponentEntries } from "./claude-components";
import { declaresTools, grantOutcome, lineDiff, marketPermissionChange, permissionChange, settingsOutcome } from "./plugin-review.mjs";

const permissions = {
  files: { title: "读写文件", text: "读取或修改这台电脑上的文件。", icon: FolderOpen },
  commands: { title: "运行命令", text: "以你的系统账户在这台电脑上运行命令。", icon: SquareTerminal },
  screen: { title: "查看屏幕", text: "截取或读取屏幕上显示的内容。", icon: Monitor },
  input: { title: "控制键盘和鼠标", text: "模拟键盘输入和鼠标操作。", icon: Keyboard },
  network: { title: "访问网络", text: "从这台电脑连接网络上的服务。", icon: Globe2 },
};
const builtIn = {
  commands: { title: "命令", description: "在已打开的项目文件夹中运行命令，较长的命令可在后台运行并稍后读取结果。" },
  search: { title: "项目搜索", description: "在已共享的项目里按内容或文件名搜索，直接在这台电脑上运行，比在环境里递归搜索快得多。" },
  ...claudeComponentTexts,
};
const toolNotes = {
  run_command: "在项目文件夹中运行一条命令",
  command_job: "读取或停止后台运行的命令",
  search_files: "按内容搜索项目文件",
  find_files: "按文件名或路径找项目文件",
  search_excludes: "查看或修改搜索的排除规则",
};
// Built-in plugins' own tools; a third-party plugin's tool of the same name
// is described by the plugin.
const builtInTools = { commands: ["run_command", "command_job"], search: ["search_files", "find_files", "search_excludes"] };
const knownIcons = { commands: SquareTerminal, search: Search, clock: Clock, "desktop-ui": Monitor, "mobile-ui": Smartphone };
const sources = { builtin: "内置", default: "默认预装", local: "手动安装", catalog: "随应用附带", market: "插件市场" };
const runtimeNames = { uv: "uv", uvx: "uv", npx: "Node.js (npx)", node: "Node.js", python3: "Python 3", python: "Python", powershell: "PowerShell" };
const platformNames = { darwin: "macOS", windows: "Windows", linux: "Linux" };

function missingProgramGuide(program) {
  const base = (program || "").replace(/\.exe$/i, "").toLowerCase();
  if (base === "uv" || base === "uvx") return translate("请先在本机安装 uv（https://docs.astral.sh/uv/）并确保终端中可运行 {0}，然后点击「重新加载插件」。", program);
  if (base === "npx" || base === "node" || base === "npm") return translate("请先在本机安装 Node.js（https://nodejs.org/）并确保终端中可运行 {0}，然后点击「重新加载插件」。", program);
  if (base === "python3" || base === "python") return translate("请先在本机安装 Python 3（https://www.python.org/）并确保终端中可运行 {0}，然后点击「重新加载插件」。", program);
  return translate("请先在本机安装 {0} 并确保终端中可运行，然后点击「重新加载插件」。", program);
}

const words = name => name.split(/[-_\s]+/).filter(Boolean);
export const pluginTitle = (plugin, fallbackSource = null) => plugin.built_in && builtIn[plugin.name] && translate(builtIn[plugin.name].title)
  || localizedPluginText(plugin, "displayName", activeInterfaceLanguage(), fallbackSource)
  || plugin.display_name
  || words(plugin.name).map(word => word[0].toUpperCase() + word.slice(1)).join(" ") || plugin.name;
const pluginText = (plugin, fallbackSource = null) => plugin.built_in && builtIn[plugin.name] && translate(builtIn[plugin.name].description)
  || localizedPluginText(plugin, "description", activeInterfaceLanguage(), fallbackSource)
  || plugin.description || translate("插件没有提供说明");
const permissionText = list => list?.length ? list.map(name => permissions[name]?.title ? translate(permissions[name].title) : name).join(translate("、")) : translate("未声明任何权限");
// The app explains in problem when a plugin needs a newer app: a guest plugin,
// an unmet engines range or more than one MCP server. Otherwise an unsupported
// plugin was not built for this system.
const unsupportedLabel = item => item.problem ? translate("需要更新 Cage") : translate("不支持此系统");

// contributions lists what a plugin adds to the app beyond its tools: pages in
// the sidebar. Every MCP plugin has a server, so servers alone are not shown
// here; they appear as tools. Link handlers are not in effect yet, so they are
// not promised either.
const urlHost = pattern => pattern.replace(/^[a-z]+:\/\//, "").replace(/\/.*$/, "").replace(/:\*$/, "");
function contributions(item) {
  const contributes = item?.contributes || {};
  const list = [];
  for (const cli of contributes.cli_apps || []) {
    list.push({ key: `cli:${cli.app}`, icon: SquareTerminal, title: cli.title + " · CLI",
      text: [cli.npm, cli.command?.join(" ")].filter(Boolean).join(" · ") });
  }
  for (const app of contributes.desktop_apps || []) {
    list.push({ key: `app:${app.id}`, icon: Monitor, title: translate("应用「{0}」", app.title || app.id),
      text: translate("在环境中安装并运行厂商的官方桌面应用，默认使用最新版本，可在侧栏打开、更新或卸载。应用的登录与数据保留在环境里。") });
  }
  for (const server of contributes.mcp_servers || []) {
    if (!server.proxy) continue;
    const { host, path, port, port_file: portFile } = server.proxy;
    const address = `http://${host?.includes(":") ? `[${host}]` : host}${port ? `:${port}` : ""}${path || "/"}`;
    list.push({ key: `proxy:${server.id}`, icon: Plug, title: translate("转接本机 MCP"),
      text: translate("连接这台电脑上已经在运行的 MCP 服务 {0}，不运行插件的代码。", portFile ? `${address} (${portFile})` : address) });
  }
  for (const view of contributes.views || []) {
    const hosts = [...new Set((view.open_urls || []).map(urlHost))];
    const floating = view.presentation === "floating";
    list.push({
      key: `view:${view.id}`,
      icon: PanelLeft,
      title: floating ? translate("浮窗「{0}」", view.title || view.id) : translate("页面「{0}」", view.title || view.id),
      text: floating
        ? (hosts.length
          ? translate("在工作台上打开一个可拖动的半透明浮窗。浮窗在隔离的框架中运行，只能使用这个插件自己的工具。它可以在内置浏览器中打开：{0}。", hosts.join(", "))
          : translate("在工作台上打开一个可拖动的半透明浮窗。浮窗在隔离的框架中运行，只能使用这个插件自己的工具。它不能打开网页。"))
        : (hosts.length
          ? translate("在侧栏添加一个页面。页面在隔离的框架中运行，只能使用这个插件自己的工具。它可以在内置浏览器中打开：{0}。", hosts.join(", "))
          : translate("在侧栏添加一个页面。页面在隔离的框架中运行，只能使用这个插件自己的工具。它不能打开网页。")),
    });
  }
  return list;
}
const contributionText = item => contributions(item).map(entry => entry.title).join(translate("；"));

// purposes are what a plugin is for: abilities for Claude, from its MCP
// servers, and changes to the app, from its pages. A plugin without
// contributions is a first-version one: one MCP server.
export function purposes(item) {
  const contributes = item?.contributes;
  if (!contributes) return ["Agent 工具"];
  const list = [];
  if (contributes.mcp_servers?.length) list.push("Agent 工具");
  if (contributes.views?.length) list.push("界面扩展");
  if (contributes.cli_apps?.length) list.push("CLI");
  if (contributes.desktop_apps?.length) list.push("桌面应用");
  return list;
}
// categoryNames are the market's sections. The app lists only those it
// knows, in the order the market gives, so new ones can come later.
const categoryNames = { desktop: "桌面控制", developer: "开发", system: "系统与状态", network: "网络", files: "文件", productivity: "效率", example: "示例" };
const categoriesOf = item => (item?.categories || []).filter(name => categoryNames[name]);
function PurposeTags({ item }) {
  const tr = useTranslation();
  const list = purposes(item), categories = categoriesOf(item);
  return list.length || categories.length ? <span className="plugin-purposes">
    {categories.map(name => <span key={`category:${name}`} className="plugin-purpose category">{tr(categoryNames[name])}</span>)}
    {list.map(label => <span key={label} className="plugin-purpose">{tr(label)}</span>)}
  </span> : null;
}
const size = bytes => !bytes ? "" : bytes < 1024 * 1024 ? `${Math.max(1, Math.round(bytes / 1024))} KB` : `${(bytes / 1024 / 1024).toFixed(1)} MB`;

// useHostPlugins keeps the plugin list current while something shows it,
// and reads the plugin market once when first shown.
export function useHostPlugins(active) {
  const windowVisible = useWindowVisibility();
  const [view, setView] = useState(null), [loadError, setLoadError] = useState(""), [actionError, setActionError] = useState(""), [busy, setBusy] = useState("");
  const [market, setMarket] = useState({ loading: false, loaded: false });
  const [drafts, setDrafts] = useState({ loading: false, loaded: false, ready: false, items: [], error: "" });
  const [syncStatus, setSyncStatus] = useState(null);
  const [bridgeStatus, setBridgeStatus] = useState(null);
  const mounted = useRef(true), revision = useRef(0), marketRevision = useRef(0), draftsRevision = useRef(0), busyRef = useRef("");
  const beginBusy = useCallback((key) => {
    busyRef.current = key;
    setBusy(key);
  }, []);
  const endBusy = useCallback(() => {
    busyRef.current = "";
    if (mounted.current) setBusy("");
  }, []);
  const refreshRemoteExtras = useCallback(async () => {
    if (!isRemoteClient()) {
      setSyncStatus(null);
      setBridgeStatus(null);
      return;
    }
    try {
      const [sync, bridge] = await Promise.all([
        api("/client/plugins/sync").catch(() => null),
        api("/client/plugins/bridge").catch(() => null),
      ]);
      if (!mounted.current) return;
      if (sync) setSyncStatus(previous => (sameState(previous, sync) ? previous : sync));
      if (bridge) setBridgeStatus(previous => (sameState(previous, bridge) ? previous : bridge));
    } catch { /* Remote client status is best-effort alongside /host-tools. */ }
  }, []);
  const refresh = useCallback(async () => {
    const current = ++revision.current;
    try {
      const value = await api("/host-tools");
      if (mounted.current && current === revision.current) {
        setView(previous => (sameState(previous, value) ? previous : value));
        setLoadError("");
      }
    } catch (e) { if (mounted.current && current === revision.current) setLoadError(e.message); }
    await refreshRemoteExtras();
  }, [refreshRemoteExtras]);
  const loadMarket = useCallback(async (fresh = false) => {
    const current = ++marketRevision.current;
    setMarket(previous => ({ ...previous, loading: true }));
    try {
      const value = await api(`/host-tools/market${fresh ? "?refresh=1" : ""}`);
      if (mounted.current && current === marketRevision.current) setMarket({ ...value, loading: false, loaded: true });
    } catch (e) {
      if (mounted.current && current === marketRevision.current)
        setMarket(previous => ({ ...previous, loading: false, loaded: true, missing: e.status === 404, error: e.status === 404 ? "" : e.message }));
    }
  }, []);
  const loadDrafts = useCallback(async () => {
    const current = ++draftsRevision.current;
    setDrafts(previous => ({ ...previous, loading: true }));
    try {
      const value = await api("/host-tools/drafts");
      if (mounted.current && current === draftsRevision.current) {
        const nextItems = value?.drafts || [];
        setDrafts(previous => {
          const same = previous.loaded && previous.ready === Boolean(value?.ready) && sameState(previous.items, nextItems) && !previous.error;
          return same ? { ...previous, loading: false } : { loading: false, loaded: true, ready: Boolean(value?.ready), items: nextItems, error: "" };
        });
      }
    } catch (e) {
      if (mounted.current && current === draftsRevision.current)
        setDrafts(previous => ({ ...previous, loading: false, loaded: true, error: e.status === 404 ? "" : e.message }));
    }
  }, []);
  useEffect(() => { mounted.current = true; return () => { mounted.current = false; }; }, []);
  // "light" keeps only the plugin list current, slowly, for the plugin pages
  // in the main sidebar; the market is read once the plugin views are shown.
  const browsing = active === true;
  useEffect(() => {
    if (!browsing) setActionError("");
  }, [browsing]);
  useEffect(() => {
    if (!active || !windowVisible) return;
    void refresh();
    if (browsing) void loadDrafts();
    const timer = setInterval(() => {
      if (!busyRef.current) {
        void refresh();
        if (browsing) void loadDrafts();
      }
    }, browsing ? 5000 : 30000);
    return () => { revision.current++; clearInterval(timer); };
  }, [active, browsing, refresh, loadDrafts, windowVisible]);
  useEffect(() => { if (browsing && !market.loaded && !market.loading) void loadMarket(); }, [browsing, market.loaded, market.loading, loadMarket]);
  // change sends one request; key names what is in progress, for the buttons.
  const change = useCallback(async (body, key = "change") => {
    beginBusy(key); setActionError(""); revision.current++;
    try {
      const value = await api("/host-tools", body);
      if (mounted.current) {
        setView(value);
        setLoadError("");
      }
      if (body.install || body.remove || body.restore_default) void loadMarket();
      return true;
    } catch (e) { if (mounted.current) setActionError(e.message); return false; }
    finally { endBusy(); }
  }, [beginBusy, endBusy, loadMarket]);
  const readDraftFile = useCallback(async (id, relPath) => {
    return api(`/host-tools/drafts/file?id=${encodeURIComponent(id)}&path=${encodeURIComponent(relPath)}`);
  }, []);
  const installDraft = useCallback(async (body) => {
    beginBusy(`draft-install:${body.id}`); setActionError(""); revision.current++;
    try {
      const value = await api("/host-tools/drafts/install", body);
      if (mounted.current) {
        setView(value);
        setLoadError("");
      }
      void loadDrafts();
      void loadMarket();
      return true;
    } catch (e) { if (mounted.current) setActionError(e.message); return false; }
    finally { endBusy(); }
  }, [beginBusy, endBusy, loadDrafts, loadMarket]);
  const discardDraft = useCallback(async (id) => {
    beginBusy(`draft-discard:${id}`); setActionError("");
    try {
      await api("/host-tools/drafts/discard", { id });
      void loadDrafts();
      return true;
    } catch (e) { if (mounted.current) setActionError(e.message); return false; }
    finally { endBusy(); }
  }, [beginBusy, endBusy, loadDrafts]);
  const triggerSync = useCallback(async () => {
    beginBusy("sync"); setActionError("");
    try {
      const value = await api("/client/plugins/sync", {});
      if (mounted.current) setSyncStatus(value);
      setTimeout(() => { if (mounted.current) void refresh(); }, 800);
      return true;
    } catch (e) { if (mounted.current) setActionError(e.message); return false; }
    finally { endBusy(); }
  }, [beginBusy, endBusy, refresh]);
  const toggleBridge = useCallback(async (plugin, shared) => {
    beginBusy(`bridge:${plugin}`); setActionError("");
    try {
      const value = await api("/client/plugins/bridge", { plugin, shared });
      if (mounted.current) setBridgeStatus(value);
      void refresh();
      return true;
    } catch (e) { if (mounted.current) setActionError(e.message); return false; }
    finally { endBusy(); }
  }, [beginBusy, endBusy, refresh]);
  const error = actionError || loadError;
  return { view, error, busy, change, market, loadMarket, drafts, loadDrafts, readDraftFile, installDraft, discardDraft, syncStatus, bridgeStatus, triggerSync, toggleBridge };
}

// pluginEntries merges what is installed with what can be installed, so the
// sidebar and the detail page describe each plugin the same way.
export function pluginEntries(model) {
  const view = model.view;
  if (!view) return { installed: [], available: [] };
  const offers = new Map();
  for (const item of view.catalog || []) offers.set(item.name, { ...item, source: "catalog" });
  for (const item of model.market?.entries || []) {
    const bundled = offers.get(item.name);
    if (!bundled || item.update || !bundled.supported) offers.set(item.name, { ...item, source: "market" });
  }
  const installed = view.plugins.map(plugin => {
    const offer = offers.get(plugin.name);
    // listing is the market's card for an installed plugin; offer only when it is
    // newer, or when the installed version failed to load (installed again as is).
    const reinstall = offer?.source === "market" && !offer.update && Boolean(plugin.failed) && offer.supported;
    return { name: plugin.name, plugin, offer: offer?.source === "market" && (offer.update || reinstall) ? offer : null, reinstall,
      listing: offer?.source === "market" ? offer : null,
      source: plugin.built_in ? "builtin" : plugin.default ? "default" : offers.get(plugin.name)?.source || "local",
      icon: plugin.icon ? runtimeURL(`/host-tools/icon?name=${encodeURIComponent(plugin.name)}`) : "" };
  });
  const names = new Set(view.plugins.map(plugin => plugin.name));
  const available = [...offers.values()].filter(item => !names.has(item.name) && !item.installed && !item.installed_version)
    .map(item => ({ name: item.name, offer: item, source: item.source,
      icon: item.icon && item.source === "market" ? runtimeURL(`/host-tools/icon?name=${encodeURIComponent(item.name)}&market=1`) : "" }));
  return claudeComponentEntries({ installed, available }, model);
}

function entryInfo(entry, view) {
  const item = entry.plugin || entry.offer;
  const fallback = entry.listing || entry.offer;
  const plugin = entry.plugin;
  let state = { tone: "", label: "可安装" };
  if (plugin) {
    state = plugin.component ? { tone: "online", label: "已安装" }
      : plugin.problem && !plugin.needs_settings ? { tone: "problem", label: "无法使用" }
      : plugin.enabled === false ? { tone: "off", label: "已停用" }
      : !plugin.supported ? { tone: "problem", label: unsupportedLabel(plugin) }
      : plugin.needs_settings ? { tone: "waiting", label: "需要配置" }
      : !view.enabled ? { tone: "", label: "未开启" }
      : plugin.proxy?.state === "waiting" ? { tone: "waiting", label: "等待服务" }
      : plugin.loaded ? { tone: "online", label: "运行中" }
      : view.running ? { tone: "", label: "未加载" } : { tone: "waiting", label: "等待启动" };
  } else if (!item.supported) state = { tone: "problem", label: unsupportedLabel(item) };
  return { item, title: pluginTitle(item, fallback), text: plugin?.problem || pluginText(item, fallback), version: item.version, state };
}

export function pluginPageTitle(model, page) {
  if (page.kind === "market") return translate("插件市场");
  if (page.kind === "drafts") return translate("待审核草稿");
  if (page.kind !== "plugin") return translate("插件设置");
  const { installed, available } = pluginEntries(model);
  const entry = [...installed, ...available].find(item => item.name === page.name);
  return entry ? pluginTitle(entry.plugin || entry.offer, entry.listing || entry.offer) : pluginTitle({ name: page.name });
}

export function PluginIcon({ name, src, builtIn: isBuiltIn, size: pixels = 36 }) {
  const [failed, setFailed] = useState("");
  if (src && failed !== src) return (
    <span className="plugin-icon picture" aria-hidden="true" style={{ "--plugin-icon-size": `${pixels}px` }}>
      <img src={src} alt="" draggable="false" onError={() => setFailed(src)} />
    </span>
  );
  const Glyph = knownIcons[name];
  const hue = [...name].reduce((value, letter) => (value * 31 + letter.codePointAt(0)) % 360, 17);
  const letters = words(name).slice(0, 2).map(word => word[0].toUpperCase()).join("") || "?";
  return (
    <span className={`plugin-icon ${isBuiltIn ? "built-in" : ""}`} aria-hidden="true"
      style={{ "--plugin-hue": hue, "--plugin-icon-size": `${pixels}px` }}>
      {Glyph ? <Glyph size={Math.round(pixels * 0.5)} strokeWidth={1.9} /> : letters}
    </span>
  );
}

// ProxyDetails describes a plugin that forwards an MCP service already
// running on this computer: where Cage connects, and each shared project's
// connection.
function ProxyDetails({ proxy }) {
  const tr = useTranslation();
  const host = proxy.host?.includes(":") ? `[${proxy.host}]` : proxy.host;
  return (
    <section className="plugin-banner" role="status" aria-label={tr("转接本机 MCP")}>
      <Plug size={17} />
      <div>
        <strong>{tr("转接本机 MCP")}</strong>
        <p>{tr("这个插件没有自己的代码：Cage 直接连接这台电脑上已经在运行的 MCP 服务，把它的工具以插件的名字提供给每个共享项目里的 Agent。")}</p>
        <p>{tr("服务地址")} <code>{`http://${host}${proxy.path || "/"}`}</code></p>
        <p>{proxy.port_file ? tr("端口：每次连接前从项目里的 {0} 读取（字段 {1}）", proxy.port_file, proxy.port_field) : tr("端口：固定为 {0}", proxy.port)}</p>
        <p>{tr("服务断开时，调用最多等待 {0} 秒重连", proxy.wait_seconds)}</p>
        {proxy.state === "waiting" && <p>{tr("还没有连上过这个服务。服务启动后会自动检查并启用，大约每 10 秒探测一次。")}</p>}
        {proxy.projects?.length > 0 && <ul className="plugin-proxy-projects">
          {proxy.projects.map(project => <li key={project.dir}>
            <code>{project.dir}</code>{" "}
            {project.connected ? tr("已连接，{0} 个工具", project.tools) : !project.registered ? tr("没有端口文件，未提供给这个项目") : tr("未连接")}
          </li>)}
        </ul>}
        {proxy.skipped?.length > 0 && <p>{tr("已跳过无法提供的工具：{0}", proxy.skipped.join(", "))}</p>}
        <p>{tr("服务本身不受 Cage 出网保护的拦截。如果它提供能执行任意代码的工具，这些代码以你的权限在那个程序里运行，也能联网。")}</p>
      </div>
    </section>
  );
}

function StateChip({ state }) {
  return <span className={`plugin-state ${state.tone}`}><i />{translate(state.label)}</span>;
}

// installPlugin asks before third-party code from the market is installed.
async function installPlugin(model, entry, onConfirm) {
  if (entry.component) return model.components.install(entry.name);
  const offer = entry.offer;
  const replace = Boolean(entry.plugin);
  const changed = replace ? marketPermissionChange(entry.plugin.permissions, offer.permissions) : { added: [], removed: [] };
  const changeNote = changed.added.length || changed.removed.length
    ? translate("权限有变化：新增 {0}；移除 {1}。原有的「始终允许」会撤销，之后重新询问。", changed.added.length ? permissionText(changed.added) : translate("无"), changed.removed.length ? permissionText(changed.removed) : translate("无"))
    : replace && entry.plugin.always ? translate("权限没变，原有的「始终允许」会保留。") : "";
  const failedNote = entry.reinstall ? translate("已安装的版本没能加载，会直接用市场上的同一版本替换它。") : "";
  const undeclaredNote = offer.kind !== "guest" && !declaresTools(offer) ? translate("这个插件没有在清单里声明它的工具：装好第一次运行之前，无法核对它会提供哪些工具。") : "";
  const adds = contributionText(offer);
  const runs = offer.kind === "guest"
    ? translate("插件在 Cage 环境中以普通用户身份运行，它声明需要：{0}。", permissionText(offer.permissions))
    : translate("插件以你的系统账户权限在这台电脑上运行，它声明需要：{0}。调用前会弹窗征求你的同意，你可以选择始终允许。", permissionText(offer.permissions));
  // A plugin with tools can be allowed for good at install: the user's nod is remembered.
  const offerAlways = !replace && offer.source === "market" && purposes(offer).includes("Agent 工具");
  const answer = offer.source === "market" ? await onConfirm({
    title: entry.reinstall ? translate("重新安装「{0}」？", pluginTitle(offer)) : replace ? translate("更新「{0}」到 {1}？", pluginTitle(offer), offer.version) : translate("安装「{0}」？", pluginTitle(offer)),
    body: [runs, adds && translate("它还会添加：{0}。", adds), failedNote, changeNote, undeclaredNote, translate("只安装你信任的插件。"), replace && translate("旧版本会移到数据目录的 plugins-removed 中保留。")].filter(Boolean).join(" "),
    confirm: entry.reinstall ? "重新安装" : replace ? "更新" : "安装",
    ...(offerAlways ? { check: "安装后始终允许它的工具，不再逐次询问" } : {}),
  }) : true;
  if (!answer) return false;
  const body = offer.source === "market" ? { install: offer.name, source: "market", ...(replace ? { replace: true } : {}) } : { install: offer.name };
  const installed = await model.change(body, `install:${offer.name}`);
  if (installed && answer.checked) await model.change({ plugin: offer.name, always: true }, `always:${offer.name}`);
  return installed;
}

// HostPluginsNav is the main sidebar's way into the plugin sidebar.
// pluginPages are the pages of plugins that are installed, turned on and can
// run; each opens in the workspace from its own entry in the main sidebar.
export function pluginPages(model) {
  const pages = [];
  for (const plugin of model.view?.plugins || []) {
    if (plugin.enabled === false || !plugin.supported || plugin.problem || plugin.needs_settings) continue;
    for (const view of plugin.contributes?.views || []) {
      if (!view.url) continue;
      const title = !view.title || (plugin.display_name && view.title === plugin.display_name)
        ? pluginTitle(plugin)
        : view.title;
      pages.push({
        key: `${plugin.name}/${view.id}`,
        plugin: plugin.name,
        view,
        title,
        floating: view.presentation === "floating",
        icon: plugin.icon ? runtimeURL(`/host-tools/icon?name=${encodeURIComponent(plugin.name)}`) : "",
      });
    }
    // A desktop application opens in the workspace like a page, under its own key.
    for (const app of plugin.contributes?.desktop_apps || []) {
      pages.push({ key: `app:${plugin.name}/${app.id}`, kind: "desktop-app", plugin: plugin.name, app, title: app.title || pluginTitle(plugin),
        icon: plugin.icon ? runtimeURL(`/host-tools/icon?name=${encodeURIComponent(plugin.name)}`) : "" });
    }
  }
  return pages;
}

export function PluginPageIcon({ src }) {
  const [failed, setFailed] = useState(false);
  if (!src || failed) return <PanelLeft size={17} aria-hidden="true" />;
  return <img className="plugin-page-icon" src={src} alt="" draggable="false" onError={() => setFailed(true)} />;
}

export function PluginPagesNav({ pages, selected, floatingOpen = [], desktopRunning = {}, status, onOpen, onDesktopStop }) {
  const tr = useTranslation();
  return pages.map(page => {
    const isSelected = !page.floating && selected === page.key;
    const isFloatingOpen = page.floating && floatingOpen.includes(page.key);
    if (page.kind === "desktop-app") {
      const isRunning = Boolean(desktopRunning[page.key]);
      const access = desktopAvailability(status, page.plugin, page.app.id);
      return (
        <div key={page.key} className={`account-desktop-row ${isSelected ? "active" : ""}`}>
          <button
            className="sidebar-link"
            aria-current={isSelected ? "page" : undefined}
            disabled={page.unsupported || !access.view || page.accountsPending}
            onClick={() => onOpen(page)}
            title={page.unsupported ? tr("此环境不支持") : page.accountsPending ? tr("正在读取账号…") : undefined}
            aria-label={page.unsupported ? undefined : tr("打开 {0}", page.title)}
          >
            <PluginPageIcon key={page.icon} src={page.icon} />
            {page.title}
            {page.unsupported && <small>{tr("此环境不支持")}</small>}
            {isRunning ? <span className="account-desktop-status" aria-hidden="true">●</span> : null}
          </button>
          <DisplaySizeWarning keys={[desktopAppPath(page.plugin, page.app.id)]} label={page.title} />
          {isRunning && onDesktopStop && (
            <div className="terminal-row-actions" role="group" aria-label={tr("{0} 的操作", page.title)}>
              <button
                type="button"
                className="icon-button"
                aria-label={tr("关闭应用")}
                title={tr("关闭应用")}
                disabled={page.unsupported || !access.stop}
                onClick={(event) => onDesktopStop(page, event.currentTarget)}
              >
                <Power size={14} />
              </button>
            </div>
          )}
        </div>
      );
    }
    return (
      <button key={page.key} className={`sidebar-link ${isSelected ? "selected" : ""}`}
        aria-current={isSelected ? "page" : undefined}
        aria-pressed={page.floating ? isFloatingOpen : undefined}
        onClick={() => onOpen(page)} aria-label={tr("打开 {0}", (page.title))}>
        <PluginPageIcon key={page.icon} src={page.icon} />
        {page.title}
        {isFloatingOpen && <span className="plugin-floating-dot" aria-hidden="true" />}
      </button>
    );
  });
}

export function HostPluginsNav({ open, onOpen }) {
  const tr = useTranslation();
  return (
    <button className="sidebar-link host-plugins-entry" onClick={onOpen} aria-expanded={open} aria-controls="plugin-sidebar">
      <Blocks size={17} />{tr("插件")}<ChevronRight size={15} className="trailing-icon" />
    </button>
  );
}

function SidebarSection({ title, count, open, onToggle, action, children }) {
  return (
    <section className="plugin-sidebar-section">
      <div className="plugin-sidebar-heading">
        <button type="button" aria-expanded={open} onClick={onToggle}>
          {open ? <ChevronDown size={14} /> : <ChevronRight size={14} />}<span>{title}</span>
          {count !== undefined && <em>{count}</em>}
        </button>
        {action}
      </div>
      {open && <div className="plugin-sidebar-rows">{children}</div>}
    </section>
  );
}

function PluginRow({ entry, view, selected, busy, onSelect, onInstall }) {
  const tr = useTranslation();
  const info = entryInfo(entry, view);
  const action = !entry.plugin ? info.item.supported && "安装" : entry.offer?.supported && (entry.reinstall ? "重新安装" : "更新");
  const installing = busy === `install:${entry.name}`;
  return (
    <div className={`plugin-row ${selected ? "selected" : ""} ${entry.plugin?.enabled === false ? "off" : ""}`}>
      <button type="button" className="plugin-row-main" aria-current={selected ? "page" : undefined} onClick={onSelect}
        title={`${info.title}${info.version ? ` ${info.version}` : ""}\n${info.text}`}>
        <PluginIcon name={entry.name} src={entry.icon} builtIn={entry.source === "builtin"} />
        <span className="plugin-row-text">
          <span className="plugin-row-title"><strong>{info.title}</strong>{info.version && <small>{info.version}</small>}</span>
          <span className="plugin-row-description">{info.text}</span>
          <span className="plugin-row-meta">{entry.plugin || !info.item.supported ? <StateChip state={info.state} /> : <span>{translate(sources[entry.source])}</span>}</span>
        </span>
      </button>
      {action && <button type="button" className="plugin-row-action" disabled={Boolean(busy)} onClick={onInstall}>
        {installing ? <LoaderCircle size={12} className="spin" /> : null}{installing ? (entry.plugin ? tr("正在更新") : tr("正在安装")) : tr(action)}
      </button>}
    </div>
  );
}

// marketQuery matches a plugin against what the user typed.
const matches = (entry, query) => {
  const needle = query.trim().toLowerCase();
  if (!needle) return true;
  const item = entry.plugin || entry.offer;
  const fallback = entry.listing || entry.offer;
  const categories = categoriesOf(entry.offer || entry.listing || item).map(name => translate(categoryNames[name]));
  const author = (entry.offer || entry.listing)?.author?.name || "";
  return [
    entry.name,
    pluginTitle(item, fallback),
    pluginText(item, fallback),
    item.display_name || "",
    item.description || "",
    author,
    ...categories,
  ].some(text => text.toLowerCase().includes(needle));
};

export function HostPluginsSidebar({ visible, model, page, onPage, onBack, onConfirm }) {
  const tr = useTranslation();
  const { view, error, busy, market, drafts } = model;
  const sidebar = useRef(null);
  const list = useRef(null);
  const [query, setQuery] = useState("");
  const [open, setOpen] = useState(true);
  const { installed, available } = useMemo(() => pluginEntries(model), [model]);
  const shown = installed.filter(entry => matches(entry, query));
  const updates = installed.filter(entry => entry.offer?.supported).length;
  const installable = available.filter(entry => entry.offer.supported).length;
  const draftCount = drafts?.items?.length || 0;
  const inMarket = page?.kind === "market" || page?.kind === "plugin" && !installed.some(entry => entry.name === page.name);
  const inDrafts = page?.kind === "drafts";
  useLayoutEffect(() => {
    if (!visible) return;
    setQuery("");
    setOpen(true);
    list.current.scrollTop = 0;
    sidebar.current?.focus({ preventScroll: true });
  }, [visible]);
  useEffect(() => {
    if (!visible) return;
    const leave = event => {
      if (event.key !== "Escape" || event.defaultPrevented || document.querySelector('[role="dialog"], .settings-page')) return;
      // Only from the plugin views: a terminal or page beside them keeps its Escape.
      // The page's own title counts, since opening a plugin page focuses it.
      const target = event.target;
      const inPlugins = target.closest?.(".plugin-sidebar, .plugin-panel") || target.closest?.(".management-page")?.querySelector(".plugin-panel");
      if (!inPlugins || target.matches?.('input[type="search"]') && target.value) return;
      onBack();
    };
    window.addEventListener("keydown", leave);
    return () => window.removeEventListener("keydown", leave);
  }, [visible, onBack]);
  return (
    <aside ref={sidebar} id="plugin-sidebar" className="workspace-sidebar plugin-sidebar" aria-label={tr("插件")}
      data-open={visible} inert={!visible} tabIndex={-1}>
      <div className="sidebar-top">
        <span className="plugin-sidebar-title">
          <button className="icon-button" onClick={onBack} aria-label={tr("返回工作台侧栏")} title={tr("返回工作台侧栏（Esc）")}><ArrowLeft size={16} /></button>
          {tr("插件")}
        </span>
        <span className="plugin-sidebar-tools">
          <button className="icon-button" disabled={!view?.enabled || Boolean(busy)} onClick={() => model.change({ reload: true }, "reload")}
            aria-label={tr("重新加载插件")} title={tr("重新加载插件")}><RefreshCw size={15} className={busy === "reload" ? "spin" : undefined} /></button>
          <button className={`icon-button ${page?.kind === "settings" ? "active" : ""}`} aria-current={page?.kind === "settings" ? "page" : undefined}
            onClick={() => onPage({ kind: "settings" })} aria-label={tr("插件设置")} title={tr("插件设置")}><Settings size={16} /></button>
        </span>
      </div>
      <label className="plugin-search">
        <Search size={15} aria-hidden="true" />
        <input type="search" value={query} onChange={event => setQuery(event.target.value)} placeholder={tr("搜索已安装的插件")} aria-label={tr("搜索已安装的插件")} />
      </label>
      <div className="plugin-sidebar-body" ref={list}>
        <button type="button" className={`plugin-market-entry ${inMarket ? "selected" : ""}`} aria-current={inMarket ? "page" : undefined}
          onClick={() => onPage({ kind: "market" })}>
          <span className="plugin-market-entry-icon"><Store size={18} /></span>
          <span><strong>{tr("插件市场")}</strong><small>{market.loading && !market.loaded ? tr("正在读取…") : market.error ? tr("暂时无法读取") : updates ? tr("{0} 个可更新 · {1} 个可安装", (updates), (installable)) : installable ? tr("{0} 个可安装", (installable)) : tr("浏览和安装插件")}</small></span>
          {updates > 0 && <em aria-hidden="true">{updates}</em>}
          <ChevronRight size={15} className="trailing-icon" />
        </button>
        <button type="button" className={`plugin-market-entry ${inDrafts ? "selected" : ""}`} aria-current={inDrafts ? "page" : undefined}
          onClick={() => onPage({ kind: "drafts" })}>
          <span className="plugin-market-entry-icon"><FileCode2 size={18} /></span>
          <span><strong>{tr("待审核草稿")}</strong><small>{draftCount ? tr("{0} 个自定义插件待审核", draftCount) : tr("审核 Agent 提交的插件")}</small></span>
          {draftCount > 0 && <em aria-hidden="true">{draftCount}</em>}
          <ChevronRight size={15} className="trailing-icon" />
        </button>
        {view && !view.enabled && view.available && <button type="button" className="plugin-sidebar-notice" onClick={() => onPage({ kind: "settings" })}>
          <ShieldCheck size={17} /><span><strong>{tr("主机工具未开启")}</strong><small>{tr("插件不会运行。点此前往设置开启。")}</small></span>
        </button>}
        {!view && <p className="plugin-sidebar-hint" role={error ? "alert" : "status"}>{error || tr("正在读取插件…")}</p>}
        {view && <SidebarSection title={tr("已安装")} count={installed.length} open={open} onToggle={() => setOpen(value => !value)}>
          {shown.map(entry => <PluginRow key={entry.name} entry={entry} view={view} busy={busy}
            selected={page?.kind === "plugin" && page.name === entry.name}
            onSelect={() => onPage({ kind: "plugin", name: entry.name })} onInstall={() => installPlugin(model, entry, onConfirm)} />)}
          {!shown.length && <p className="plugin-sidebar-hint">{query ? tr("没有匹配的插件") : tr("还没有安装插件")}</p>}
        </SidebarSection>}
        {view && <RemovedClaudeComponents entries={available} Section={SidebarSection} render={entry => <PluginRow key={entry.name} entry={entry} view={view}
          busy={busy || model.components?.busy} selected={page?.kind === "plugin" && page.name === entry.name}
          onSelect={() => onPage({ kind: "plugin", name: entry.name })} onInstall={() => installPlugin(model, entry, onConfirm)} />} />}
      </div>
      {error && view && <p className="plugin-sidebar-error" role="alert">{localizeBackendMessage(error, tr)}</p>}
    </aside>
  );
}

function marketByline(item) {
  return formatMarketAuthor(item?.author, translate);
}

function MarketCard({ entry, view, busy, onOpen, onInstall }) {
  const tr = useTranslation();
  const info = entryInfo(entry, view);
  const offer = entry.offer || entry.listing;
  const update = Boolean(entry.plugin && entry.offer);
  const installing = busy === `install:${entry.name}`;
  return (
    <article className="plugin-card-item">
      <button type="button" className="plugin-card-main" onClick={onOpen} aria-label={tr("查看 {0}", (info.title))}
        aria-describedby={`market-author-${entry.name}`}>
        <PluginIcon name={entry.name} src={entry.icon} size={44} />
        <span className="plugin-card-text">
          <span className="plugin-row-title"><strong>{info.title}</strong><small>{update && !entry.reinstall ? `${entry.plugin.version || "?"} → ${offer.version}` : offer.version}</small></span>
          <span className="plugin-byline" id={`market-author-${entry.name}`}>{marketByline(offer)}</span>
          <span className="plugin-card-description">{pluginText(offer)}</span>
          <PurposeTags item={offer} />
        </span>
      </button>
      <footer>
        <span className="plugin-card-permissions" title={permissionText(offer.permissions)}>
          <ShieldCheck size={13} />{offer.permissions?.length ? permissionText(offer.permissions) : tr("无需额外权限")}
        </span>
        {entry.plugin && !update ? <span className="plugin-state online"><i />{tr("已安装")}</span>
          : !offer.supported ? <span className="plugin-state problem" title={offer.problem || undefined}><i />{unsupportedLabel(offer)}</span>
          : <button type="button" className="primary" disabled={Boolean(busy)} onClick={onInstall}>
            {installing ? <LoaderCircle size={14} className="spin" /> : <Download size={14} />}{installing ? update ? tr("正在更新") : tr("正在安装") : entry.reinstall ? tr("重新安装") : update ? tr("更新") : tr("安装")}
          </button>}
      </footer>
    </article>
  );
}

const builtInWorkbenches = [
  { id: "desktop-ui", title: "PC 工作台", description: "打开 PC 工作台时自动检查界面更新。" },
  { id: "mobile-ui", title: "安卓工作台", description: "安卓设备连接电脑时自动检查界面更新。" },
];

function Market({ model, onConfirm, onPage }) {
  const tr = useTranslation();
  const { view, busy, market } = model;
  const [query, setQuery] = useState("");
  const [category, setCategory] = useState("");
  const { installed, available } = pluginEntries(model);
  const listed = [...installed.filter(entry => entry.listing), ...available];
  // Only sections that have something in them are offered.
  const sections = (market.categories || Object.keys(categoryNames)).filter(name => categoryNames[name]
    && listed.some(entry => categoriesOf(entry.offer || entry.listing).includes(name)));
  const chosen = sections.includes(category) ? category : "";
  const shown = entry => matches(entry, query) && (!chosen || categoriesOf(entry.offer || entry.listing).includes(chosen));
  const keyword = query.trim().toLowerCase();
  const workbenches = chosen ? [] : builtInWorkbenches.filter(({ id, title, description }) =>
    `${id} ${tr(title)} ${tr(description)} ${tr("内置工作台")}`.toLowerCase().includes(keyword));
  const updates = installed.filter(entry => entry.offer && shown(entry));
  const offers = available.filter(shown);
  // Installed plugins stay in the market, marked as such, as in VS Code.
  const current = installed.filter(entry => entry.listing && !entry.offer && shown(entry));
  const card = entry => <MarketCard key={entry.name} entry={entry} view={view} busy={busy}
    onOpen={() => onPage({ kind: "plugin", name: entry.name })} onInstall={() => installPlugin(model, entry, onConfirm)} />;
  const fetched = market.fetched ? new Date(market.fetched) : null;
  return (
    <div className="plugin-market">
      <header className="plugin-market-head">
        <div>
          <h2>{tr("插件市场")}</h2>
          <p>{tr("来自社区插件仓库。安装前请查看插件声明的权限，只安装你信任的插件。")}</p>
        </div>
        <div className="plugin-market-tools">
          <label className="plugin-search large">
            <Search size={16} aria-hidden="true" />
            <input type="search" value={query} onChange={event => setQuery(event.target.value)} placeholder={tr("搜索插件市场")} aria-label={tr("搜索插件市场")} />
          </label>
          {!market.missing && <button type="button" disabled={market.loading} onClick={() => model.loadMarket(true)}>
            <RefreshCw size={15} className={market.loading ? "spin" : undefined} />{tr("刷新")}
          </button>}
        </div>
        {fetched && !Number.isNaN(fetched.getTime()) && <small className="plugin-market-fetched">{tr("更新于") + " "}{fetched.toLocaleString(activeInterfaceLanguage())}</small>}
      </header>
      {sections.length > 0 && <div className="plugin-categories" role="group" aria-label={tr("按分类查看")}>
        <button type="button" aria-pressed={!chosen} onClick={() => setCategory("")}>{tr("全部")}</button>
        {sections.map(name => <button key={name} type="button" aria-pressed={chosen === name} onClick={() => setCategory(name)}>{tr(categoryNames[name])}</button>)}
      </div>}
      {market.error && <div className="plugin-banner problem" role="alert"><TriangleAlert size={17} /><div><strong>{tr("暂时无法读取社区插件")}</strong><p>{localizeBackendMessage(market.error, tr)}</p></div>
        <button type="button" onClick={() => model.loadMarket(true)}>{tr("重试")}</button></div>}
      {workbenches.length > 0 && <section className="plugin-market-section">
        <h3>{tr("内置工作台")}</h3>
        <div className="plugin-card-grid">
          {workbenches.map(({ id, title, description }) => (
            <article className="plugin-card plugin-workbench-card" key={id}>
              <PluginIcon name={id} builtIn size={44} />
              <div className="plugin-card-text">
                <span className="plugin-row-title"><strong>{tr(title)}</strong></span>
                <p className="plugin-workbench-description">{tr(description)}</p>
                <span className="plugin-state">{tr("内置")} · {tr("不可卸载")}</span>
              </div>
            </article>
          ))}
        </div>
      </section>}
      {updates.length > 0 && <section className="plugin-market-section">
        <h3>{tr("可更新")}<em>{updates.length}</em></h3>
        <div className="plugin-card-grid">{updates.map(card)}</div>
      </section>}
      {(!keyword || !workbenches.length || offers.length > 0) && <section className="plugin-market-section">
        <h3>{tr("可安装")}<em>{offers.length}</em></h3>
        {offers.length ? <div className="plugin-card-grid">{offers.map(card)}</div>
          : market.loading ? <p className="plugin-loading" role="status"><LoaderCircle size={16} className="spin" />{tr("正在读取插件市场…")}</p>
          : market.error && !query ? null
          : <div className="plugin-empty compact"><Store size={22} /><p>{query ? tr("没有匹配的插件。") : chosen ? tr("这个分类下没有可安装的新插件。") : current.length ? tr("市场里的插件都已安装。") : tr("没有可安装的新插件。")}</p></div>}
      </section>}
      {current.length > 0 && <section className="plugin-market-section">
        <h3>{tr("已安装")}<em>{current.length}</em></h3>
        <div className="plugin-card-grid">{current.map(card)}</div>
      </section>}
    </div>
  );
}

function CopyField({ value, label }) {
  const tr = useTranslation();
  const [copied, setCopied] = useState("");
  const copy = async () => {
    try { await writeClipboard(value); setCopied("已复制"); }
    catch { setCopied("复制失败，请手动选中复制"); }
  };
  return (
    <div className="plugin-copy-field">
      <code>{value}</code>
      <button type="button" onClick={copy} aria-label={label}>{copied === "已复制" ? <Check size={15} /> : <Copy size={15} />}{copied ? tr(copied) : tr("复制")}</button>
    </div>
  );
}

// Grants shows whether the plugin's tools are asked about on each call or
// allowed for good. The same grant covers calls from Claude and from the
// plugin's own pages. Commands are judged by the capability table in
// settings, for every project.
function Grants({ model, plugin }) {
  const tr = useTranslation();
  const { busy, change } = model;
  const key = `always:${plugin.name}`;
  if (plugin.built_in && plugin.name === "search") {
    return (
      <section className="plugin-grants" aria-label={tr("授权")}>
        <div className="plugin-grants-head">
          <div><strong>{tr("授权")}</strong><p>{tr("搜索按能力表里的「读项目文件」授权，默认始终允许，不弹窗。只能搜已共享的项目文件夹，不跟随指向项目外的链接，结果会脱敏。")}</p></div>
        </div>
      </section>
    );
  }
  if (plugin.proxy) {
    return (
      <section className="plugin-grants" aria-label={tr("授权")}>
        <div className="plugin-grants-head">
          <div><strong>{tr("授权")}</strong><p>{tr("转接插件按能力表里的「本机开发服务」授权，默认始终允许，不弹窗，结果会脱敏。服务的端口不会加入命令能连接的端口：是 Cage 自己去连，命令仍然连不上它。")}</p></div>
        </div>
      </section>
    );
  }
  if (plugin.built_in && plugin.name === "commands") {
    return (
      <section className="plugin-grants" aria-label={tr("授权")}>
        <div className="plugin-grants-head">
          <div><strong>{tr("授权")}</strong><p>{tr("命令按能力授权：命令里实际调用的每个程序都会归到一项能力，全部属于始终允许就直接运行，有需要询问的就弹窗，有被拒绝或无法识别的就整条拒绝。在设置的「电脑操作确认」里查看和修改能力表，对所有项目生效。")}</p></div>
        </div>
      </section>
    );
  }
  // Inside the environment and declaring nothing: its tools are never asked
  // about, so there is nothing to choose.
  if (plugin.kind === "guest" && !(plugin.permissions || []).length) {
    return (
      <section className="plugin-grants" aria-label={tr("授权")}>
        <div className="plugin-grants-head">
          <div>
            <strong>{tr("授权")}</strong>
            <p>{tr("这个插件在环境内运行，没有声明权限，调用它的工具不需要确认。")}</p>
          </div>
        </div>
      </section>
    );
  }
  const always = Boolean(plugin.always);
  return (
    <section className="plugin-grants" aria-label={tr("授权")}>
      <div className="plugin-grants-head">
        <div>
          <strong>{tr("授权")}</strong>
          <p>{always ? tr("Agent 和插件页面调用它的工具时不再询问。插件更新后如果需要新的权限，会重新询问。") : tr("Agent 或插件页面每次调用它的工具前，都会弹窗询问。")}</p>
        </div>
        <div className="plugin-segmented" role="radiogroup" aria-label={tr("调用工具时")}>
          <button type="button" role="radio" aria-checked={!always} disabled={Boolean(busy)} onClick={() => always && change({ plugin: plugin.name, always: false }, key)}>{tr("每次询问")}</button>
          <button type="button" role="radio" aria-checked={always} disabled={Boolean(busy)} onClick={() => !always && change({ plugin: plugin.name, always: true }, key)}>{tr("始终允许")}</button>
        </div>
      </div>
    </section>
  );
}

// PluginSettings is the form for the values a plugin asks the user for. The
// app never sends a secret back: one that is set shows as such and can only
// be replaced or cleared.
function PluginSettings({ model, plugin, onConfirm, hidden = false }) {
  const tr = useTranslation();
  const { busy, change } = model;
  const settings = plugin.settings || [];
  const [values, setValues] = useState(() => Object.fromEntries(settings.filter(item => item.type !== "secret").map(item => [item.id, item.value || ""])));
  const [secrets, setSecrets] = useState({}), [cleared, setCleared] = useState([]), [failed, setFailed] = useState(false);
  const serverValuesRef = useRef(Object.fromEntries(settings.filter(item => item.type !== "secret").map(item => [item.id, item.value || ""])));
  useEffect(() => {
    const prevServer = serverValuesRef.current;
    const nextServer = Object.fromEntries(settings.filter(item => item.type !== "secret").map(item => [item.id, item.value || ""]));
    serverValuesRef.current = nextServer;
    setValues(current => {
      let changed = false;
      const merged = { ...current };
      for (const [id, nextVal] of Object.entries(nextServer)) {
        // Only adopt refreshed server values for fields the user has not edited locally.
        if ((current[id] || "") === (prevServer[id] || "") && (current[id] || "") !== nextVal) {
          merged[id] = nextVal;
          changed = true;
        }
      }
      return changed ? merged : current;
    });
  }, [settings]);
  const key = `settings:${plugin.name}`, guest = plugin.kind === "guest";
  const dirty = settings.some(item => item.type !== "secret" && (values[item.id] || "") !== (item.value || ""))
    || Object.values(secrets).some(Boolean) || cleared.length > 0;
  const save = async event => {
    event.preventDefault();
    const body = {};
    for (const item of settings) {
      if (item.type !== "secret") body[item.id] = values[item.id] || null;
      else if (secrets[item.id]) body[item.id] = secrets[item.id];
      else if (cleared.includes(item.id)) body[item.id] = null;
    }
    const giving = settings.some(item => item.type === "secret" && secrets[item.id]);
    if (guest && giving && !await onConfirm({ title: translate("把密钥交给环境内的插件？"), danger: true, confirm: translate("仍然保存"),
      body: translate("这个插件在 Cage 环境中运行，密钥会离开这台电脑，以环境变量交给它的程序。环境内以同一用户运行的其他程序，包括其他 Agent，也可能读取到它。只在你信任这个插件时继续。") })) return;
    const saved = await change({ plugin: plugin.name, settings: body, ...(guest && giving ? { confirm_guest_secrets: true } : {}) }, key);
    setFailed(!saved);
    if (saved) { setSecrets({}); setCleared([]); }
  };
  const set = (id, value) => setValues(previous => ({ ...previous, [id]: value }));
  return (
    <form className="plugin-config-form" hidden={hidden} onSubmit={save} aria-label={tr("设置")}>
      <p className="plugin-page-lead">{guest
        ? tr("这些值以环境变量交给插件在 Cage 环境中的程序，保存后插件会重新启动。密钥用你的 Cage 账户加密保存，之后不再显示；交给环境内的插件前需要你确认风险。")
        : tr("这些值以环境变量交给插件在这台电脑上的程序，保存后插件会重新启动。密钥用你的 Cage 账户加密保存，之后不再显示；Cage 锁定时，用到密钥的插件会停止，解锁后自动恢复。")}</p>
      {settings.map(item => {
        const id = `plugin-setting-${plugin.name}-${item.id}`, clearing = cleared.includes(item.id);
        const value = values[item.id] || "";
        return <div key={item.id} className="plugin-setting">
          <label htmlFor={id}><strong>{item.title}</strong>{item.required && <em>{tr("必填")}</em>}</label>
          {item.description && <p>{item.description}</p>}
          {item.type === "secret" ? <div className="plugin-setting-row">
            <input id={id} type="password" autoComplete="new-password" spellCheck={false} maxLength={8192} disabled={Boolean(busy)}
              value={secrets[item.id] || ""} placeholder={item.set && !clearing ? tr("已设置，留空保持不变") : tr("未设置")}
              onChange={event => { const next = event.target.value; setSecrets(previous => ({ ...previous, [item.id]: next })); setCleared(previous => previous.filter(other => other !== item.id)); }} />
            {item.set && <button type="button" disabled={Boolean(busy) || clearing}
              onClick={() => { setSecrets(previous => ({ ...previous, [item.id]: "" })); setCleared(previous => [...previous, item.id]); }}>{clearing ? tr("将清除") : tr("清除")}</button>}
          </div>
          : item.type === "boolean" ? <span className="plugin-switch small">
            <input id={id} role="switch" type="checkbox" disabled={Boolean(busy)} checked={(value || item.default || "false") === "true"}
              onChange={event => set(item.id, event.target.checked ? "true" : "false")} />
            <span aria-hidden="true" />
          </span>
          : item.type === "choice" ? <select id={id} disabled={Boolean(busy)} value={value || item.default || ""} onChange={event => set(item.id, event.target.value)}>
            {!item.default && <option value="">{tr("未选择")}</option>}
            {(item.choices || []).map(choice => <option key={choice} value={choice}>{choice}</option>)}
          </select>
          : <input id={id} type="text" spellCheck={false} maxLength={8192} disabled={Boolean(busy)} value={value} placeholder={item.default || ""}
            onChange={event => set(item.id, event.target.value)} />}
        </div>;
      })}
      {failed && model.error && <p role="alert" className="error-message">{model.error}</p>}
      <div className="plugin-settings-actions">
        <button type="submit" className="primary" disabled={Boolean(busy) || !dirty}>
          {busy === key ? <LoaderCircle size={15} className="spin" /> : null}{busy === key ? tr("正在保存…") : tr("保存")}
        </button>
      </div>
    </form>
  );
}

// DevMode is a draft plugin's development mode: later versions Claude
// submits that change nothing but code are installed without review.
function DevMode({ model, plugin }) {
  const tr = useTranslation();
  const { busy, change } = model;
  const dev = plugin.dev_mode;
  const when = dev.last_reload ? new Date(dev.last_reload).toLocaleString(activeInterfaceLanguage()) : "";
  return (
    <div className="plugin-banner" role="status">
      <RefreshCw size={17} />
      <div>
        <strong>{tr("开发模式")}</strong>
        <p>{dev.on
          ? tr("Agent 重新提交这个草稿时，只要权限、运行位置、设置项、页面可打开的网址和桌面应用都没变，新版本会自动安装并重载；有变化时仍要你审查。")
          : tr("默认关闭：Agent 提交的每个新版本都要你审查后才会安装。打开右侧开关后，只改了代码的新版本会自动安装并重载。")}</p>
        {dev.on && when && <p>{tr("上次自动重载：{0}（版本 {1}）", when, dev.last_version || "?")}</p>}
      </div>
      <label className={`plugin-enable ${dev.on ? "on" : ""}`}>
        <span className="plugin-switch small">
          <input role="switch" type="checkbox" checked={dev.on} disabled={Boolean(busy)} aria-label={tr("开发模式")}
            onChange={() => change({ plugin: plugin.name, dev_mode: !dev.on }, `dev:${plugin.name}`)} />
          <span aria-hidden="true" />
        </span>
      </label>
    </div>
  );
}

function Detail({ model, name, status, onConfirm, onPage }) {
  const tr = useTranslation();
  const { view, busy, change } = model;
  const [tab, setTab] = useState(() => view?.plugins?.find(item => item.name === name)?.needs_settings ? "settings" : "tools");
  const { installed, available } = pluginEntries(model);
  const entry = [...installed, ...available].find(item => item.name === name);
  if (!entry) return (
    <div className="plugin-empty">
      <Blocks size={28} />
      <strong>{tr("这个插件已不在清单中")}</strong>
      <p>{tr("它可能已被卸载，或插件文件夹已被移走。")}</p>
      <button type="button" onClick={() => onPage({ kind: "settings" })}>{tr("前往插件设置")}</button>
    </div>
  );
  if (entry.component) return <ClaudeComponentPage entry={entry} model={model} onConfirm={onConfirm} />;
  const info = entryInfo(entry, view);
  const plugin = entry.plugin, offer = entry.offer;
  const desktopSettings = status?.account_desktops_supported === false ? 0 : plugin?.contributes?.desktop_apps?.length || 0;
  const settingsCount = (plugin?.settings?.length || 0) + desktopSettings;
  const tools = plugin?.tools || [];
  const declared = (plugin || offer).permissions || [];
  const added = contributions(plugin || offer);
  // The open-source project and requirements the market says the plugin has.
  const listing = offer || entry.listing;
  const upstream = listing?.source;
  const runtimeLabel = listing?.runtime ? runtimeNames[listing.runtime] || listing.runtime : "";
  const platformList = listing?.platforms?.length ? listing.platforms.map(p => platformNames[p] || p).join(tr("、")) : "";
  const separator = view.directory.includes("\\") ? "\\" : "/";
  const installing = busy === `install:${name}`, removing = busy === `remove:${name}`, switching = busy === `switch:${name}`;
  const on = plugin?.enabled !== false;
  const remove = async () => {
    const bodyText = plugin?.default
      ? "插件会停止运行并移到 plugins-removed 中保留。后续更新 Cage 不会强制重新安装它；如需恢复，可随时在插件设置中一键装回。"
      : "插件会停止运行。它的文件夹不会被删除，而是移到数据目录的 plugins-removed 中保留。";
    if (!await onConfirm({ title: translate("卸载「{0}」？", info.title), body: bodyText, confirm: "卸载" })) return;
    // A plugin the market offers stays on its page, ready to install again.
    if (await change({ remove: name }, `remove:${name}`) && (entry.source === "local" || entry.source === "default")) onPage({ kind: "settings" });
  };
  const updateDefault = async () => {
    if (!await onConfirm({
      title: translate("更新默认插件「{0}」到 {1}？", info.title, plugin.default_update),
      body: translate("当前插件文件夹有本地修改。更新后，旧版本会移到数据目录的 plugins-removed 中保留。"),
      confirm: "更新",
    })) return;
    await change({ restore_default: name, replace: true }, `restore:${name}`);
  };
  return (
    <article className={`plugin-page ${plugin && !on ? "off" : ""}`}>
      {!plugin && <button type="button" className="plugin-breadcrumb" onClick={() => onPage({ kind: "market" })}><ArrowLeft size={14} />{tr("插件市场")}</button>}
      <header className="plugin-hero">
        <PluginIcon name={name} src={entry.icon} builtIn={entry.source === "builtin"} size={96} />
        <div className="plugin-hero-text">
          <div className="plugin-hero-name"><h2>{info.title}</h2><code>{name}</code></div>
          <div className="plugin-hero-meta">
            <span>{translate(sources[entry.source])}</span>
            {entry.listing ? <span className="plugin-byline">{tr("市场署名：{0}", marketByline(entry.listing))}</span>
              : offer?.source === "market" && <span className="plugin-byline">{marketByline(offer)}</span>}
            {info.version && <span>{tr("版本") + " "}{info.version}</span>}
            {!plugin && offer?.bytes > 0 && <span>{size(offer.bytes)}</span>}
            {plugin && <StateChip state={info.state} />}
            <PurposeTags item={plugin || offer} />
          </div>
          <p>{pluginText(plugin || offer, listing)}</p>
          <div className="plugin-hero-actions">
            {plugin && <label className={`plugin-enable ${on ? "on" : ""}`}>
              <span className="plugin-switch small">
                <input role="switch" type="checkbox" checked={on} disabled={Boolean(busy)} aria-label={tr("启用 {0}", (info.title))}
                  onChange={() => change({ plugin: name, on: !on }, `switch:${name}`)} />
                <span aria-hidden="true" />
              </span>
              {switching ? on ? tr("正在停用…") : tr("正在启用…") : on ? tr("已启用") : tr("已停用")}
            </label>}
            {!plugin && <button type="button" className="primary" disabled={Boolean(busy) || !offer.supported} onClick={() => installPlugin(model, entry, onConfirm)}>
              {installing ? <LoaderCircle size={15} className="spin" /> : <Download size={15} />}{!offer.supported ? unsupportedLabel(offer) : installing ? tr("正在安装…") : tr("安装")}
            </button>}
            {plugin && offer && <button type="button" className="primary" disabled={Boolean(busy) || !offer.supported} onClick={() => installPlugin(model, entry, onConfirm)}>
              {installing ? <LoaderCircle size={15} className="spin" /> : <Download size={15} />}{!offer.supported ? unsupportedLabel(offer) : installing ? tr("正在更新…") : entry.reinstall ? tr("重新安装") : tr("更新到 {0}", (offer.version))}
            </button>}
            {plugin && !offer && plugin.default_update && <button type="button" className="primary" disabled={Boolean(busy)} onClick={updateDefault}>
              {busy === `restore:${name}` ? <LoaderCircle size={15} className="spin" /> : <Download size={15} />}{busy === `restore:${name}` ? tr("正在更新…") : tr("更新到 {0}", plugin.default_update)}
            </button>}
            {plugin && !plugin.built_in && <button type="button" disabled={Boolean(busy)} onClick={remove}>
              {removing ? <LoaderCircle size={15} className="spin" /> : <Trash2 size={15} />}{removing ? tr("正在卸载…") : tr("卸载")}
            </button>}
            {plugin && !view.enabled && view.available && <button type="button" onClick={() => onPage({ kind: "settings" })}><Settings size={15} />{tr("开启主机工具")}</button>}
          </div>
        </div>
      </header>
      {plugin && !on && <div className="plugin-banner" role="status"><CircleAlert size={17} /><div>
        <strong>{plugin.built_in && name === "commands" ? tr("命令已停用") : plugin.built_in && name === "search" ? tr("搜索已停用") : tr("插件已停用")}</strong>
        <p>{plugin.built_in && name === "commands" ? tr("Agent 将不能在这台电脑上运行命令。打开上方开关即可恢复。")
          : plugin.built_in && name === "search" ? tr("Agent 会改用它自己的搜索方式，读共享项目会慢很多。打开上方开关即可恢复。")
          : tr("插件不会运行，Agent 也看不到它提供的工具。打开上方开关即可恢复。")}</p>
      </div></div>}
      {plugin?.extra_hosts > 0 && <div className="plugin-banner" role="status"><CircleAlert size={17} /><div>
        <strong>{tr("用户额外允许的网站：{0}", plugin.extra_hosts)}</strong>
        <p>{tr("这些网站不在插件声明范围内，是你在添加密钥或登录时逐个允许的。可在设置的「密钥」中查看和撤销。")}</p>
      </div></div>}
      {plugin && on && plugin.needs_settings && <div className="plugin-banner" role="status"><CircleAlert size={17} /><div>
        <strong>{tr("插件需要配置")}</strong>
        <p>{tr("请在「设置」中填写必填项，保存后插件会自动启动。")}</p>
      </div>{tab !== "settings" && <button type="button" onClick={() => setTab("settings")}>{tr("填写设置")}</button>}</div>}
      {plugin?.problem && !plugin.needs_settings && <div className="plugin-banner problem" role="alert"><TriangleAlert size={17} /><div>
        <strong>{plugin.missing_program ? tr("需要本机安装 {0}", plugin.missing_program) : tr("插件无法加载")}</strong>
        <p>{plugin.missing_program ? missingProgramGuide(plugin.missing_program) : localizeBackendMessage(plugin.problem, tr)}</p>
      </div></div>}
      {plugin?.proxy && on && <ProxyDetails proxy={plugin.proxy} />}
      {plugin?.dev_mode && <DevMode model={model} plugin={plugin} />}
      {(plugin || offer)?.kind === "host" && !declaresTools(plugin || offer) && <div className="plugin-banner" role="status"><CircleAlert size={17} /><div>
        <strong>{tr("没有声明工具")}</strong>
        <p>{tr("这个插件没有在清单里声明它的工具：装好第一次运行之前，无法核对它会提供哪些工具。声明了工具的插件，实际提供的工具和声明不一致时会被拒绝加载。")}</p>
      </div></div>}
      {offer?.problem && <div className="plugin-banner problem" role="status"><TriangleAlert size={17} /><div><strong>{plugin ? tr("暂时无法更新") : tr("暂时无法安装")}</strong><p>{offer.problem}</p></div></div>}
      <nav className="plugin-tabs" role="tablist" aria-label={tr("{0} 的内容", (info.title))}>
        <button type="button" role="tab" aria-selected={tab === "tools"} onClick={() => setTab("tools")}>{tr("工具")}<em>{tools.length}</em></button>
        <button type="button" role="tab" aria-selected={tab === "permissions"} onClick={() => setTab("permissions")}>{plugin ? tr("授权与权限") : tr("权限")}<em>{declared.length}</em></button>
        {settingsCount > 0 && (
          <button type="button" role="tab" aria-selected={tab === "settings"} onClick={() => setTab("settings")}>
            {tr("设置")}<em>{settingsCount}</em>
          </button>
        )}
        {added.length > 0 && <button type="button" role="tab" aria-selected={tab === "contributions"} onClick={() => setTab("contributions")}>{tr("功能")}<em>{added.length}</em></button>}
      </nav>
      <div className="plugin-page-body">
        <div className="plugin-page-main" role="tabpanel">
          {plugin?.settings?.length > 0 && (
            <PluginSettings key={plugin.name} model={model} plugin={plugin} onConfirm={onConfirm} hidden={tab !== "settings"} />
          )}
          {desktopSettings > 0 && (
            <PluginDesktopAppLaunchSettings key={`launch:${plugin.name}`} plugin={plugin} hidden={tab !== "settings"} />
          )}
          {tab === "settings" && settingsCount > 0 ? null
          : tab === "contributions" && added.length ? <>
            <p className="plugin-page-lead">{tr("除了提供给 Agent 的工具，插件还会在应用中添加这些内容。")}</p>
            <ul className="plugin-permission-list">
              {added.map(({ key, icon: Icon, title, text }) => <li key={key}><span><Icon size={17} /></span><div><strong>{title}</strong><p>{text}</p></div></li>)}
            </ul>
          </> : tab !== "permissions" ? tools.length ? <ul className="plugin-tool-list">
            {tools.map(tool => <li key={tool.name}>
              <span className="plugin-tool-icon"><Wrench size={15} /></span>
              <div><code>{tool.name}</code><p>{plugin?.built_in && builtInTools[plugin.name]?.includes(tool.name) && toolNotes[tool.name] ? tr(toolNotes[tool.name])
                : tool.for_role ? tr("供 Cage 的项目搜索调用，不直接提供给 Agent")
                : toolNotes[tool.name] && !plugin ? tr(toolNotes[tool.name]) : tool.description || tr("没有说明")}</p></div>
            </li>)}
          </ul> : <div className="plugin-empty compact">
            <Wrench size={22} />
            <p>{!plugin ? tr("安装并运行后，这里会列出插件提供给 Agent 的工具。") : plugin.needs_settings ? tr("填写必填设置后，这里会列出插件提供的工具。") : plugin.problem ? tr("插件无法加载，没有可用的工具。") : !on ? tr("启用插件后，这里会列出它提供的工具。") : !view.enabled ? tr("开启主机工具后，这里会列出插件提供的工具。") : tr("插件运行后，这里会列出它提供的工具。")}</p>
          </div> : <>
            {plugin && <Grants model={model} plugin={plugin} onConfirm={onConfirm} />}
            <p className="plugin-page-lead">{tr("权限由插件自行声明，供你在安装前判断。")}</p>
            {declared.length ? <ul className="plugin-permission-list">
              {declared.map(key => {
                const known = permissions[key] || { title: key, text: "插件声明的其他权限。", icon: ShieldCheck };
                const Icon = known.icon;
                return <li key={key}><span><Icon size={17} /></span><div><strong>{tr(known.title)}</strong><p>{tr(known.text)}</p></div></li>;
              })}
            </ul> : <div className="plugin-empty compact"><ShieldCheck size={22} /><p>{tr("这个插件没有声明需要任何权限。")}</p></div>}
          </>}
        </div>
        <aside className="plugin-page-aside" aria-label={tr("插件信息")}>
          <h3>{tr("信息")}</h3>
          <dl>
            <div><dt>{tr("标识符")}</dt><dd><code>{name}</code></dd></div>
            {info.version && <div><dt>{tr("版本")}</dt><dd>{info.version}</dd></div>}
            <div><dt>{tr("来源")}</dt><dd>{translate(sources[entry.source])}</dd></div>
            {(plugin || offer).kind && <div><dt>{tr("运行位置")}</dt><dd>{plugin?.proxy ? tr("这台电脑上已在运行的服务") : (plugin || offer).kind === "guest" ? (isRemoteClient() ? tr("远程 Cage 环境") : tr("Cage 环境")) : (isRemoteClient() ? tr("远程主机") : tr("这台电脑"))}</dd></div>}
            {runtimeLabel && <div><dt>{tr("运行环境")}</dt><dd>{runtimeLabel}</dd></div>}
            {platformList && <div><dt>{tr("支持系统")}</dt><dd>{platformList}</dd></div>}
            <div><dt>{tr("状态")}</dt><dd>{plugin ? tr(info.state.label) : offer.supported ? tr("未安装") : unsupportedLabel(offer)}</dd></div>
            {!plugin && offer?.bytes > 0 && <div><dt>{tr("大小")}</dt><dd>{size(offer.bytes)}</dd></div>}
          </dl>
          {upstream && <>
            <h3>{tr("上游项目")}</h3>
            <dl>
              <div><dt>{tr("项目")}</dt><dd>{upstream.project}</dd></div>
              {upstream.version && <div><dt>{tr("版本")}</dt><dd>{upstream.version}</dd></div>}
              {upstream.license && <div><dt>{tr("许可证")}</dt><dd>{upstream.license}</dd></div>}
            </dl>
            {/* Shown as text to copy: the app opens no address a list names. */}
            {upstream.url && <CopyField value={upstream.url} label={tr("复制项目地址")} />}
          </>}
          {plugin && !plugin.built_in && <>
            <h3>{tr("位置")}</h3>
            <CopyField value={`${view.directory}${separator}${name}`} label={tr("复制插件位置")} />
          </>}
        </aside>
      </div>
    </article>
  );
}

function SettingsPage({ model, status, onConfirm }) {
  const tr = useTranslation();
  const { view, busy, change, syncStatus, bridgeStatus, triggerSync, toggleBridge } = model;
  const remote = isRemoteClient();
  const hostName = getClientContext().name || tr("远程主机");
  const waiting = view.enabled && !view.running;
  const toggle = async () => {
    if (!view.enabled && !await onConfirm({
      title: remote ? translate("允许远程主机「{0}」上的 Agent 使用插件？", hostName) : "允许 Agent 使用这台电脑？",
      body: remote
        ? translate("开启后，远程环境内的 Agent 可以通过插件在远程主机「{0}」上执行命令或调用工具。每次需要审批时，确认窗口会弹在你面前的这台电脑上，并明确标出远程主机名称。", hostName)
        : "开启后，环境内的 Agent 可以通过插件在这台电脑上操作，例如在已打开的项目文件夹中运行命令。命令以你的系统账户权限运行，不受环境的隔离保护。每次操作前，系统会弹出确认窗口，由你决定是否允许。",
      confirm: "开启",
    })) return;
    await change({ enabled: !view.enabled }, "toggle");
  };
  const state = !view.available ? { tone: "problem", label: "此环境不支持" } : view.running ? { tone: "online", label: "已开启，插件正在运行" }
    : waiting ? { tone: "waiting", label: status?.ready ? "已开启，正在启动插件" : "已开启，环境启动后生效" } : { tone: "", label: "未开启" };
  const syncLabel = !syncStatus ? tr("等待同步")
    : syncStatus.state === "syncing" ? tr("正在从本机同步…")
    : syncStatus.state === "locked" ? tr("等待远程解锁后自动同步")
    : syncStatus.state === "error" ? tr("同步失败")
    : syncStatus.synced?.length ? tr("已同步 {0} 个插件", syncStatus.synced.length)
    : tr("已与本机兼容插件保持一致");
  const onToggleBridge = async (item) => {
    const next = !item.shared;
    if (next && !await onConfirm({
      title: translate("向远程主机「{0}」临时共享本机插件「{1}」？", hostName, item.display_name || item.name),
      body: translate("开启后，远程主机「{0}」环境内的 Agent 可通过加密隧道调用你这台电脑上的「{1}」。调用时会先在本机弹出确认窗口并在本机执行，断开远程连接后自动收回。", hostName, item.display_name || item.name),
      confirm: "共享",
    })) return;
    await toggleBridge(item.name, next);
  };
  return (
    <div className="plugin-settings">
      <section className={`plugin-card plugin-master ${view.enabled ? "on" : ""}`}>
        <div className="plugin-master-row">
          <span className="plugin-master-icon"><Blocks size={24} /></span>
          <div>
            <h2>{remote ? tr("允许远程主机「{0}」的 Agent 使用插件", hostName) : tr("允许 Agent 使用这台电脑")}</h2>
            <p>{remote ? tr("插件通过 MCP 把远程主机与环境内的能力提供给远程环境中的 Agent，审批窗口会回流到你本机桌面。") : tr("插件通过 MCP 把这台电脑的能力提供给环境内已接入的 Agent。")}</p>
          </div>
          {view.available && <label className="plugin-switch">
            <input role="switch" type="checkbox" aria-label={remote ? tr("允许远程主机使用插件") : tr("允许 Agent 使用这台电脑")} checked={view.enabled} disabled={Boolean(busy)} onChange={toggle} />
            <span aria-hidden="true" />
          </label>}
        </div>
        <div className="plugin-master-footer">
          <StateChip state={state} />
          {view.enabled && <button type="button" disabled={Boolean(busy) || !status?.ready} onClick={() => change({ reload: true }, "reload")}>
            <RefreshCw size={15} className={busy === "reload" ? "spin" : undefined} />{tr("重新加载插件")}
          </button>}
        </div>
      </section>
      <ul className="plugin-facts">
        <li><ShieldCheck size={18} /><div><strong>{tr("每次操作都先征求同意")}</strong><p>{remote ? tr("需要确认时会在你本机弹出原生确认框并标明远程主机名称，可选择允许一次或始终允许。") : tr("需要确认时会在这台电脑上弹出确认框，列出要做的操作和需要的能力，可以拒绝、允许一次或始终允许（所有项目通用，可在设置里撤销）。被直接拒绝的操作不会弹窗；少数敏感操作每次都要确认。")}</p></div></li>
        <li><TriangleAlert size={18} /><div><strong>{tr("不受环境隔离保护")}</strong><p>{tr("插件以你的系统账户权限运行。只安装你信任的插件。")}</p></div></li>
        <li><CircleAlert size={18} /><div><strong>{tr("试验功能")}</strong><p>{tr("此功能仍在试验阶段，默认关闭。")}</p></div></li>
      </ul>
      {remote && syncStatus && syncStatus.state !== "unsupported" && (
        <section className="plugin-card">
          <div className="plugin-card-head-row">
            <div>
              <h3>{tr("从本机自动同步")}</h3>
              <p className="plugin-card-lead">{tr("连接远程主机后会自动把本机兼容的插件同步过去（单向增量，不删除远程已有插件，不同步授权和密钥）。")}</p>
            </div>
            <button type="button" disabled={Boolean(busy) || syncStatus.state === "syncing"} onClick={triggerSync}>
              <RefreshCw size={14} className={busy === "sync" || syncStatus.state === "syncing" ? "spin" : undefined} />{tr("立即同步")}
            </button>
          </div>
          <div className="plugin-sync-summary">
            <StateChip state={{ tone: syncStatus.state === "error" ? "problem" : syncStatus.state === "syncing" || syncStatus.state === "locked" ? "waiting" : "online", label: syncLabel }} />
          </div>
          {syncStatus.error && <p className="error-message">{syncStatus.error}</p>}
          {syncStatus.skipped?.length > 0 && (
            <ul className="plugin-sync-notes">
              {syncStatus.skipped.map(item => <li key={item.name}><code>{item.name}</code><span>{item.reason}</span></li>)}
            </ul>
          )}
          {syncStatus.failed?.length > 0 && (
            <ul className="plugin-sync-notes problem">
              {syncStatus.failed.map(item => <li key={item.name}><code>{item.name}</code><span>{item.reason}</span></li>)}
            </ul>
          )}
        </section>
      )}
      {remote && bridgeStatus?.supported && (
        <section className="plugin-card">
          <h3>{tr("共享本机插件给当前远程")}</h3>
          <p className="plugin-card-lead">{tr("把本机桌面插件（如 Blender、桌面控制）通过加密隧道临时提供给远程 Agent。调用时会在你本机弹窗审批并在本机执行，断开连接自动收回。")}</p>
          {bridgeStatus.error && <p className="error-message">{bridgeStatus.error}</p>}
          {bridgeStatus.plugins?.length ? (
            <ul className="plugin-bridge-list">
              {bridgeStatus.plugins.map(item => (
                <li key={item.name} className="plugin-bridge-row">
                  <div>
                    <div className="plugin-bridge-title">
                      <strong>{item.display_name || item.name}</strong>
                      <code>{item.name}</code>
                      {item.shared && item.running && <StateChip state={{ tone: "online", label: tr("已共享") }} />}
                    </div>
                    <p>{item.description || tr("本机插件")}</p>
                    {item.problem && <p className="error-message">{item.problem}</p>}
                    {item.skipped?.length > 0 && <p className="plugin-bridge-note">{tr("跳过冲突工具：{0}", item.skipped.map(s => s.name).join("、"))}</p>}
                  </div>
                  <label className="plugin-switch small">
                    <input role="switch" type="checkbox" checked={Boolean(item.shared)} disabled={Boolean(busy) || !view.enabled}
                      aria-label={tr("共享本机插件 {0}", item.display_name || item.name)}
                      onChange={() => onToggleBridge(item)} />
                    <span aria-hidden="true" />
                  </label>
                </li>
              ))}
            </ul>
          ) : (
            <div className="plugin-empty compact"><Blocks size={22} /><p>{tr("本机还没有可反向共享的桌面/本机插件。")}</p></div>
          )}
        </section>
      )}
      {view.problems?.length > 0 && <div className="plugin-banner problem" role="alert"><TriangleAlert size={17} /><div><strong>{tr("部分插件未能加载")}</strong>{view.problems.map(problem => <p key={problem}>{problem}</p>)}</div></div>}
      <section className="plugin-card">
        <h3>{tr("可操作的文件夹")}</h3>
        <p className="plugin-card-lead">{remote ? tr("远程命令插件只能在远程主机这些已打开的项目文件夹中运行。") : tr("命令插件只能在这些已打开的项目文件夹中运行。")}</p>
        {view.folders.length ? <ul className="plugin-folder-list">
          {view.folders.map(folder => <li key={folder}><Folder size={16} /><code>{folder}</code></li>)}
        </ul> : <div className="plugin-empty compact"><FolderOpen size={22} /><p>{tr("还没有打开项目。打开项目后，它的文件夹会出现在这里。")}</p></div>}
      </section>
      {view.dismissed_defaults?.length > 0 && (
        <section className="plugin-card">
          <h3>{tr("已卸载的默认插件")}</h3>
          <p className="plugin-card-lead">{tr("这些随应用附带的默认插件已被你卸载，更新 Cage 时不会强制装回。需要时可随时恢复安装。")}</p>
          <ul className="plugin-bridge-list">
            {view.dismissed_defaults.map(item => {
              const restoring = busy === `restore:${item.name}`;
              return (
                <li key={item.name} className="plugin-bridge-row">
                  <div>
                    <div className="plugin-bridge-title">
                      <strong>{pluginTitle(item)}</strong>
                      <code>{item.name}</code>
                      {item.version && <small>{item.version}</small>}
                    </div>
                    <p>{pluginText(item)}</p>
                  </div>
                  <button type="button" disabled={Boolean(busy) || !item.supported}
                    onClick={() => change({ restore_default: item.name }, `restore:${item.name}`)}>
                    {restoring ? <LoaderCircle size={14} className="spin" /> : <RotateCcw size={14} />}
                    {restoring ? tr("正在恢复…") : tr("恢复安装")}
                  </button>
                </li>
              );
            })}
          </ul>
        </section>
      )}
      <section className="plugin-card">
        <h3>{tr("手动安装插件")}</h3>
        <p className="plugin-card-lead">{tr("把插件文件夹放进下面的位置，然后点击“重新加载插件”。每个插件是一个带有 plugin.json 的文件夹。")}</p>
        <CopyField value={view.directory} label={tr("复制插件文件夹路径")} />
      </section>
    </div>
  );
}

const fileStatusNames = { added: "新增", removed: "已删除", changed: "已修改" };
const surfaceNames = { settings: "设置项", openUrls: "页面可打开的网址", desktopApps: "桌面应用", roles: "插件角色", conversations: "Agent 会话", cliApps: "CLI", proxy: "转接的服务", platform: "密钥" };

// DraftFileBody shows a draft's file: as a line diff against the installed
// version when that differs, whole otherwise or when either is too long.
function DraftFileBody({ data }) {
  const tr = useTranslation();
  const diff = useMemo(() => data.installed_exists && data.changed && data.installed_content !== undefined
    ? lineDiff(data.installed_content || "", data.compare_content || data.content || "") : null, [data]);
  if (!diff) return <pre className="plugin-draft-code"><code>{data.content}</code></pre>;
  if (diff.tooLarge) return <>
    <p className="plugin-draft-preview-note">{tr("文件超过 4000 行，显示整个文件，不逐行比较。")}</p>
    <pre className="plugin-draft-code"><code>{data.content}</code></pre>
  </>;
  return <pre className="plugin-draft-code plugin-draft-diff"><code>{diff.rows.map((row, index) => (
    <span key={index} className={`diff-${row.type}`}>{row.type === "add" ? "+ " : row.type === "del" ? "- " : "  "}{row.text}{"\n"}</span>
  ))}</code></pre>;
}

function DraftCard({ draft, model, onConfirm, onPage }) {
  const tr = useTranslation();
  const { busy, readDraftFile, installDraft, discardDraft } = model;
  const [kind, setKind] = useState(draft.recommended_kind === "host" ? "host" : "guest");
  const [selectedFile, setSelectedFile] = useState("");
  const [fileState, setFileState] = useState({ loading: false, data: null, error: "" });
  const installing = busy === `draft-install:${draft.id}`;
  const discarding = busy === `draft-discard:${draft.id}`;
  const title = draft.display_name || pluginTitle({ name: draft.name });
  const added = contributions(draft);
  const declared = draft.permissions || [];

  const openFile = async (relPath) => {
    if (selectedFile === relPath && fileState.data) {
      setSelectedFile("");
      return;
    }
    setSelectedFile(relPath);
    setFileState({ loading: true, data: null, error: "" });
    try {
      const data = await readDraftFile(draft.id, relPath);
      setFileState({ loading: false, data, error: "" });
    } catch (e) {
      setFileState({ loading: false, data: null, error: e.message });
    }
  };

  const grant = grantOutcome(draft, kind), kept = settingsOutcome(draft, kind);
  const changed = permissionChange(draft, kind);
  const onInstall = async () => {
    const overwriteNote = draft.existing_failed
      ? translate("已安装的版本没能加载，这个版本会直接替换它，旧版本移到 plugins-removed 中保留。")
      : draft.exists ? translate("同名插件已安装，旧版本会移到 plugins-removed 中保留。") : "";
    const grantNote = grant === "kept" ? translate("权限和运行位置都没变，原有的「始终允许」会保留。")
      : grant === "revoked" ? translate("权限或运行位置有变化，原有的「始终允许」会撤销，之后重新询问。") : "";
    const settingsNote = kept === "kept" ? translate("设置项没变，你填写的设置会保留。")
      : kept === "cleared" ? translate("设置项或运行位置有变化，你填写的设置（含密钥）会清空，需要重新填写。") : "";
    const runNote = kind === "host"
      ? translate("你将以「主机插件」身份在这台电脑上运行它，调用前会逐次弹窗询问。请先展开并确认源码可信。")
      : translate("插件将在 Cage 环境内以普通用户身份运行。");
    const devNote = kind === "guest"
      ? translate("开发模式默认关闭，可在插件页开启：开启后，Agent 重新提交这个草稿时，只要权限、运行位置、设置项、页面可打开的网址和桌面应用都没变，就会自动安装并重载，不再逐版审查；有变化时仍要你审查。")
      : translate("在这台电脑上运行的插件，每个新版本都要你审查后才会安装。");
    const confirmed = await onConfirm({
      title: draft.existing_failed ? translate("替换装载失败的「{0}」？", title) : draft.exists ? translate("覆盖安装草稿「{0}」？", title) : translate("安装自定义插件「{0}」？", title),
      body: [runNote, overwriteNote, grantNote, settingsNote, devNote].filter(Boolean).join(" "),
      confirm: draft.exists ? "覆盖并重载" : "安装并重载",
      danger: kind === "host" || draft.existing_source === "default",
    });
    if (!confirmed) return;
    const ok = await installDraft({
      id: draft.id,
      kind,
      digest: draft.digest || "",
      replace: Boolean(draft.exists),
      confirm_overwrite: Boolean(draft.exists),
    });
    if (ok) onPage({ kind: "plugin", name: draft.name });
  };

  const onDiscard = async () => {
    if (!await onConfirm({
      title: translate("丢弃草稿「{0}」？", title),
      body: translate("只会移除待审核提交快照，不会删除环境内工作区的草稿源码。"),
      confirm: "丢弃",
    })) return;
    await discardDraft(draft.id);
  };

  return (
    <article className="plugin-card plugin-draft-card">
      <div className="plugin-draft-head">
        <div>
          <div className="plugin-hero-name">
            <h3>{title}</h3>
            <code>{draft.name}</code>
            {draft.version && <small>v{draft.version}</small>}
            {draft.exists && <span className={`plugin-state ${draft.existing_failed ? "problem" : "waiting"}`}><i />{draft.existing_failed ? tr("替换装载失败的版本") : draft.existing_version ? tr("将更新 {0}", draft.existing_version) : tr("同名已安装")}</span>}
          </div>
          <p className="plugin-card-lead">{draft.description}</p>
          {draft.summary && <p className="plugin-draft-summary">{tr("提交说明：{0}", draft.summary)}</p>}
        </div>
        <div className="plugin-draft-actions">
          <button type="button" className="primary" disabled={Boolean(busy) || draft.protected || !draft.digest} onClick={onInstall}>
            {installing ? <LoaderCircle size={14} className="spin" /> : <Download size={14} />}
            {installing ? tr("正在安装…") : draft.exists ? tr("覆盖并重载") : tr("安装并重载")}
          </button>
          <button type="button" disabled={Boolean(busy)} onClick={onDiscard}>
            {discarding ? <LoaderCircle size={14} className="spin" /> : <Trash2 size={14} />}
            {discarding ? tr("正在丢弃…") : tr("丢弃")}
          </button>
        </div>
      </div>

      {draft.protected && (
        <div className="plugin-banner problem" role="alert">
          <TriangleAlert size={16} />
          <div><strong>{tr("无法覆盖内置核心插件")}</strong><p>{tr("标识符与内置插件冲突，请让 Agent 更改名称后重新提交。")}</p></div>
        </div>
      )}

      {draft.existing_failed && (
        <div className="plugin-banner problem" role="status">
          <TriangleAlert size={16} />
          <div><strong>{tr("已安装的版本没能加载")}</strong><p>{draft.existing_problem ? localizeBackendMessage(draft.existing_problem, tr) : tr("插件无法加载")}</p><p>{tr("安装这个版本会直接替换它，不需要先卸载。")}</p></div>
        </div>
      )}

      {changed.any && (
        <div className="plugin-banner problem" role="alert">
          <ShieldCheck size={16} />
          <div>
            <strong>{tr("权限有变化")}</strong>
            {changed.added.length > 0 && <p>{tr("新增：{0}", permissionText(changed.added))}</p>}
            {changed.removed.length > 0 && <p>{tr("移除：{0}", permissionText(changed.removed))}</p>}
            {changed.moved && <p>{tr("运行位置从「{0}」改为「{1}」", draft.changes.previous_kind === "host" ? tr("这台电脑（主机）") : tr("Cage 环境"), kind === "host" ? tr("这台电脑（主机）") : tr("Cage 环境"))}</p>}
            {changed.surface.length > 0 && <p>{tr("其他变化：{0}", changed.surface.map(item => tr(surfaceNames[item] || item)).join(tr("、")))}</p>}
          </div>
        </div>
      )}

      {draft.warnings?.length > 0 && (
        <div className="plugin-banner" role="status">
          <CircleAlert size={16} />
          <div><strong>{tr("校验提示")}</strong>{draft.warnings.map(item => <p key={item}>{item}</p>)}</div>
        </div>
      )}

      <div className="plugin-draft-meta">
        <div>
          <span className="plugin-draft-label">{tr("运行位置")}</span>
          <div className="plugin-segmented" role="radiogroup" aria-label={tr("选择运行位置")}>
            <button type="button" role="radio" aria-checked={kind === "guest"} disabled={Boolean(busy)} onClick={() => setKind("guest")}>
              {tr("Cage 环境内（推荐）")}
            </button>
            <button type="button" role="radio" aria-checked={kind === "host"} disabled={Boolean(busy) || !draft.declared}
              title={draft.declared ? undefined : tr("在这台电脑上运行的插件必须在清单里声明它的工具")} onClick={() => setKind("host")}>
              {tr("这台电脑（主机）")}
            </button>
          </div>
          {!draft.declared && <small className="plugin-draft-hint">{tr("这个草稿没有声明工具，只能在 Cage 环境内运行。")}</small>}
        </div>
        <div>
          <span className="plugin-draft-label">{tr("声明权限")}</span>
          <span>{permissionText(declared)}</span>
        </div>
        {draft.tools?.length > 0 && (
          <div>
            <span className="plugin-draft-label">{tr("MCP 工具")}</span>
            <span className="plugin-draft-chips">{draft.tools.map(t => <code key={t.name}>{t.name}</code>)}</span>
          </div>
        )}
        {added.length > 0 && (
          <div>
            <span className="plugin-draft-label">{tr("界面扩展")}</span>
            <span>{added.map(a => a.title).join(tr("、"))}</span>
          </div>
        )}
      </div>

      {kind === "host" && (
        <div className="plugin-banner problem" role="status">
          <TriangleAlert size={16} />
          <div>
            <strong>{tr("主机插件风险提示")}</strong>
            <p>{tr("主机插件以你的系统账户在这台电脑上运行，不受环境隔离保护。请仔细检查下方所有文件后再安装；安装后默认逐次弹窗确认。它每个新版本都要你审查，第一次运行时实际提供的工具必须和清单里声明的一致。")}</p>
          </div>
        </div>
      )}

      {draft.changes && (
        <div className="plugin-draft-files">
          <span className="plugin-draft-label">{tr("与已安装版本 {0} 的差异", draft.changes.previous_version || "?")}</span>
          {draft.changes.files.length ? <div className="plugin-draft-file-list">
            {draft.changes.files.map(file => (
              <button key={file.path} type="button" className={`plugin-draft-file-chip ${selectedFile === file.path ? "active" : ""}`}
                disabled={file.status === "removed"} onClick={() => openFile(file.path)}>
                <FileCode2 size={13} /><code>{file.path}</code><small>{tr(fileStatusNames[file.status])}</small>
              </button>
            ))}
          </div> : <p className="plugin-draft-preview-note">{tr("文件与已安装版本完全一致。")}</p>}
          {(draft.changes.tools_added.length + draft.changes.tools_removed.length + draft.changes.tools_changed.length) > 0 && (
            <p className="plugin-draft-preview-note">{tr("声明的工具：新增 {0}；移除 {1}；修改 {2}",
              draft.changes.tools_added.join(", ") || tr("无"), draft.changes.tools_removed.join(", ") || tr("无"), draft.changes.tools_changed.join(", ") || tr("无"))}</p>
          )}
        </div>
      )}

      <div className="plugin-draft-files">
        <span className="plugin-draft-label">{tr("包含文件（点击查看源码）")}</span>
        <div className="plugin-draft-file-list">
          {(draft.files || []).map(file => (
            <button key={file.path} type="button" className={`plugin-draft-file-chip ${selectedFile === file.path ? "active" : ""}`}
              onClick={() => openFile(file.path)}>
              <FileCode2 size={13} /><code>{file.path}</code><small>{size(file.size) || `${file.size} B`}</small>
            </button>
          ))}
        </div>
        {selectedFile && (
          <div className="plugin-draft-preview">
            <div className="plugin-draft-preview-head">
              <code>{selectedFile}</code>
              {fileState.data?.installed_exists && (
                <span className={`plugin-state ${fileState.data.changed ? "waiting" : "online"}`}>
                  <i />{fileState.data.changed ? tr("与已安装版本不同") : tr("与已安装版本一致")}
                </span>
              )}
            </div>
            {fileState.loading ? <p className="plugin-draft-preview-note">{tr("正在读取文件…")}</p>
              : fileState.error ? <p className="error-message">{fileState.error}</p>
              : !fileState.data?.text ? <p className="plugin-draft-preview-note">{tr("二进制文件，暂不支持文本预览。")}</p>
              : <DraftFileBody data={fileState.data} />}
          </div>
        )}
      </div>
    </article>
  );
}

function DraftsPage({ model, status, onConfirm, onPage }) {
  const tr = useTranslation();
  const { drafts, loadDrafts, busy } = model;
  const items = drafts?.items || [];
  return (
    <div className="plugin-market">
      <header className="plugin-market-head">
        <div>
          <h2>{tr("待审核草稿")}</h2>
          <p>{tr("环境内的 Agent 可以通过「插件工坊」编写、校验并提交自定义 MCP 工具与侧栏页面。所有草稿必须经你审查源码与权限并点击安装后才会生效。")}</p>
        </div>
        <div className="plugin-market-tools">
          <button type="button" disabled={Boolean(busy) || drafts?.loading} onClick={() => loadDrafts()}>
            <RefreshCw size={15} className={drafts?.loading ? "spin" : undefined} />{tr("刷新")}
          </button>
        </div>
      </header>
      {drafts?.error && <div className="plugin-banner problem" role="alert"><TriangleAlert size={17} /><div><strong>{tr("无法读取草稿")}</strong><p>{drafts.error}</p></div></div>}
      {!status?.ready && !drafts?.ready ? (
        <div className="plugin-empty">
          <FileCode2 size={28} />
          <strong>{tr("等待环境启动")}</strong>
          <p>{tr("环境启动后，Agent 提交的自定义插件草稿会显示在这里。")}</p>
        </div>
      ) : items.length === 0 ? (
        <div className="plugin-empty">
          <FileCode2 size={28} />
          <strong>{tr("暂无待审核草稿")}</strong>
          <p>{tr("直接告诉环境里的 Agent 你需要什么能力或侧栏页面，它会使用默认的「插件工坊」生成代码、自动测试并提交到这里供你一键安装。")}</p>
        </div>
      ) : (
        <div className="plugin-draft-list">
          {items.map(draft => <DraftCard key={draft.id} draft={draft} model={model} onConfirm={onConfirm} onPage={onPage} />)}
        </div>
      )}
    </div>
  );
}

// HostPluginsPanel shows, in the workspace, what the plugin sidebar chose.
export function HostPluginsPanel({ model, page, status, onConfirm, onPage }) {
  const tr = useTranslation();
  const { view, error } = model;
  if (!view) return <div className="plugin-panel">{error ? <p role="alert" className="error-message">{tr(error)}</p> : <p role="status" className="plugin-loading"><LoaderCircle size={16} className="spin" />{tr("正在读取插件…")}</p>}</div>;
  return (
    <div className="plugin-panel">
      {error && <p role="alert" className="plugin-banner problem"><TriangleAlert size={17} /><span>{localizeBackendMessage(error, tr)}</span></p>}
      {page.kind === "plugin" ? <Detail key={page.name} model={model} name={page.name} status={status} onConfirm={onConfirm} onPage={onPage} />
        : page.kind === "market" ? <Market model={model} onConfirm={onConfirm} onPage={onPage} />
        : page.kind === "drafts" ? <DraftsPage model={model} status={status} onConfirm={onConfirm} onPage={onPage} />
        : <SettingsPage model={model} status={status} onConfirm={onConfirm} />}
    </div>
  );
}
