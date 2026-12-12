import React, { useEffect, useState } from "react";
import { ChevronDown, ChevronRight, Monitor, RefreshCw, SquareTerminal, UserRound } from "lucide-react";
import { api } from "./api";
import { useTranslation } from "./interface-language.mjs";
import { InlineSelect } from "./inline-select";
import { availableDefault, providerRows, updateCLI } from "./cli-settings.mjs";
import { sessionCatalog, visibilityKey } from "./session-visibility.mjs";
import "./session-settings.css";

function SourceVisibility({ group, visibility, account, label }) {
  const tr = useTranslation();
  const { id, title, kinds } = group;
  return ["cli", "desktop"].map(kind => {
    if (!kinds.has(kind)) return <td key={kind}>—</td>;
    const key = visibilityKey(id, kind, account);
    const parentHidden = account != null && visibility.hidden.has(visibilityKey(id, kind));
    const name = [title, label, kind === "cli" ? "CLI" : tr("桌面版")].filter(Boolean).join(" · ");
    return <td key={kind} className="settings-switch-row">
      <input type="checkbox" role="switch" aria-label={tr("显示{0}", name)}
        checked={!parentHidden && !visibility.hidden.has(key)} disabled={parentHidden}
        onChange={event => visibility.change(key, event.target.checked)} />
    </td>;
  });
}

function AgentVisibility({ group, visibility }) {
  const tr = useTranslation();
  const [open, setOpen] = useState(false);
  const { accounts, title } = group;
  const Chevron = open ? ChevronDown : ChevronRight;
  return <tbody>
    <tr>
      <th scope="row">{accounts.length ?
        <button type="button" aria-expanded={open} onClick={() => setOpen(value => !value)}>
          <Chevron size={15} aria-hidden="true" /><span>{title}</span><small>{tr("{0} 个账号", accounts.length)}</small>
        </button> : <span className="session-agent-name">{title}</span>}
      </th>
      <SourceVisibility group={group} visibility={visibility} />
    </tr>
    {open && accounts.map(([id, name]) => {
      const label = name || (id === "default" ? tr("默认账号") : id);
      return <tr key={id} className="session-account-row">
        <th scope="row"><span title={label}><UserRound size={14} aria-hidden="true" /><bdi>{label}</bdi></span></th>
        <SourceVisibility group={group} visibility={visibility} account={id} label={label} />
      </tr>;
    })}
  </tbody>;
}

function AgentProviders({ agents }) {
  const tr = useTranslation();
  const rows = providerRows(agents);
  if (!rows.length) return null;
  const names = { terminal: "CLI", accounts: tr("账户"), sessions: tr("会话管理"), desktop: tr("桌面版"), project_search: tr("项目搜索"), command: tr("命令") };
  const status = { adapter_stopped: tr("未运行"), app_missing: tr("未安装"), duplicate_app: tr("未选择"), duplicate_command: tr("不可用") };
  return <details className="session-providers">
    <summary>{tr("插件")} · {tr("来源")}</summary>
    {rows.map(({ agent, capability, plugin, code }, index) => <div key={index}>
      <span>{agent} · {names[capability] || capability}</span>
      <bdi>{plugin || tr("内置")}</bdi>
      <span>{code ? status[code] || tr("不可用") : tr("已选择")}</span>
    </div>)}
  </details>;
}

export function SessionSettings({ model = {} }) {
  const tr = useTranslation();
  const [catalog, setCatalog] = useState(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const load = async () => {
    setBusy(true);
    setError("");
    try { setCatalog(await api("/agents")); }
    catch (failure) { setError(failure.message); }
    finally { setBusy(false); }
  };
  useEffect(() => { void load(); }, []);
  const groups = sessionCatalog({ ...model, agents: catalog?.agents });
  const cli = catalog?.cli;
  const agents = (catalog?.agents || []).filter(agent => agent.terminal);
  const available = agents.filter(agent => !agent.problem && !cli?.disabled.includes(agent.id));
  const current = availableDefault(agents, cli);
  const save = async next => {
    setBusy(true);
    setError("");
    try {
      const saved = await api("/agents/cli-preferences", next);
      setCatalog(previous => ({ ...previous, cli: saved }));
      window.dispatchEvent(new CustomEvent("cage-cli-changed", { detail: saved }));
    } catch (failure) { setError(failure.message); }
    finally { setBusy(false); }
  };
  return <>
    <div className="section-title">
      <div className="session-heading">
        <h3>{tr("会话管理")}</h3>
        <button type="button" className="secondary" disabled={busy} onClick={() => { void load(); model.refresh?.(); }}>
          <RefreshCw size={15} className={busy ? "spin" : undefined} />{tr("刷新")}
        </button>
      </div>
      <p>{tr("选择在本机项目侧栏显示的会话。隐藏不会删除记录，已打开的终端仍会显示。")}</p>
    </div>
    {model.visibility && <div className="settings-card">
      <table className="session-matrix" aria-label={tr("会话筛选")}>
        <thead><tr>
          <th scope="col">{tr("来源")}</th>
          <th scope="col"><SquareTerminal size={14} aria-hidden="true" />CLI</th>
          <th scope="col"><Monitor size={14} aria-hidden="true" />{tr("桌面版")}</th>
        </tr></thead>
        {groups.map(group => <AgentVisibility key={group.id} group={group} visibility={model.visibility} />)}
      </table>
    </div>}
    {model.visibility?.failed && <p role="alert">{tr("保存失败")}</p>}
    <div className="session-launch-heading">
      <h4>{tr("新会话")}</h4>
      <p>{tr("更改立即生效，适用于当前环境和已配对的手机。停用只影响新建会话，已有会话会保留。")}</p>
    </div>
    <div className="settings-card">
      <div className="settings-row">
        <div className="settings-row-copy"><strong>{tr("默认 CLI")}</strong>
          <small>{tr("点击项目旁的加号直接启动。手机会将它排在前面。")}</small></div>
        {cli && <InlineSelect inline aria-label={tr("默认 CLI")} disabled={busy}
          value={current} onValueChange={id => save({ ...cli, default: id })}>
          <option value="">{tr("每次选择")}</option>
          {available.map(agent => <option key={agent.id} value={agent.id}>{agent.title}</option>)}
        </InlineSelect>}
      </div>
      {cli?.default && !current && <p className="field-help">{tr("原默认 CLI 已不可用，请重新选择。")}</p>}
      {cli && agents.map(agent => <label className="settings-row settings-switch-row" key={agent.id}>
        <span className="settings-row-copy">
          <strong>{agent.title}{current === agent.id && " · " + tr("默认")}</strong>
          <small>{agent.problem || agent.npm || (agent.builtin ? tr("内置") : agent.source || agent.desktop_plugin || agent.command)}</small>
        </span>
        <input type="checkbox" role="switch" disabled={busy || Boolean(agent.problem)}
          aria-label={tr("启用 {0} CLI", agent.title)}
          checked={!agent.problem && !cli.disabled.includes(agent.id)}
          onChange={event => save(updateCLI(agents, cli, agent.id, event.target.checked))} />
      </label>)}
      <div className="settings-row">
        <div className="settings-row-copy"><strong>{tr("更多 CLI")}</strong>
          <small>{tr("可在插件市场安装新的 CLI，在插件页更新或卸载。首次启动时可能需要下载程序。")}</small></div>
      </div>
    </div>
    <AgentProviders agents={catalog?.agents} />
    {catalog && !cli && <p role="status">{tr("请先更新当前环境的 Cage，才能管理 CLI。")}</p>}
    {error && <p role="alert">{error}</p>}
  </>;
}
