import React, { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { ArrowDown, ArrowUp, ChevronDown, ChevronRight, Globe2, Monitor, PanelLeftOpen, Pencil, Plus, Power, RefreshCw, SlidersHorizontal, TerminalSquare, UsersRound } from "lucide-react";
import { AccountPrivacyToggle, useAccountPrivacy } from "./account-privacy";
import { accountRedactor, showText } from "./account-privacy-state.mjs";
import { nativeProvider } from "./native-session-adapter.mjs";
import { api, nativeAvailable } from "./api";
import { InlineSelect } from "./inline-select";
import { DesktopAccountLabel, DesktopPane, DesktopRowAction } from "./account-desktops";
import { AccountCommand, AccountConfigChips, AccountConfigToggle, AccountDeleteButton, AccountDetails, AccountEgressSelect, AccountGroupForm, AccountHeading,
  AccountNameForm, accountNumber, useNodeName } from "./account-card";
import { BrowserUploads } from "./browser-uploads";
import { ProjectDialog } from "./project-dialog";
import { DisplaySizeWarning } from "./display-size-warning";
import { PluginPageIcon } from "./host-plugins";
import { desktopAppPath } from "./plugin-desktop-app";
import { DesktopLaunchArgsForm } from "./desktop-launch-args";
import { resetDisplaySizeWarning } from "./display-size-warnings.mjs";
import { useWindowVisibility } from "./window-visibility";
import { localizeBackendMessage } from "./backend-message.mjs";
import { activeInterfaceLanguage, useTranslation } from "./interface-language.mjs";
import { accountTitle, appAccountActions, appAccountDesktopPath, appDesktopAccess, appDesktopGroups, canAddAppAccount, commandLine, desktopAccountRows, detectedLabelKey, detectedLogin, moved, originalAccountEdit, pluginApps, privateAppAccounts, refreshDue, windowRows } from "./app-accounts-state.mjs";
import "./claude-accounts.css";
import "./app-accounts.css";

// Item 7: the accounts of apps that plugins add (Codex, Antigravity, ...).
// Claude's accounts keep their own panel; these use the generic one, fed
// by /api/app-accounts. The original window retains its own home and sign-in
// regardless of which account the application shortcut opens.

export function useAppAccounts(running, scope, storageScope) {
  const [snapshot, setSnapshot] = useState(null);
  const revision = useRef(0);
  // A save from a previous connection can finish after a new scope has
  // loaded. Its follow-up read must not supersede the new snapshot.
  const owner = React.useMemo(() => ({ scope, storageScope }), [scope, storageScope]);
  const current = useRef(null);
  useLayoutEffect(() => {
    current.current = owner;
    return () => { current.current = null; revision.current++; };
  }, [owner]);
  const apps = snapshot?.owner === owner ? snapshot?.apps ?? null : null;
  const error = snapshot?.owner === owner ? snapshot?.error || "" : "";
  const load = useCallback(async () => {
    if (current.current !== owner) return null;
    const request = ++revision.current;
    try {
      const value = await api("/app-accounts");
      if (request !== revision.current) return null;
      if (!Array.isArray(value?.apps)) throw new Error("账号不存在，请刷新后重试");
      const keys = await Promise.all(value.apps.map(app => detectedLabelKey(app, owner.storageScope).catch(() => "")));
      if (request !== revision.current) return null;
      value.apps.forEach((app, index) => {
        if (!app.default) return;
        const key = keys[index];
        app.default.labelKey = key;
        app.default.label = "";
        try { if (key) app.default.label = localStorage.getItem(key) || ""; }
        catch { /* A storage error must never hide the account list. */ }
      });
      setSnapshot({ owner, apps: value.apps });
      return value.apps;
    } catch (e) {
      if (request === revision.current) setSnapshot(previous => ({
        owner, apps: previous?.owner === owner ? previous?.apps : null, error: localizeBackendMessage(e.message),
      }));
      return null;
    }
  }, [owner]);
  const tr = useTranslation();
  const renameDetected = async (appId, key, label) => {
    const app = apps?.find(a => a.app === appId);
    if (current.current !== owner || !key || !app || detectedLogin(app)?.labelKey !== key) {
      throw new Error(localizeBackendMessage("默认窗口的登录已变化，请刷新后重试"));
    }
    if (app.default_account_settings) {
      return change(originalAccountEdit(app, app.default, { label }), app.default);
    }
    try {
      if (label) localStorage.setItem(key, label);
      else localStorage.removeItem(key);
    } catch { throw new Error(tr("保存失败")); }
    setSnapshot(old => old?.owner !== owner ? old : { ...old, apps: old.apps.map(a =>
      a.default?.labelKey === key ? { ...a, default: { ...a.default, label } } : a) });
  };
  const change = useCallback(async (body, detected) => {
    if (current.current !== owner) return null;
    const reply = await api("/app-accounts", body);
    if (body.action === "configure_default" && reply?.id && detected?.labelKey) {
      try { localStorage.removeItem(detected.labelKey); } catch { /* Host settings now own the label. */ }
    }
    const next = await load();
    // Only an explicit join creates an account. Carry its local display name
    // over to the verified new ID without changing an existing host label.
    if (body.action === "join" && detected?.label && next && current.current === owner) {
      const app = next.find(a => a.app === body.app);
      const joined = app?.accounts?.find(a => a.source === "default" && a.email === body.identity);
      if (joined && !joined.label && app.desktop && detected.email === body.identity) {
        await api("/app-accounts", { app: app.app, action: "update", id: joined.id, label: detected.label });
        await load();
        try { localStorage.removeItem(detected.labelKey); } catch { /* The host copy is authoritative. */ }
      }
    }
    return current.current === owner ? reply : null;
  }, [load, owner]);
  useEffect(() => {
    void load();
    const timer = setInterval(() => { if (!document.hidden) void load(); }, 60_000);
    return () => { revision.current++; clearInterval(timer); };
  }, [load, running]);
  const hideNames = useAccountPrivacy();
  const visible = React.useMemo(() => hideNames ? privateAppAccounts(apps, tr) : apps, [apps, hideNames, tr]);
  const redact = React.useMemo(() => hideNames ? accountRedactor({
    accounts: apps?.flatMap(app => app.default ? [...(app.accounts || []), app.default] : app.accounts || []),
  }, tr) : showText, [apps, hideNames, tr]);
  return { apps: visible, plugins: pluginApps(visible), error, load, change, renameDetected, hideNames, redact };
}

// AppAccountsNav lists, after Claude's, each plugin app as Claude is
// listed: its windows (when it opens a desktop app), then its account
// management. desktop carries the windows' state and actions from main.jsx.
export function AppAccountsNav({ apps, pages, selected, onOpen, desktop }) {
  const tr = useTranslation();
  const groups = new Map(appDesktopGroups(apps, pages).map((group) => [group.app.app, group]));
  return (apps || []).map((app) => {
    const group = desktop && groups.get(app.app);
    return (
      <React.Fragment key={app.app}>
        {group && <AppDesktopList app={app} page={group.page} {...desktop} />}
        <button className={`sidebar-link ${selected === app.app ? "selected" : ""}`}
          aria-current={selected === app.app ? "page" : undefined} onClick={() => onOpen(app.app)}>
          <UsersRound size={17} />{tr("{0} 账号管理", app.title)}
        </button>
      </React.Fragment>
    );
  });
}

// AppDesktopList is a plugin app's windows in the sidebar, laid out as
// Claude Desktop's: one row while the app has no accounts, then a folding
// list of the default window, each account's own window and "+".
// selection is {app, id} for an account's window, or {app, page} for the
// default one; pending is "<app>/<account id>" or "<app>/+" while busy.
function AppDesktopList({ app, page, selection, pageOpen, defaultRunning = {}, pending = "", status: desktopStatus,
  onEntry, onDefault, onDefaultStop, onAccount, onAccountStop, onAdd, onRename }) {
  const tr = useTranslation();
  const hidden = useAccountPrivacy();
  const rows = desktopAccountRows(app, true);
  const detected = detectedLogin(app);
  const [expanded, setExpanded] = useState(false);
  const defaultSelected = pageOpen === page.key;
  const accountSelected = selection?.app === app.app ? selection.id : "";
  useEffect(() => {
    if (accountSelected) setExpanded(true);
  }, [accountSelected]);
  const isDefaultRunning = Boolean(defaultRunning[page.key]);
  const busy = pending.startsWith(app.app + "/");
  const access = appDesktopAccess(app, desktopStatus, !page.unsupported);
  const canAdd = !app.problem;
  const addLabel = tr("新建 {0} 窗口", app.title);
  const defaultLabel = app.preferred_desktop ? `${app.title} · ${tr("内置")}` : tr("默认 {0}", app.title);
  const defaultSize = desktopAppPath(page.plugin, page.app.id);
  const status = (mark) => mark ? <span className="account-desktop-status" aria-hidden="true">{mark}</span> : null;
  const focusRowActions = (event) => {
    event.preventDefault();
    event.currentTarget.parentElement?.querySelector(".terminal-row-actions button:not(:disabled)")?.focus();
  };
  const rowKeys = (event) => {
    if (event.key === "F10" && event.shiftKey) focusRowActions(event);
  };
  if (rows.length === 1 && !rows[0] && !detected) {
    return (
      <div className="account-desktop-nav app-desktop-nav">
        <div className={`account-desktop-row ${defaultSelected ? "active" : ""}`}>
          <button type="button" className="sidebar-link" aria-current={defaultSelected ? "page" : undefined}
            aria-label={tr("打开 {0}", app.title)} title={defaultLabel} disabled={busy || !access.view}
            onClick={() => onEntry(page)} onContextMenu={focusRowActions} onKeyDown={rowKeys}>
            <PluginPageIcon key={page.icon} src={page.icon} />
            <span className="account-desktop-label">{app.title}</span>
            {status(pending === app.app + "/+" ? "…" : isDefaultRunning && "●")}
          </button>
          <DisplaySizeWarning keys={[defaultSize]} label={app.title} />
          {(isDefaultRunning || canAdd) && (
            <div className="terminal-row-actions" role="group" aria-label={tr("{0} 的操作", app.title)}>
              {isDefaultRunning && <DesktopRowAction label={tr("关闭应用")} icon={Power} disabled={busy || !access.stop}
                onClick={(event) => onDefaultStop(page, event.currentTarget)} />}
              {canAdd && <DesktopRowAction label={addLabel} icon={Plus} disabled={busy || !access.start} onClick={() => onAdd(app)} />}
            </div>
          )}
        </div>
      </div>
    );
  }
  const childActive = defaultSelected || Boolean(accountSelected);
  return (
    <div className="account-desktop-nav app-desktop-nav">
      <div className={`account-desktop-row ${childActive && !expanded ? "active" : ""}`}>
        <button type="button" className="sidebar-link" disabled={busy || !access.view} onClick={() => onEntry(page)}>
          <PluginPageIcon key={page.icon} src={page.icon} />
          <span className="account-desktop-label">{app.title}</span>
        </button>
        <button type="button" className="icon-button" aria-expanded={expanded} aria-label={tr("{0} 的账号窗口", app.title)}
          onClick={() => setExpanded(!expanded)}>
          {expanded ? <ChevronDown size={14} /> : <ChevronRight size={14} />}
        </button>
      </div>
      {!expanded && (
        <DisplaySizeWarning className="display-size-warning-heading" label={app.title}
          keys={rows.map(a => !a || a.source === "default" ? defaultSize : appAccountDesktopPath(app.app, a.id))} />
      )}
      {expanded && (
        <div className="account-desktop-list">
          {rows.map((row) => {
            const original = !row || row.source === "default";
            const account = row || detected;
            const name = !account ? defaultLabel : !row && hidden ? tr("{0} 账号", app.title) : accountTitle(account);
            const active = original ? defaultSelected : accountSelected === row.id;
            const running = original ? isDefaultRunning : row.desktop_running;
            const working = !original && pending === `${app.app}/${row.id}`;
            const state = working ? tr("· 处理中") : running ? tr("· 运行中") : tr("· 未启动");
            const email = !hidden && account?.email;
            const canRename = !hidden && (row || detected?.labelKey);
            return (
              <div className={`account-desktop-row ${active ? "active" : ""}`} key={row?.id || "default"}>
                <button type="button" className="sidebar-link" aria-pressed={active}
                  title={!account ? tr("应用默认窗口，用它自己的登录") : `${name} ${state}${email && email !== name ? "\n" + email : ""}`}
                  aria-label={`${name} ${state}`} disabled={busy || (original ? !access.view : !(running ? access.view : access.start) || Boolean(app.problem))}
                  onClick={() => original ? onDefault(page) : onAccount(app, row)} onContextMenu={focusRowActions} onKeyDown={rowKeys}>
                  <DesktopAccountLabel account={{ number: account?.number, label: name }} />
                  {status(working ? "…" : running && "●")}
                </button>
                <DisplaySizeWarning keys={[original ? defaultSize : appAccountDesktopPath(app.app, row.id)]} label={name} />
                {(running || canRename) && <div className="terminal-row-actions" role="group" aria-label={tr("{0} 的操作", name)}>
                  {running && <DesktopRowAction label={tr("关闭")} icon={Power} disabled={busy || !access.stop}
                    onClick={(event) => original ? onDefaultStop(page, event.currentTarget) : onAccountStop(app, row, event.currentTarget)} />}
                  {canRename && <DesktopRowAction label={tr("重命名")} icon={Pencil} disabled={busy} onClick={() => onRename(app, account)} />}
                </div>}
              </div>
            );
          })}
          {canAdd && (
            <div className="desktop-create">
              <button type="button" className="sidebar-link" disabled={busy || !access.start} onClick={() => onAdd(app)}>
                <Plus size={16} />
                <span className="account-desktop-label">{addLabel}</span>
                {status(pending === app.app + "/+" && "…")}
              </button>
            </div>
          )}
        </div>
      )}
    </div>
  );
}

// waitAppAccountDesktop waits, up to a minute, until an account's window
// has finished opening or closing.
export async function waitAppAccountDesktop(app, account) {
  const path = appAccountDesktopPath(app, account);
  for (let i = 0; i < 100; i++) {
    const state = await api(path + "/status").catch(() => null);
    if (!state?.busy) return state;
    await new Promise((resolve) => setTimeout(resolve, 600));
  }
  return null;
}

const timeFormats = new Map();
function timeLabel(seconds) {
  const lang = activeInterfaceLanguage();
  if (!timeFormats.has(lang)) {
    timeFormats.set(lang, new Intl.DateTimeFormat(lang, { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" }));
  }
  return timeFormats.get(lang).format(seconds * 1000);
}

function problemText(app, tr) {
  switch (app?.problem_code) {
    case "duplicate_app": return tr("另一个插件已经提供了同名应用 {0}", app.problem_detail);
    case "duplicate_command": return tr("另一个插件已经使用了命令 {0}", app.problem_detail);
    case "app_missing": return tr("应用未安装：请先安装并启用插件 {0}", app.problem_detail);
    case "adapter_stopped": return tr("账号插件尚未运行：请先启动环境，或在插件页查看原因");
    case "tool_missing": return tr("账号插件缺少工具 {0}，请更新插件", app.problem_detail);
    default: return app?.problem ? localizeBackendMessage(app.problem) : "";
  }
}

function statusText(status, tr) {
  switch (status) {
    case "pending": return tr("等待登录");
    case "ready": return tr("已登录");
    case "signed_out": return tr("需要登录");
    case "duplicate": return tr("账号已在列表中");
    case "changed": return tr("登录身份已改变");
    default: return tr("状态未知");
  }
}

function noticeText(notice, tr) {
  switch (notice.kind) {
    case "conflict": return tr("账号目录里有一份与共用内容不同的 {0}，已另存到 {1}", notice.path, notice.backup);
    case "passthrough": return tr("账号目录里原有的 {0} 已另存到 {1}，改为链接到你的文件", notice.path, notice.backup);
    default: return tr("{0} 无法链接：{1}", notice.path, notice.error || "");
  }
}

// Readings are the account's quota windows, one line each. Folded, they
// show the time windows and the model in use (at least three lines); the
// rest open on request, as an app may report a window for every model.
function Readings({ account }) {
  const tr = useTranslation();
  const [open, setOpen] = useState(false);
  const now = Math.floor(Date.now() / 1000);
  const rows = windowRows(account, now);
  if (!rows.length) return <small className="claude-profile-note">{tr("暂无额度信息")}</small>;
  const folded = Math.min(rows.length, Math.max(3, rows.filter((row) => row.kind === "window" || row.current).length));
  const shown = open ? rows : rows.slice(0, folded);
  return (
    <div className="app-account-readings-block">
      <ul className="app-account-readings">
        {shown.map((row) => (
          <li key={row.kind + ":" + row.key} className={row.stale ? "stale" : ""}>
            <span className="app-account-reading-label" title={row.label}>{row.label}{row.current ? " ·" : ""}</span>
            <span className="app-account-reading-bar" aria-hidden="true">{!row.expired && <span style={{ width: `${row.remaining}%` }} />}</span>
            <span className="app-account-reading-value">{row.expired ? tr("等待更新") : tr("剩余 {0}%", Math.round(row.remaining))}</span>
            <small title={row.observedAt ? tr("读取于") + " " + timeLabel(row.observedAt) : undefined}>
              {row.expired
                ? tr("上次 {0}% ·", Math.round(row.remaining)) + " " + (row.observedAt ? tr("读取于") + " " + timeLabel(row.observedAt) : tr("读数时间未知"))
                : (row.resetsAt ? tr("{0} 重置", timeLabel(row.resetsAt)) : tr("重置时间未知")) + (row.stale ? " · " + tr("历史读数") : "")}
            </small>
          </li>
        ))}
      </ul>
      {rows.length > folded && <button type="button" className="text-button app-account-readings-toggle" aria-expanded={open} onClick={() => setOpen(!open)}>
        {open ? <ChevronDown size={13} /> : <ChevronRight size={13} />}{open ? tr("收起") : tr("展开全部 {0} 项额度", rows.length)}
      </button>}
    </div>
  );
}

function DefaultWindowArgs({ app, busy, perform, change, title }) {
  const tr = useTranslation();
  return (
    <DesktopLaunchArgsForm
      args={app.default_launch_args || []} label={title ? undefined : tr("应用默认窗口")}
      ariaLabel={tr("{0} 的启动参数", title || tr("应用默认窗口"))}
      hint={tr("仅附加到此账号窗口，修改后需重启该窗口生效。")} busy={busy}
      onSave={launch_args => perform(() => change({ app: app.app, action: "default_launch_args", launch_args }))}
    />
  );
}

function DesktopPreference({ app, account, busy, perform, change }) {
  const tr = useTranslation();
  const original = !account || account.source === "default";
  const preferred = !original && account.id === app.preferred_desktop;
  // If the original window has no card, keep a way back to that window.
  if (original && !app.preferred_desktop) return null;
  if (preferred && (detectedLogin(app) || app.accounts.some(a => a.source === "default"))) return null;
  const id = original || preferred ? "" : account.id;
  return <button type="button" className="quiet-button" disabled={busy || Boolean(id && !account.enabled)}
    onClick={() => perform(() => change({ app: app.app, action: "prefer_desktop", id }))}>
    {preferred ? tr("恢复默认窗口") : tr("设为默认")}
  </button>;
}

function AccountOrderButtons({ app, account, busy, perform, change, pinned }) {
  const tr = useTranslation();
  const list = pinned ? app.accounts.filter(a => a.id !== pinned) : app.accounts;
  const index = list.indexOf(account);
  if (list.length < 2 || index < 0) return null;
  const move = delta => {
    const order = moved(app.accounts, account.id, delta, pinned);
    if (order) perform(() => change({ app: app.app, action: "update", order }));
  };
  return <>
    <button type="button" className="icon-button" disabled={busy || index === 0} aria-label={tr("上移")} title={tr("上移")} onClick={() => move(-1)}><ArrowUp size={14} /></button>
    <button type="button" className="icon-button" disabled={busy || index === list.length - 1} aria-label={tr("下移")} title={tr("下移")} onClick={() => move(1)}><ArrowDown size={14} /></button>
  </>;
}

// DetectedCard is the default window's sign-in before it joins the list,
// as Claude's panel shows the default login: who it is and what is left,
// with "加入调度" to make it an account that takes part in picks.
function DetectedCard({ app, view, busy, perform, change, onOpen, configureDesktop, renameDetected }) {
  const tr = useTranslation();
  const [configOpen, setConfigOpen] = useState(false);
  const hidden = useAccountPrivacy();
  const title = hidden ? tr("{0} 账号", app.title) : accountTitle(view);
  const rename = !hidden && view.labelKey && { initial: view.label || "", placeholder: view.email, allowEmpty: true, maxLength: 40,
    onSave: label => perform(async () => { await renameDetected(app.app, view.labelKey, label); return true; }).then(ok => ok === true) };
  return (
    <article className="claude-profile claude-detected app-account-profile" aria-label={title}>
      <AccountHeading
        avatar={<Monitor size={18} />}
        caption={title}
        plan={view.plan}
        meta={app.desktop ? <>
          <span className="claude-status-pill" data-ready="true">{tr("已登录")}</span>
          {configureDesktop && !app.preferred_desktop && <span className="claude-status-pill" data-ready="true">{tr("默认打开")}</span>}
          <span className="claude-status-pill">{tr("仅手动选择")}</span>
          {!hidden && view.email !== title && <span className="claude-profile-email" title={view.email}>{view.email}</span>}
        </> : <span className="claude-profile-status">{tr("普通终端 · 已发现，未加入")}</span>}
        displayName={title}
        busy={busy}
        key={String(hidden)}
        rename={rename}
      />
      <Readings account={view} />
      {configureDesktop && !configOpen && <AccountConfigChips launchArgs={app.default_launch_args} onOpen={() => setConfigOpen(true)} />}
      {configOpen && <div className="claude-profile-config">
        {rename && <AccountNameForm key={view.label} remark name={view.label} busy={busy} onSave={rename.onSave} />}
        {rename && <small className="field-help">{tr("仅修改工作台中显示的名称")}</small>}
        {configureDesktop && <DefaultWindowArgs app={app} title={title} busy={busy} perform={perform} change={change} />}
      </div>}
      <div className="claude-profile-actions">
        {onOpen && <button className="quiet-button" disabled={busy} onClick={onOpen}><Monitor size={14} />{tr("打开应用")}</button>}
        {configureDesktop && <DesktopPreference app={app} busy={busy} perform={perform} change={change} />}
        <button className="quiet-button" disabled={busy || !!app.problem} onClick={() => perform(async () => {
          try { await change({ app: app.app, action: "join", identity: view.email }); }
          catch (e) { await change({ app: app.app, action: "refresh", id: "default" }).catch(() => {}); throw e; }
        })}><Plus size={14} />{tr("加入调度")}</button>
        {(configureDesktop || rename) && <AccountConfigToggle open={configOpen} marked={Boolean(app.default_launch_args?.length)} onToggle={() => setConfigOpen(!configOpen)} />}
        <button className="icon-button" disabled={busy || !!app.problem} aria-label={tr("刷新")} title={tr("刷新")}
          onClick={() => perform(() => change({ app: app.app, action: "refresh", id: "default" }))}><RefreshCw size={14} /></button>
      </div>
    </article>
  );
}

// AccountCard is one account of a plugin app, made of the same parts as a
// Claude account's card (account-card.jsx): what differs is only what the
// app has, its window or terminal program and its readings.
function AccountCard({ app, access, actions, account, pinned, busy, perform, change, proxySources, onBrowser, onDesktop, onTerminal, onDelete }) {
  const tr = useTranslation();
  const [configOpen, setConfigOpen] = useState(false);
  const hidden = useAccountPrivacy();
  const title = accountTitle(account);
  const fromDefault = account.source === "default";
  const unregistered = fromDefault && account.id === "default";
  const egress = Boolean(app.egress) && (!fromDefault || app.default_account_settings);
  const accountLaunch = access.configure;
  const preferred = fromDefault ? !app.preferred_desktop : app.preferred_desktop === account.id;
  const nodeName = useNodeName(proxySources, account.proxy_node_id);
  const group = actions.autoSwitch ? account.handoff_group : "";
  const marked = Boolean((egress && nodeName) || group || (accountLaunch && account.launch_args?.length));
  const update = (fields) => perform(() => change({ app: app.app, action: "update", id: account.id, ...fields }));
  const openBrowser = async () => {
    const id = unregistered ? (await update({}))?.id : account.id;
    if (id) onBrowser(app.app, id);
  };
  // saving reports whether the change went through, so a form closes only then.
  const saving = (fields) => perform(async () => { await change({ app: app.app, action: "update", id: account.id, ...fields }); return true; }).then((ok) => ok === true);
  const caption = !hidden && account.number ? `${accountNumber(account.number)} ${title}` : title;
  return (
    <article className="claude-profile app-account-profile" aria-label={caption} data-enabled={account.enabled}>
      <AccountHeading
        avatar={<Monitor size={18} />}
        caption={caption}
        plan={account.plan}
        meta={<>
          <span className="claude-status-pill" data-ready={account.status === "ready"}>{statusText(account.status, tr)}</span>
          {accountLaunch && preferred && <span className="claude-status-pill" data-ready="true">{tr("默认打开")}</span>}
          {account.desktop_running && <span className="claude-status-pill" data-ready="true">{tr("运行中")}</span>}
          {account.email && account.email !== title && <span className="claude-profile-email" title={account.email}>{account.email}</span>}
        </>}
        displayName={title}
        busy={busy}
        enabled={account.enabled}
        onEnabled={(enabled) => update({ enabled })}
        key={String(hidden)}
        rename={!hidden && { initial: account.label || "", placeholder: account.email || tr("账号名称"), allowEmpty: true, maxLength: 40,
          onSave: (label) => saving({ label }) }}
      />
      <AccountCommand command={app.command && account.name ? commandLine(app, account.name) : ""} />
      <Readings account={account} />
      {!configOpen && <AccountConfigChips nodeName={egress ? nodeName : ""} group={group} launchArgs={accountLaunch ? account.launch_args : null} onOpen={() => setConfigOpen(true)} />}
      {configOpen && (
        <div className="claude-profile-config">
          {!hidden && !unregistered && <AccountDetails number={account.number} id={account.id} email={account.email} emailLabel={tr("{0} 邮箱", app.title)} />}
          {!hidden && app.desktop && <AccountNameForm key={account.label} remark name={account.label} busy={busy} onSave={label => saving({ label })} />}
          {!hidden && <AccountNameForm name={account.name} busy={busy} onSave={(name) => saving({ name })} />}
          {egress && <AccountEgressSelect proxySources={proxySources} nodeId={account.proxy_node_id} displayName={title} busy={busy}
            onChange={(node) => update({ proxy_node_id: node })} />}
          {actions.autoSwitch && <AccountGroupForm group={group} displayName={title} busy={busy} maxLength={40} onSave={(value) => update({ handoff_group: value })} />}
          {accountLaunch && (
            <DesktopLaunchArgsForm
              args={account.launch_args || []}
              ariaLabel={tr("{0} 的启动参数", title)}
              hint={tr("仅附加到此账号窗口，修改后需重启该窗口生效。")}
              busy={busy}
              onSave={(launch_args) => update({ launch_args })}
            />
          )}
        </div>
      )}
      {account.status === "duplicate" && <p className="field-help">{tr("同一订阅只参与一次分配。请在此位置登录另一个账号。")}</p>}
      {!hidden && (account.notices || []).map((notice, i) => <p key={i} className="field-help claude-profile-notice" role="status">{noticeText(notice, tr)}</p>)}
      <div className="claude-profile-actions">
        {fromDefault && !app.desktop && <span className="claude-profile-source">{tr("普通终端账号")}</span>}
        {accountLaunch && <button className="quiet-button" disabled={busy || !!app.problem || !(account.desktop_running ? access.view : access.start)} onClick={() => onDesktop(account)}><Monitor size={14} />{account.desktop_running ? tr("切换到窗口") : tr("打开应用")}</button>}
        {accountLaunch && <DesktopPreference app={app} account={account} busy={busy} perform={perform} change={change} />}
        {onBrowser && <button className="quiet-button" disabled={busy || !!app.problem} onClick={openBrowser}><Globe2 size={14} />{tr("打开账号浏览器")}</button>}
        {actions.terminal && <button className="quiet-button" disabled={busy || !!app.problem} onClick={() => onTerminal(account)}><TerminalSquare size={14} />{tr("打开终端")}</button>}
        <AccountConfigToggle open={configOpen} marked={marked} onToggle={() => setConfigOpen(!configOpen)} />
        <button className="icon-button" disabled={busy || !!app.problem} aria-label={tr("刷新")} title={tr("刷新")}
          onClick={() => perform(() => change({ app: app.app, action: "refresh", id: account.id }))}><RefreshCw size={14} /></button>
        {!unregistered && <AccountOrderButtons app={app} account={account} pinned={pinned} busy={busy} perform={perform} change={change} />}
        {!unregistered && <AccountDeleteButton disabled={busy} onClick={(e) => onDelete(account, e.currentTarget)} />}
      </div>
    </article>
  );
}

// AppAccountWindow shows an account's own window of the app in the
// workspace, as PluginDesktopApp shows the default one. It opens the window
// when it is shown, and again each time startSignal changes; installing and
// updating stay on the default window's page.
export function AppAccountWindow({ app, account, titleId, sidebarCollapsed = false, onExpand, startSignal = 0, refreshSignal = 0, onRunningChange,
  running = true, uploads = [], visible = true, keyboard, systemClipboard = true, status, onStatus, onFallback, onProjectOpened }) {
  const tr = useTranslation();
  const path = appAccountDesktopPath(app.app, account.id);
  const windowVisible = useWindowVisibility();
  const [state, setState] = useState(null);
  const [error, setError] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [closedChooser, setClosedChooser] = useState("");
  const [poll, setPoll] = useState(0);
  const opened = useRef(false);
  const handledStart = useRef(startSignal);
  const lastRunning = useRef(null);
  const title = tr("{0} · {1}", app.title, accountTitle(account));
  const access = appDesktopAccess(app, status);
  const refresh = async (valid = () => true) => {
    try {
      const value = await api(path + "/status");
      if (valid()) { setState(value); setError(""); }
      return value;
    } catch (e) {
      if (valid()) setError(localizeBackendMessage(e.message));
      return null;
    }
  };
  const run = async (action) => {
    if (!running || !(action === "start" ? access.start : access.stop)) return;
    setSubmitting(true);
    setError("");
    try {
      await api(`${path}/${action}`, {});
      setState((prev) => prev ? { ...prev, busy: true, error: "" } : prev);
      setPoll((n) => n + 1);
    } catch (e) {
      setError(localizeBackendMessage(e.message));
    } finally {
      setSubmitting(false);
    }
  };
  const canStart = (value) => access.start && value && value.installed && !value.running && !value.busy;
  useEffect(() => {
    if (!running || !access.view || !visible || !windowVisible) return;
    let disposed = false, timer;
    const tick = async () => {
      const value = await refresh(() => !disposed);
      if (disposed) return;
      if (value && !opened.current && (value.running || access.start)) {
        opened.current = true;
        if (canStart(value) && !value.failed) await run("start");
      }
      if (!disposed) timer = setTimeout(tick, value?.busy ? 800 : 4000);
    };
    void tick();
    return () => { disposed = true; clearTimeout(timer); };
  }, [path, running, visible, windowVisible, poll, access.view, access.start]);
  useEffect(() => {
    if (startSignal === handledStart.current) return;
    handledStart.current = startSignal;
    if (canStart(state)) void run("start");
  }, [startSignal]);
  useEffect(() => {
    if (refreshSignal && running && access.view) void refresh();
  }, [refreshSignal]);
  useEffect(() => {
    if (!state) return;
    const isRunning = Boolean(state.running);
    if (!isRunning) resetDisplaySizeWarning(path);
    if (lastRunning.current !== isRunning) {
      lastRunning.current = isRunning;
      onRunningChange?.(isRunning);
    }
  }, [state]);
  const busy = submitting || Boolean(state?.busy);
  const windowUploads = uploads.filter((item) => state?.id && item.desktop === state.id);
  const directoryRequest = windowUploads.find((item) => item.directory && item.id !== closedChooser);
  const visibleError = error || (state?.error ? localizeBackendMessage(state.error) : "") ||
    (state?.failed ? tr("{0} 未能启动。可重新打开，或在应用默认窗口的页面更新应用。", app.title) : "");
  return (
    <section className="claude-desktop-view plugin-desktop-app app-account-window" aria-label={title}>
      <h1 id={titleId} className="sr-only" tabIndex={-1}>{title}</h1>
      {sidebarCollapsed && onExpand && (
        <div className="desktop-sidebar-reveal">
          <button className="icon-button" aria-label={tr("展开侧栏")} title={tr("展开侧栏")} onClick={onExpand}>
            <PanelLeftOpen size={15} />
          </button>
        </div>
      )}
      {!nativeAvailable() && <BrowserUploads requests={windowUploads} onStatus={onStatus} />}
      {directoryRequest && status && <ProjectDialog
        key={directoryRequest.id}
        status={status}
        activate={false}
        onClose={() => {
          setClosedChooser(directoryRequest.id);
          void api("/input/files/cancel", { target: "desktop", id: directoryRequest.id, desktop: directoryRequest.desktop }).catch((e) => onStatus?.(e.message));
        }}
        onOpened={async (workspace) => {
          await api("/input/files/directory", { target: "desktop", id: directoryRequest.id, desktop: directoryRequest.desktop, workspace });
          setClosedChooser(directoryRequest.id);
          await onProjectOpened?.(workspace);
        }}
      />}
      {visibleError && <div className="connection-banner" role="alert">{visibleError}</div>}
      {state?.busy && (
        <div className="desktop-progress" role="status">
          <RefreshCw size={16} className="spin" />
          {state.message ? localizeBackendMessage(state.message) : tr("查询中")}
        </div>
      )}
      <div className="desktop-screen">
        {state?.running && running && access.view ? (
          <div className="account-desktop-panes">
            <DesktopPane desktopApp account={{ id: state.id, label: title }} path={path} heading={title} showHeader={false}
              inputLabel={tr("{0} 输入", title)} closeLabel="关闭应用" visible={visible} windowVisible={windowVisible} focused onFocus={() => {}}
              keyboard={keyboard} systemClipboard={systemClipboard} onStatus={onStatus} onFallback={onFallback} onControl={() => {}}
              busy={busy || !access.stop} close={() => run("stop")} />
          </div>
        ) : (
          <div className="desktop-empty">
            <Monitor size={36} />
            <div className="desktop-empty-heading">
              <h2>{title}</h2>
              {account.number > 0 && <span className="desktop-version">#{account.number}</span>}
            </div>
            <p>{!running ? tr("启动 Cage 环境后可添加和打开账号。")
              : state && !state.installed ? tr("请先在应用默认窗口的页面安装 {0}。", app.title)
              : tr("每个账号用自己的窗口和目录，应用默认窗口的登录不受影响。")}</p>
            <div className="desktop-actions">
              <button className="primary" disabled={!running || !canStart(state) || busy} onClick={() => run("start")}>
                <Monitor size={16} />{tr("打开应用")}
              </button>
            </div>
          </div>
        )}
      </div>
    </section>
  );
}

export function AppAccountsPanel({ appId, registry, store, status, running, desktopAvailable = true, proxySources = [], onConfirm, onTerminal, onDesktop, onBrowser, onDefaultDesktop, visible = true }) {
  const tr = useTranslation();
  const app = (store.apps || []).find((entry) => entry.app === appId);
  const [busy, setBusy] = useState(false);
  const [actionError, setActionError] = useState("");
  const [notice, setNotice] = useState("");
  const [schedulingOpen, setSchedulingOpen] = useState(false);
  const lastRefresh = useRef(0);
  const perform = async (work) => {
    setBusy(true);
    setActionError("");
    try {
      return await work();
    } catch (e) {
      setActionError(localizeBackendMessage(e.message));
      return null;
    } finally {
      setBusy(false);
    }
  };
  // Readings while the panel is open: once a minute, as Claude's.
  useEffect(() => {
    if (!app || app.problem || !running || !visible) return;
    const tick = () => {
      const now = Math.floor(Date.now() / 1000);
      if (!document.hidden && refreshDue(lastRefresh.current, now)) {
        lastRefresh.current = now;
        void store.change({ app: app.app, action: "refresh" }).catch(() => {});
      }
    };
    tick();
    const timer = setInterval(tick, 15_000);
    return () => clearInterval(timer);
  }, [app?.app, app?.problem, running, visible]);
  if (!app) return <p role="status">{store.apps === null ? tr("正在读取账号…") : tr("没有这个应用，或提供它的插件没有启用")}</p>;
  const accounts = app.accounts || [];
  const detected = detectedLogin(app);
  const rows = desktopAccountRows(app, Boolean(detected));
  // An old host only supports "join". New hosts atomically save the first
  // edit without enabling scheduling. Never create accounts just by viewing.
  const original = app.default_account_settings && detected ? {
    ...detected, id: "default", source: "default", enabled: false, launch_args: app.default_launch_args,
    ...(store.hideNames ? { label: tr("{0} 账号", app.title), email: "", organization: "" } : {}),
  } : null;
  const pinned = app.desktop && (rows[0]?.source === "default" || rows[0]?.id === app.preferred_desktop) ? rows[0]?.id : undefined;
  const redact = store.redact || showText;
  const change = async body => {
    if (original && body.id === "default" && body.action === "update") {
      const { app: _app, id: _id, action: _action, ...fields } = body;
      body = originalAccountEdit(app, detected, fields);
    }
    const result = await store.change(body, ["join", "configure_default"].includes(body.action) ? detected : undefined);
    if (body.id === app.preferred_desktop && (body.action === "delete" || body.enabled === false)) {
      setNotice(tr("首选账号已停用或移除，已恢复应用默认窗口。"));
    } else if (body.launch_args) {
      setNotice(tr("启动参数已保存，重启应用窗口后生效。"));
    } else if (body.action === "prefer_desktop") {
      setNotice("");
    }
    return result;
  };
  const actions = appAccountActions(app, registry);
  const access = appDesktopAccess(app, status, desktopAvailable);
  const canAdd = canAddAppAccount(app, running, access.start);
  const problem = problemText(app, tr);
  const add = () => perform(async () => {
    const reply = await store.change({ app: app.app, action: "add" });
    if (reply?.terminal) {
      onTerminal?.(reply.terminal);
    } else if (reply?.id) {
      onDesktop?.(app.app, reply.id);
    }
  });
  const openTerminal = (account) => perform(async () => {
    const reply = await store.change({ app: app.app, action: "terminal", id: account.id });
    if (reply) onTerminal?.(reply);
  });
  const remove = async (account, anchor) => {
    // The default window's sign-in only leaves the list: its window and
    // home stay as they are.
    const body = account.source === "default" ? tr("删除后会从账号管理与调度中移除此账号。虚拟机内的会话历史和资料会保留。")
      : tr("{0} 的窗口会关闭，账号目录移到一旁保留 30 天。应用默认窗口的登录不受影响。", accountTitle(account));
    if (!(await onConfirm({ title: tr("删除账号"), body, confirm: tr("删除"), danger: true, anchor }))) return;
    await perform(() => change({ app: app.app, action: "delete", id: account.id }));
  };
  const scheduling = app.scheduling || { mode: "balanced", switch_policy: "ask" };
  const setScheduling = (next) => perform(() => store.change({ app: app.app, action: "scheduling", scheduling: { ...scheduling, ...next } }));
  const lastSwitch = app.last_switch;
  const openDefault = app.desktop && access.view && onDefaultDesktop ? () => onDefaultDesktop(app.app) : null;
  const named = (id) => accountTitle(accounts.find((a) => a.id === id)) || (store.hideNames ? tr("{0} 账号", app.title) : id);
  return (
    <section key={JSON.stringify([app.desktop_plugin, app.desktop_app_id])} className="claude-profiles app-accounts" aria-label={tr("{0} 账号", app.title)}>
      <div className="claude-toolbar">
        <div className="claude-toolbar-title">
          <h4>{tr("账号列表")}<span>{rows.length}</span></h4>
          {accounts.length > 0 && <small className="claude-toolbar-status">{accounts.filter((a) => a.enabled).length}{" " + tr("个启用调度")}</small>}
        </div>
        <div className="claude-toolbar-actions">
          <AccountPrivacyToggle />
          <button type="button" className={`claude-scheduling-trigger ${schedulingOpen ? "open" : ""}`} aria-expanded={schedulingOpen} onClick={() => setSchedulingOpen(!schedulingOpen)}>
            <SlidersHorizontal size={14} /><span>{scheduling.mode === "sequential" ? tr("顺序优先") : tr("均衡分配")}</span>
          </button>
          <button className="primary" disabled={busy || !canAdd} onClick={add}><Plus size={15} />{tr("添加账号")}</button>
        </div>
      </div>
      {schedulingOpen && (
        <div className="claude-scheduling-card">
          <div className="claude-scheduling-grid">
            <label>{tr("新会话分配")}<InlineSelect inline aria-label={tr("新会话分配")} value={scheduling.mode} disabled={busy} onValueChange={(mode) => setScheduling({ mode })}>
              <option value="balanced">{tr("均衡分配")}</option><option value="sequential">{tr("按列表顺序优先")}</option>
            </InlineSelect></label>
            {actions.autoSwitch && <label>{tr("新会话切换授权")}<InlineSelect inline aria-label={tr("新会话切换授权")} value={scheduling.switch_policy} disabled={busy} onValueChange={(switch_policy) => setScheduling({ switch_policy })}>
              <option value="ask">{tr("每次询问")}</option><option value="allow">{tr("额度耗尽后自动接续")}</option><option value="wait">{tr("始终等待原账号")}</option>
            </InlineSelect></label>}
          </div>
          {pinned && accounts.length > 1 && <div className="app-account-priority">
            <strong>{tr("账号优先顺序")}</strong>
            {accounts.map((account, index) => <div key={account.id} role="group" aria-label={accountTitle(account)}>
              <span className="claude-rank-badge">{index + 1}</span>
              <bdi>{accountTitle(account)}</bdi>
              <AccountOrderButtons app={app} account={account} busy={busy} perform={perform} change={change} />
            </div>)}
          </div>}
          {actions.autoSwitch && <>
            <label className="app-account-toggle"><input type="checkbox" checked={Boolean(scheduling.close_exhausted)} disabled={busy}
              onChange={(e) => setScheduling({ close_exhausted: e.target.checked })} />{tr("接续后关闭额度用完的账号窗口")}</label>
            <p className="claude-order-hint">{tr("只在额度读数确认用完时接续；旧读数、服务繁忙和其他错误都不会切换。")}</p>
          </>}
          {access.configure && app.desktop_plugin && app.desktop_app_id && (
            <div className="app-accounts-launch-args">
              <DesktopLaunchArgsForm
                args={app.desktop_launch_args || []}
                label={tr("自定义启动参数")}
                ariaLabel={tr("{0} 启动参数", app.title)}
                hint={tr("启动桌面应用时附加的参数，多个参数用空格分隔，修改后需重启应用窗口生效。")}
                busy={busy}
                onSave={(args) => perform(async () => {
                  await api(`${desktopAppPath(app.desktop_plugin, app.desktop_app_id)}/launch-args`, { args });
                  await store.load();
                  setNotice(tr("启动参数已保存，重启应用窗口后生效。"));
                })}
              />
              {!detected && !accounts.some(a => a.source === "default") &&
                <DefaultWindowArgs app={app} busy={busy} perform={perform} change={change} />}
            </div>
          )}
        </div>
      )}
      {problem && <p className="account-error" role="alert">{problem}</p>}
      {(actionError || store.error) && <p className="account-error" role="alert">{redact(actionError || store.error)}</p>}
      {app.error && <p className="account-error" role="alert">{redact(localizeBackendMessage(app.error))}</p>}
      {app.default?.error && !problem && <p className="account-error" role="alert">{tr("默认 {0}", app.title)}: {redact(localizeBackendMessage(app.default.error))}</p>}
      {app.unknown_fields?.length > 0 && <p className="claude-profile-note" role="status">{tr("这个应用的账号文件里有本版本无法识别的内容（{0}），已原样保留，未作修改。", app.unknown_fields.join(", "))}</p>}
      {notice && <p className="claude-profile-note" role="status">{notice}</p>}
      {!running && <p className="claude-profile-note">{tr("启动 Cage 环境后可添加和打开账号。")}</p>}
      {lastSwitch && <p className="claude-profile-note" role="status">{lastSwitch.reason === "manual"
        ? tr("最近一次手动接续：{0} → {1}（{2}）", named(lastSwitch.from), named(lastSwitch.to), timeLabel(lastSwitch.at))
        : tr("最近一次自动接续：{0} → {1}（{2}）", named(lastSwitch.from), named(lastSwitch.to), timeLabel(lastSwitch.at))}</p>}
      {app.command && <p className="claude-profile-note">{tr("终端命令")}: <code>{commandLine(app, `<${tr("账号名称")}>`)}</code>
        {app.command_shadowed && <> {tr("同名的 {0} 账号优先，所以这里要加 --app。", nativeProvider(registry?.agents).title)}</>}</p>}
      <div className="claude-profile-list" role="region" aria-label={tr("账号列表")} tabIndex={0}>
        {!app.desktop && detected && <DetectedCard app={app} view={detected} busy={busy} perform={perform} change={change} />}
        {accounts.length === 0 && !detected && <div className="claude-profile-empty"><p>{tr("尚未添加账号")}</p><small>{tr("每个账号用自己的窗口和目录，应用默认窗口的登录不受影响。")}</small></div>}
        {rows.map(row => {
          const account = row || original;
          if (!account) return (
          <DetectedCard key={detected.labelKey || detected.email} app={app} view={detected} busy={busy} perform={perform} change={change}
            onOpen={openDefault} configureDesktop={access.configure} renameDetected={store.renameDetected} />);
          return <AccountCard key={account.source === "default" ? "original" : account.id}
            onBrowser={onBrowser} access={access} actions={actions} app={app} account={account} pinned={pinned} busy={busy} perform={perform} change={change} proxySources={proxySources}
            onDesktop={(a) => a.source === "default" ? openDefault?.() : onDesktop?.(app.app, a.id)} onTerminal={openTerminal} onDelete={remove} />;
        })}
      </div>
    </section>
  );
}
