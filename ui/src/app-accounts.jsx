import React, { useCallback, useEffect, useRef, useState } from "react";
import { ArrowDown, ArrowUp, Monitor, Pencil, Plus, RefreshCw, SlidersHorizontal, TerminalSquare, Trash2, UsersRound } from "lucide-react";
import { api } from "./api";
import { InlineSelect } from "./inline-select";
import { DesktopPane } from "./account-desktops";
import { localizeBackendMessage } from "./backend-message.mjs";
import { activeInterfaceLanguage, useTranslation } from "./interface-language.mjs";
import { accountTitle, commandLine, moved, pluginApps, refreshDue, windowRows } from "./app-accounts-state.mjs";
import "./claude-accounts.css";
import "./app-accounts.css";

// Item 7: the accounts of apps that plugins add (Codex, Antigravity, ...).
// Claude's accounts keep their own panel; these use the generic one, fed
// by /api/app-accounts. Every account runs with a home folder of its own;
// the app's default window keeps its own sign-in and is not listed here.

export function useAppAccounts(running) {
  const [apps, setApps] = useState(null);
  const [error, setError] = useState("");
  const load = useCallback(async () => {
    try {
      const value = await api("/app-accounts");
      setApps(value?.apps || []);
      setError("");
      return value?.apps || [];
    } catch (e) {
      setError(localizeBackendMessage(e.message));
      return null;
    }
  }, []);
  const change = useCallback(async (body) => {
    const reply = await api("/app-accounts", body);
    await load();
    return reply;
  }, [load]);
  useEffect(() => {
    void load();
    const timer = setInterval(() => { if (!document.hidden) void load(); }, 60_000);
    return () => clearInterval(timer);
  }, [load, running]);
  return { apps, plugins: pluginApps(apps), error, load, change };
}

export function AppAccountsNav({ apps, selected, onOpen }) {
  const tr = useTranslation();
  return (apps || []).map((app) => (
    <button key={app.app} className={`sidebar-link ${selected === app.app ? "selected" : ""}`}
      aria-current={selected === app.app ? "page" : undefined} onClick={() => onOpen(app.app)}>
      <UsersRound size={17} />{tr("{0} 账号", app.title)}
    </button>
  ));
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

function Readings({ account }) {
  const tr = useTranslation();
  const now = Math.floor(Date.now() / 1000);
  const rows = windowRows(account, now);
  if (!rows.length) return <small className="claude-profile-note">{tr("暂无额度信息")}</small>;
  return (
    <ul className="app-account-readings">
      {rows.map((row) => (
        <li key={row.kind + ":" + row.key} className={row.stale ? "stale" : ""}>
          <span className="app-account-reading-label">{row.label}{row.current ? " ·" : ""}</span>
          <span className="app-account-reading-bar" aria-hidden="true"><span style={{ width: `${row.remaining}%` }} /></span>
          <span>{tr("剩余 {0}%", Math.round(row.remaining))}</span>
          <small>{row.resetsAt ? tr("{0} 重置", timeLabel(row.resetsAt)) : tr("重置时间未知")}{row.stale ? " · " + tr("历史读数") : ""}</small>
        </li>
      ))}
    </ul>
  );
}

function AccountCard({ app, account, index, total, busy, perform, change, onDesktop, onTerminal, onDelete, desktopOpen }) {
  const tr = useTranslation();
  const [editing, setEditing] = useState(false);
  const [label, setLabel] = useState(account.label || "");
  const [name, setName] = useState(account.name || "");
  const [group, setGroup] = useState(account.handoff_group || "");
  const title = accountTitle(account);
  const save = () => perform(async () => {
    await change({ app: app.app, action: "update", id: account.id, label, name, handoff_group: group });
    setEditing(false);
  });
  const move = (delta) => {
    const order = moved(app.accounts, account.id, delta);
    if (order) perform(() => change({ app: app.app, action: "update", order }));
  };
  return (
    <article className="claude-profile-card app-account-card">
      <header className="app-account-card-header">
        <span className="app-account-number">#{account.number}</span>
        <strong>{title}</strong>
        <span className={`app-account-status ${account.status}`}>{statusText(account.status, tr)}</span>
        {account.email && account.email !== title && <small>{account.email}</small>}
        {account.plan && <small>{account.plan}</small>}
      </header>
      <Readings account={account} />
      {(account.notices || []).map((notice, i) => <p key={i} className="claude-profile-note" role="status">{noticeText(notice, tr)}</p>)}
      {editing ? (
        <form className="app-account-edit" onSubmit={(e) => { e.preventDefault(); save(); }}>
          <label>{tr("账号备注")}<input value={label} maxLength={40} onChange={(e) => setLabel(e.target.value)} /></label>
          <label>{tr("账号命令名")}<input value={name} maxLength={64} onChange={(e) => setName(e.target.value)} /></label>
          <label>{tr("接续分组")}<input value={group} maxLength={40} aria-label={tr("{0} 的接续分组", title)} onChange={(e) => setGroup(e.target.value)} /></label>
          <div><button className="primary" disabled={busy}>{tr("保存")}</button><button type="button" onClick={() => setEditing(false)}>{tr("取消")}</button></div>
        </form>
      ) : (
        <div className="app-account-meta">
          {account.handoff_group ? <small>{tr("接续分组")}：{account.handoff_group}</small> : <small>{tr("未分组，不跨账号接续")}</small>}
          {app.command && account.name && <code>{commandLine(app, account.name)}</code>}
        </div>
      )}
      <div className="app-account-actions">
        <label className="app-account-toggle"><input type="checkbox" checked={account.enabled} disabled={busy}
          onChange={(e) => perform(() => change({ app: app.app, action: "update", id: account.id, enabled: e.target.checked }))} />{tr("参与自动分配")}</label>
        {app.desktop && <button disabled={busy || !!app.problem} onClick={() => onDesktop(account)} aria-pressed={desktopOpen}><Monitor size={14} />{tr("打开应用")}</button>}
        {app.cli && <button disabled={busy || !!app.problem} onClick={() => onTerminal(account)}><TerminalSquare size={14} />{tr("打开终端")}</button>}
        <button disabled={busy || !!app.problem} aria-label={tr("刷新")} title={tr("刷新")}
          onClick={() => perform(() => change({ app: app.app, action: "refresh", id: account.id }))}><RefreshCw size={14} /></button>
        <button disabled={busy} aria-label={tr("重命名")} title={tr("重命名")} onClick={() => setEditing(!editing)}><Pencil size={14} /></button>
        <button disabled={busy || index === 0} aria-label={tr("上移")} title={tr("上移")} onClick={() => move(-1)}><ArrowUp size={14} /></button>
        <button disabled={busy || index === total - 1} aria-label={tr("下移")} title={tr("下移")} onClick={() => move(1)}><ArrowDown size={14} /></button>
        <button disabled={busy} aria-label={tr("删除账号")} title={tr("删除账号")} onClick={(e) => onDelete(account, e.currentTarget)}><Trash2 size={14} /></button>
      </div>
    </article>
  );
}

// AppAccountDesktop shows an account's own window of the app.
function AppAccountDesktop({ app, account, visible, keyboard, systemClipboard, onStatus, onFallback, onClose }) {
  const tr = useTranslation();
  const path = `/app-accounts/${encodeURIComponent(app.app)}/${encodeURIComponent(account.id)}/desktop`;
  const [state, setState] = useState(null);
  const [error, setError] = useState("");
  useEffect(() => {
    let disposed = false, timer;
    const poll = async () => {
      try {
        const value = await api(path + "/status");
        if (!disposed) { setState(value); setError(""); }
      } catch (e) {
        if (!disposed) setError(localizeBackendMessage(e.message));
      }
      if (!disposed) timer = setTimeout(poll, state?.busy ? 800 : 4000);
    };
    void poll();
    return () => { disposed = true; clearTimeout(timer); };
  }, [path]);
  const run = async (action) => {
    try {
      await api(`${path}/${action}`, {});
      setState((prev) => prev ? { ...prev, busy: true } : prev);
    } catch (e) {
      setError(localizeBackendMessage(e.message));
    }
  };
  const title = tr("{0} · {1}", app.title, accountTitle(account));
  return (
    <section className="app-account-desktop" aria-label={title}>
      <header><strong>{title}</strong><button onClick={onClose}>{tr("关闭")}</button></header>
      {error && <p className="account-error" role="alert">{error}</p>}
      {state?.error && <p className="account-error" role="alert">{localizeBackendMessage(state.error)}</p>}
      {state?.running ? (
        <div className="account-desktop-panes">
          <DesktopPane account={{ id: state.id, label: title }} path={path} heading={title} showHeader={false}
            inputLabel={tr("{0} 输入", title)} closeLabel="关闭应用" visible={visible} windowVisible={visible} focused onFocus={() => {}}
            keyboard={keyboard} systemClipboard={systemClipboard} onStatus={onStatus} onFallback={onFallback} onControl={() => {}}
            busy={Boolean(state.busy)} close={() => run("stop")} />
        </div>
      ) : (
        <div className="desktop-empty">
          <Monitor size={32} />
          <p>{state?.busy ? state.message || tr("查询中") : tr("每个账号用自己的窗口和目录，应用默认窗口的登录不受影响。")}</p>
          <button className="primary" disabled={!state || state.busy || !state.installed} onClick={() => run("start")}><Monitor size={16} />{tr("打开应用")}</button>
        </div>
      )}
    </section>
  );
}

export function AppAccountsPanel({ appId, store, running, onConfirm, onTerminal, visible = true, keyboard, systemClipboard = true, onStatus, onFallback }) {
  const tr = useTranslation();
  const app = (store.apps || []).find((entry) => entry.app === appId);
  const [busy, setBusy] = useState(false);
  const [actionError, setActionError] = useState("");
  const [notice, setNotice] = useState("");
  const [schedulingOpen, setSchedulingOpen] = useState(false);
  const [desktop, setDesktop] = useState("");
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
  useEffect(() => { setDesktop(""); setNotice(""); setActionError(""); }, [appId]);
  if (!app) return <p role="status">{store.apps === null ? tr("正在读取账号…") : tr("没有这个应用，或提供它的插件没有启用")}</p>;
  const accounts = app.accounts || [];
  const problem = problemText(app, tr);
  const add = () => perform(async () => {
    const reply = await store.change({ app: app.app, action: "add" });
    if (reply?.terminal) {
      onTerminal?.(reply.terminal);
    } else if (reply?.id) {
      setDesktop(reply.id);
      setNotice(tr("新账号的窗口正在打开，请在其中登录。"));
    }
  });
  const openTerminal = (account) => perform(async () => {
    const reply = await store.change({ app: app.app, action: "terminal", id: account.id });
    if (reply) onTerminal?.(reply);
  });
  const remove = async (account, anchor) => {
    if (!(await onConfirm({ title: tr("删除账号"), body: tr("{0} 的窗口会关闭，账号目录移到一旁保留 30 天。应用默认窗口的登录不受影响。", accountTitle(account)), confirm: tr("删除"), danger: true, anchor }))) return;
    await perform(() => store.change({ app: app.app, action: "delete", id: account.id }));
    if (desktop === account.id) setDesktop("");
  };
  const scheduling = app.scheduling || { mode: "balanced", switch_policy: "ask" };
  const setScheduling = (next) => perform(() => store.change({ app: app.app, action: "scheduling", scheduling: { ...scheduling, ...next } }));
  const lastSwitch = app.last_switch;
  const named = (id) => accountTitle(accounts.find((a) => a.id === id)) || id;
  const shown = accounts.find((a) => a.id === desktop);
  return (
    <section className="claude-profiles app-accounts" aria-label={tr("{0} 账号", app.title)}>
      <div className="claude-toolbar">
        <div className="claude-toolbar-title">
          <h4>{tr("账号列表")}<span>{accounts.length}</span></h4>
          {accounts.length > 0 && <small className="claude-toolbar-status">{accounts.filter((a) => a.enabled).length}{" " + tr("个启用调度")}</small>}
        </div>
        <div className="claude-toolbar-actions">
          <button type="button" className={`claude-scheduling-trigger ${schedulingOpen ? "open" : ""}`} aria-expanded={schedulingOpen} onClick={() => setSchedulingOpen(!schedulingOpen)}>
            <SlidersHorizontal size={14} /><span>{scheduling.mode === "sequential" ? tr("顺序优先") : tr("均衡分配")}</span>
          </button>
          <button className="primary" disabled={busy || !running || !!problem} onClick={add}><Plus size={15} />{tr("添加账号")}</button>
        </div>
      </div>
      {schedulingOpen && (
        <div className="claude-scheduling-card">
          <div className="claude-scheduling-grid">
            <label>{tr("新会话分配")}<InlineSelect inline aria-label={tr("新会话分配")} value={scheduling.mode} disabled={busy} onValueChange={(mode) => setScheduling({ mode })}>
              <option value="balanced">{tr("均衡分配")}</option><option value="sequential">{tr("按列表顺序优先")}</option>
            </InlineSelect></label>
            <label>{tr("新会话切换授权")}<InlineSelect inline aria-label={tr("新会话切换授权")} value={scheduling.switch_policy} disabled={busy} onValueChange={(switch_policy) => setScheduling({ switch_policy })}>
              <option value="ask">{tr("每次询问")}</option><option value="allow">{tr("额度耗尽后自动接续")}</option><option value="wait">{tr("始终等待原账号")}</option>
            </InlineSelect></label>
          </div>
          <label className="app-account-toggle"><input type="checkbox" checked={Boolean(scheduling.close_exhausted)} disabled={busy}
            onChange={(e) => setScheduling({ close_exhausted: e.target.checked })} />{tr("接续后关闭额度用完的账号窗口")}</label>
          <p className="claude-order-hint">{tr("只在额度读数确认用完时接续；旧读数、服务繁忙和其他错误都不会切换。")}</p>
        </div>
      )}
      {problem && <p className="account-error" role="alert">{problem}</p>}
      {(actionError || store.error) && <p className="account-error" role="alert">{actionError || store.error}</p>}
      {app.error && <p className="account-error" role="alert">{localizeBackendMessage(app.error)}</p>}
      {app.unknown_fields?.length > 0 && <p className="claude-profile-note" role="status">{tr("这个应用的账号文件里有本版本无法识别的内容（{0}），已原样保留，未作修改。", app.unknown_fields.join(", "))}</p>}
      {notice && <p className="claude-profile-note" role="status">{notice}</p>}
      {!running && <p className="claude-profile-note">{tr("启动 Cage 环境后可添加和打开账号。")}</p>}
      {lastSwitch && <p className="claude-profile-note" role="status">{tr("最近一次自动接续：{0} → {1}（{2}）", named(lastSwitch.from), named(lastSwitch.to), timeLabel(lastSwitch.at))}</p>}
      {app.command && <p className="claude-profile-note">{tr("终端命令")}: <code>{commandLine(app, `<${tr("账号名称")}>`)}</code>
        {app.command_shadowed && <> {tr("同名的 Claude 账号优先，所以这里要加 --app。")}</>}</p>}
      <div className="claude-profile-list" role="region" aria-label={tr("账号列表")} tabIndex={0}>
        {accounts.length === 0 && <div className="claude-profile-empty"><p>{tr("尚未添加账号")}</p><small>{tr("每个账号用自己的窗口和目录，应用默认窗口的登录不受影响。")}</small></div>}
        {accounts.map((account, index) => (
          <AccountCard key={account.id} app={app} account={account} index={index} total={accounts.length} busy={busy} perform={perform} change={store.change}
            desktopOpen={desktop === account.id} onDesktop={(a) => setDesktop(desktop === a.id ? "" : a.id)} onTerminal={openTerminal} onDelete={remove} />
        ))}
      </div>
      {shown && app.desktop && <AppAccountDesktop key={shown.id} app={app} account={shown} visible={visible} keyboard={keyboard} systemClipboard={systemClipboard}
        onStatus={onStatus} onFallback={onFallback} onClose={() => setDesktop("")} />}
    </section>
  );
}
