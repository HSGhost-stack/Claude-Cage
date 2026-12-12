import React, { useEffect, useState } from "react";
import { RefreshCw } from "lucide-react";
import { api } from "./api";
import { useTranslation } from "./interface-language.mjs";
import { InlineSelect } from "./inline-select";
import { availableDefault, updateCLI } from "./cli-settings.mjs";

export function CLISettings() {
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
      <h3>{tr("CLI 管理")}</h3>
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
        <button type="button" className="secondary" disabled={busy} onClick={load}><RefreshCw size={15} /> {tr("刷新")}</button>
      </div>
    </div>
    {catalog && !cli && <p role="status">{tr("请先更新当前环境的 Cage，才能管理 CLI。")}</p>}
    {error && <p role="alert">{error}</p>}
  </>;
}
