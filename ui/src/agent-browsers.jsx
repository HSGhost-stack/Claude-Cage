import React, { useCallback, useLayoutEffect, useRef, useState } from "react";
import { ChevronDown, Globe2, Plus } from "lucide-react";
import { api, nativeAvailable } from "./api";
import { Modal } from "./modal";
import { DesktopPane } from "./account-desktops";
import { accountTitle, desktopAccountRows } from "./app-accounts-state.mjs";
import { BrowserFavorites } from "./browser-favorites";
import { BrowserUploads } from "./browser-uploads";
import { useTranslation } from "./interface-language.mjs";
import "./agent-browsers.css";

const path = (app, account) => "/agent-browsers/" + encodeURIComponent(app) + "/" + encodeURIComponent(account);
const engineName = engine => ({ chromium: "Chromium", firefox: "Firefox", chrome: "Chrome" })[engine] || "Chromium";
const shared = { app: "shared", account_id: "default" };

export function useAgentBrowsers({ visit, settings, setSettings, accounts, desktops, status, notify, onShow, onHide, confirm }) {
  const tr = useTranslation();
  const [view, setView] = useState({});
  const { active, picker, pending, error } = view.visit === visit ? view : {};
  const current = useRef(null);
  const control = useRef(null);
  // A return to the same directory is a new visit. Abort outstanding I/O
  // and retire its lock before any actions in the new visit can run.
  useLayoutEffect(() => {
    const controller = new AbortController();
    current.current = { visit, signal: controller.signal, busy: false };
    return () => {
      current.current = null;
      control.current = null;
      controller.abort();
    };
  }, [visit]);
  const update = patch => {
    if (current.current?.visit !== visit) return;
    setView(old => ({ ...(old.visit === visit ? old : { visit }), ...patch }));
  };
  const setControl = useCallback((id, value) => {
    if (current.current?.visit === visit) control.current = value;
  }, [visit]);
  const stopped = useCallback(() => {
    if (current.current?.visit !== visit) return;
    setView(old => old.visit === visit && old.active === active ? { ...old, active: null } : old);
  }, [visit, active]);
  const report = (message, tone) => {
    if (current.current?.visit === visit) notify(message, tone);
  };
  // Bootstrap loads /settings before the first status. A different
  // controller (including a reconnect) needs its own confirmed default.
  const source = React.useMemo(() => ({ scope: visit.scope }), [visit.scope, visit.disconnected]);
  const [loaded, setLoaded] = useState(null);
  const initialized = Boolean(settings && status);
  const loading = loaded && loaded !== source;
  useLayoutEffect(() => {
    if (!initialized || visit.disconnected || loaded === source) return;
    if (!loaded) { setLoaded(source); return; }
    const controller = new AbortController();
    const { signal } = controller;
    let retry;
    const read = async () => {
      try {
        const config = await api("/settings", undefined, "GET", {}, { signal });
        if (signal.aborted) return;
        setSettings(old => signal.aborted ? old : { ...old, browser_engine: config.browser_engine });
        setLoaded(source);
      } catch (e) {
        if (signal.aborted) return;
        report(e.message, "error");
        retry = setTimeout(read, 3000);
      }
    };
    void read();
    return () => { controller.abort(); clearTimeout(retry); };
  }, [source, initialized, loaded, visit]);
  const engine = settings?.browser_engine || "chromium";
  const [availability, setAvailability] = useState(null);
  const independent = Boolean(status?.account_desktops_supported);
  const checkEngines = useCallback(() => {
    const operation = current.current;
    if (!operation || operation.visit !== visit || !independent || !visit.ready || visit.disconnected || operation.checking) return;
    const { signal } = operation;
    const read = path => api(path, undefined, "GET", {}, { signal });
    const record = patch => {
      if (!signal.aborted) setAvailability(old => old?.visit === visit ? { ...old, ...patch } : old);
    };
    // Version lookup runs guest commands. Only probe on explicit picker/settings
    // visits, and never make Chromium or Chrome wait for the Firefox result.
    operation.checking = true;
    setAvailability({ visit, firefox: "checking", chrome: false });
    const chrome = read("/browser/preferences")
      .then(value => record({ chrome: value?.chrome_available === true }))
      .catch(() => record({ chrome: false }));
    const firefox = read("/environment/versions").then(value => {
      // Account windows launch /usr/bin/firefox-esr, not the sidebar app.
      const version = value?.tools?.firefox?.current;
      const unknown = !value?.vm_running || value.error || typeof version !== "string";
      record({ firefox: unknown ? "unknown" : version.trim() ? "ready" : "missing" });
    }).catch(() => record({ firefox: "unknown" }));
    Promise.all([chrome, firefox]).finally(() => { operation.checking = false; });
  }, [visit, independent]);
  const checked = availability?.visit === visit ? availability : null;
  const chrome = checked?.chrome === true;
  const firefox = checked?.firefox;
  const available = value => value === "chromium" ||
    (independent && (value === "firefox" ? firefox === "ready" : value === "chrome" && chrome));
  const owner = accounts.apps?.find(app => app.app === active?.app);
  const account = owner?.accounts?.find(item => item.id === active?.account_id);
  const title = active?.app === "shared" && active.account_id === "default" ? tr("共享浏览器")
    : [owner?.title || active?.app, accountTitle(account)].filter(Boolean).join(" · ");
  const choose = () => {
    if (current.current?.visit !== visit || current.current.busy || visit.disconnected || loading) return;
    update({ error: "", picker: engine });
    checkEngines();
    void accounts.load();
  };
  const run = async action => {
    const operation = current.current;
    if (operation?.visit !== visit || operation.busy || visit.disconnected || loading) return;
    operation.busy = true;
    update({ pending: true, error: "" });
    try {
      return await action(operation.signal);
    } catch (e) {
      if (operation.signal.aborted) return;
      if (picker) update({ error: e.message });
      else report(e.message, "error");
    } finally {
      operation.busy = false;
      if (!operation.signal.aborted) update({ pending: false });
    }
  };
  const save = async (next, signal) => {
    if (next === engine) return;
    const value = await api("/browser/engine", { engine: next }, undefined, {}, { signal });
    if (signal.aborted) return;
    if (value?.engine !== next) throw new Error(tr("更新环境组件"));
    setSettings(old => signal.aborted ? old : { ...old, browser_engine: next });
    report(tr("默认浏览器已切换到 {0}", engineName(next)));
  };
  const canOpen = visit.running && visit.ready && !status?.job?.running;
  const open = (app, id, next = engine, url = "") => canOpen && run(async signal => {
    // A new tab in an existing window keeps that window's engine, even
    // after the user saved another default in the picker.
    if (!url) await save(next, signal);
    if (signal.aborted) return;
    const result = await api(path(app, id) + "/open", { engine: next, ...(url && { url }) }, undefined, {}, { signal });
    if (signal.aborted) return;
    if (result.app !== app || result.account_id !== id || result.engine !== next || !result.running || !result.id) {
      throw new Error(tr("浏览器连接暂时不可用"));
    }
    if (!result.standalone) {
      await desktops.focusBrowser(result.id, id, signal);
    } else {
      update({ active: result });
      onShow();
    }
    if (!signal.aborted) update({ picker: null });
    return !signal.aborted;
  });
  const openChromium = chromium => canOpen && run(async signal => {
    await save("chromium", signal);
    if (signal.aborted) return;
    await chromium(signal);
    if (!signal.aborted) update({ picker: null });
  });
  const stop = () => run(async signal => {
    if (!active || !(await confirm({ title: tr("关闭浏览器"), body: tr("请先保存窗口中的工作。账号登录状态会保留。"), confirm: tr("关闭浏览器") }, signal))) return;
    if (signal.aborted) return;
    await api(path(active.app, active.account_id) + "/stop", {}, undefined, {}, { signal });
    if (signal.aborted) return;
    update({ active: null });
    onHide();
  });
  const firefoxHint = firefox === "checking" ? tr("正在检查…")
    : firefox === "missing" ? `Firefox ESR · ${tr("未安装")}　${tr("设置")} → ${tr("版本与组件")} → ${tr("更新环境工具")}`
    : firefox === "ready" ? "Firefox ESR" : tr("暂时无法确认");
  const choices = (selected, select) => ["chromium", "firefox", "chrome"].map(value => {
    const enabled = available(value);
    const hint = value === "firefox" ? firefoxHint
      : value === "chrome" && !chrome ? tr("启用 Google Chrome 插件并安装应用后可切换。") : undefined;
    return <button key={value} type="button" aria-label={engineName(value)}
      aria-pressed={selected === value && enabled}
      disabled={pending || loading || visit.disconnected || !enabled}
      title={hint} onClick={() => select(value)}>
      {engineName(value)}
      {value === "firefox" && independent && <small aria-hidden="true">{
        firefox === "ready" ? "ESR" : firefox === "missing" ? tr("未安装") : firefox === "checking" ? "…" : "?"
      }</small>}
    </button>;
  });
  return {
    checkEngines,
    focusLogin: result => run(signal => desktops.focusBrowser(result.desktop_instance_id, result.account_id, signal)),
    settings: <div className="settings-row">
      <div className="settings-row-copy"><strong>{tr("浏览器内核")}</strong>
        <small>{tr(chrome ? "打开时记住内核。各账号和内核分别保存登录状态。切换前请先关闭该账号的窗口。" : "启用 Google Chrome 插件并安装应用后可切换。")}</small>
      </div>
      <div className="settings-segmented engine-settings" role="group" aria-label={tr("账号浏览器")}>
        {choices(engine, next => run(signal => save(next, signal)))}
      </div>
    </div>,
    active, engine, control, setControl, title, pending, choose, open, stop, stopped, report, redact: accounts.redact,
    openDefault: chromium => {
      if (engine === "chromium") return openChromium(chromium);
      if (checked && !available(engine)) return choose();
      return open(shared.app, shared.account_id);
    },
    button: <button type="button" className="engine-choice" aria-haspopup="dialog"
      disabled={pending || !settings || visit.disconnected || loading} onClick={choose} aria-label={tr("选择浏览器内核和账号")}
      title={tr("选择浏览器内核和账号")}>
      {pending || loading ? tr("正在处理…") : engineName(engine)} <ChevronDown size={13} />
    </button>,
    picker: chromium => picker && <Modal title={tr("浏览器内核和账号")} onClose={pending ? undefined : () => update({ picker: null })}
      footer={<button disabled={pending || picker === engine || !available(picker)}
        onClick={() => run(async signal => { await save(picker, signal); if (!signal.aborted) update({ picker: null }); })}>{tr("仅保存默认内核")}</button>}>
      <div className="engine-picker" data-browser-dialog="">
        <div className="engine-options" role="group" aria-label={tr("浏览器内核")}>
          {choices(picker, value => update({ error: "", picker: value }))}
        </div>
        <p>{!independent ? tr("此环境仅支持 Chromium 共享浏览器。")
          : picker === "firefox" && !available(picker) ? firefoxHint
          : picker === "chrome" && !chrome ? tr("启用 Google Chrome 插件并安装应用后可切换。")
          : picker === "chromium" ? tr("扩展、密码库、插件凭据授权和网页分屏使用 Chromium 共享浏览器。")
          : tr("打开时记住内核。各账号和内核分别保存登录状态。切换前请先关闭该账号的窗口。")}</p>
        <button className="primary" disabled={pending || !canOpen || !available(picker)}
          onClick={() => picker !== "chromium" ? open(shared.app, shared.account_id, picker)
            : openChromium(chromium)}>
          <Globe2 size={15} />{tr("打开共享浏览器")} · {engineName(picker)}
        </button>
        {independent && <div className="engine-accounts">
          {accounts.apps?.map(app => app.accounts?.length > 0 && <section key={app.app}>
            <strong>{app.title}</strong>
            <div>{desktopAccountRows(app).map(item => <button type="button" key={item.id}
              disabled={pending || !canOpen || !available(picker) || Boolean(app.problem || app.error)}
              title={accounts.redact(app.problem || app.error) || undefined}
              onClick={() => open(app.app, item.id, picker)}>
              <span>{accountTitle(item) || tr("账号 {0}", item.number)}</span>
              <small>{item.proxy_node_id ? tr("账号出口") : tr("跟随环境出口")}</small>
            </button>)}</div>
          </section>)}
        </div>}
        {pending && <p role="status">{tr("正在连接…")}</p>}
        {(error || accounts.error) && <p className="error" role="alert">{accounts.redact(error || accounts.error)}</p>}
      </div>
    </Modal>,
  };
}

export function AgentBrowserWindow({ model, visible, status, proxySources, uploads, onFallback, systemClipboard, home, sidebarButton }) {
  const tr = useTranslation();
  const session = model.active;
  if (!session) return <p role="status">{tr("浏览器连接暂时不可用")}</p>;
  const { app, account_id: id, engine, proxy_node_id: node } = session;
  const route = node ? proxySources.flatMap(source => source.nodes).find(item => item.id === node)?.name || tr("已绑定节点不可用") : tr("跟随环境出口");
  const paneUploads = uploads.filter(item => item.desktop === session.id);
  return <div className="account-desktop-shell agent-browser-window">
    <div className="account-desktop-panes">
      {!nativeAvailable() && <BrowserUploads requests={paneUploads} onStatus={model.report} />}
      <DesktopPane key={session.id} account={{ id: session.id, label: model.title, browser_only: true }}
        path={path(app, id)} onControl={model.setControl} visible={visible} focused ready={Boolean(status.ready)}
        onStatus={model.report} redact={model.redact} onFallback={onFallback} keyboard={status.keyboard} systemClipboard={systemClipboard}
        inputLabel="浏览器输入" closeLabel="关闭浏览器" close={model.stop} onStopped={model.stopped} busy={model.pending}
        heading={<span className="account-browser-heading"><span id="agent-browser-title">{model.title}</span>
          <small>{engineName(engine)} · {route}</small></span>}
        headerActions={<span className="account-browser-actions">
          {sidebarButton}
          <BrowserFavorites key={session.id} ready={status.ready && !model.pending} shortcuts={visible}
            onOpen={url => model.open(app, id, engine, url)} />
          <button disabled={model.pending || !status.ready} onClick={() => model.open(app, id, engine, home || "about:blank")}>
            <Plus size={14} />{tr("新标签页")}</button>
          <button disabled={model.pending} onClick={model.choose}>{tr("切换浏览器")}</button>
        </span>} />
    </div>
  </div>;
}
