import React, { useState } from "react";
import { InlineSelect } from "./inline-select";
import { useTranslation } from "./interface-language.mjs";
import { configurableAgents, agentPreference, editAgentPreference } from "./agent-preferences.mjs";

export function AgentPreferences({ registry, defaultAgent, current, draft, update }) {
  const tr = useTranslation();
  const [selected, setSelected] = useState("");
  const agents = configurableAgents(registry, current);
  const agent = agents.find(entry => entry.id === (selected || defaultAgent)) || agents[0];
  if (!agent) return null;
  const { command, privateLogin, hasLogin } = agentPreference(agent, draft);
  const change = (field, value) => update(...editAgentPreference(agent, draft, field, value));
  return <div className="settings-card">
    <div className="settings-row">
      <div className="settings-row-copy"><strong>Agent</strong></div>
      {agents.length > 1
        ? <InlineSelect inline aria-label="Agent" value={agent.id} onValueChange={setSelected}>
          {agents.map(entry => <option key={entry.id} value={entry.id}>{entry.title}</option>)}
        </InlineSelect>
        : <span>{agent.title}</span>}
    </div>
    {agent.terminal && <div className="settings-row">
      <div className="settings-row-copy"><strong>{tr("终端启动命令")}</strong></div>
      <div className="settings-row-control settings-row-control--wide">
        <input className="settings-mono-input" aria-label={tr("终端启动命令")}
          value={command} onChange={event => change("command", event.target.value)}
          placeholder={agent.terminal.command || agent.command} maxLength={4096} spellCheck="false" autoComplete="off" />
      </div>
    </div>}
    {hasLogin && <label className="settings-row settings-switch-row">
      <span className="settings-row-copy">
        <strong>{tr("使用无痕标签页登录")}</strong>
        <small>{tr("每次授权使用独立的浏览器会话。关闭后可复用登录状态。")}</small>
      </span>
      <input type="checkbox" role="switch" checked={privateLogin}
        onChange={event => change("reuse_login", !event.target.checked)} />
    </label>}
  </div>;
}
