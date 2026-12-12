import React, { useCallback, useEffect, useRef, useState } from "react";
import { ChevronDown } from "lucide-react";
import { api } from "./api";
import { AgentIcon } from "./agent-icon";
import { InlineSelect } from "./inline-select";
import { useTranslation } from "./interface-language.mjs";
import { AGENT_ACCOUNT_AUTO, AGENT_ACCOUNT_DEFAULT, agentAccountChoices, can, handoffRequest, handoffTargets, needsLaunchForm, terminalAgents, tokenStatsAgents, tokenUsageEndpoint } from "./agents.mjs";
import { accountTitle } from "./app-accounts-state.mjs";
import { TokenUsagePanel } from "./token-usage.jsx";
import "./session-account.css";

// The agents besides Claude, in the places Claude has: the terminal menu's
// entries and the form that starts one. All of it is drawn from the list
// GET /api/agents gives, so an agent a plugin declares shows up here with
// no change to the interface.

// useAgents reads the agent list, again when the environment starts and
// once a minute while the window shows, as the account lists are read.
export function useAgents(running) {
  const [agents, setAgents] = useState(null);
  const [cli, setCLI] = useState({ default: "", disabled: [] });
  const revision = useRef(0);
  const load = useCallback(async () => {
    try {
      const request = ++revision.current;
      const value = await api("/agents");
      if (request !== revision.current) return null;
      setCLI(value?.cli || { default: "claude", disabled: [] });
      setAgents(value?.agents || []);
      return value?.agents || [];
    } catch {
      // An older or unreachable workbench: only Claude's own entry shows.
      return null;
    }
  }, []);
  useEffect(() => {
    void load();
    const timer = setInterval(() => { if (!document.hidden) void load(); }, 60_000);
    const changed = event => {
      revision.current++;
      setCLI(event.detail);
      void load();
    };
    window.addEventListener("cage-cli-changed", changed);
    return () => { clearInterval(timer); window.removeEventListener("cage-cli-changed", changed); };
  }, [load, running]);
  return { agents, cli, terminal: terminalAgents(agents).filter(a => !cli.disabled.includes(a.id)), load };
}

// AgentMenuItems are the terminal menu's entries of the declared agents,
// after Claude's. An agent with nothing to choose starts at once, with the
// application's own sign-in; the others open the launch form.
export function AgentMenuItems({ agents, apps, disabled, onStart, onConfigure }) {
  const tr = useTranslation();
  return (agents || []).map((agent) => (
    <button key={agent.id} role="menuitem" disabled={disabled}
      onClick={() => needsLaunchForm(agent, apps) ? onConfigure(agent) : onStart({ agent: agent.id, account: AGENT_ACCOUNT_DEFAULT })}>
      <AgentIcon />{tr("{0} 终端", agent.title)}
    </button>
  ));
}

// AgentLaunchForm chooses what an agent's terminal starts with: the
// account, when the agent has several, and whether to continue the
// folder's last conversation, when its program can.
export function AgentLaunchForm({ menuRef, agent, apps, busy, onStart }) {
  const tr = useTranslation();
  const choices = agentAccountChoices(agent, apps);
  const [account, setAccount] = useState("");
  const [resume, setResume] = useState(false);
  // Until the user picks, and when the picked account leaves the list
  // under the open form, the first choice stands: the scheduling's pick
  // when there are accounts, else the application's own sign-in.
  const chosen = choices.some((choice) => choice.value === account) ? account : choices[0]?.value || AGENT_ACCOUNT_DEFAULT;
  const name = (choice) => choice.kind === "auto" ? tr("自动选择账号")
    : choice.kind === "default" ? tr("默认 {0}", agent.title)
    : `#${String(choice.account.number).padStart(2, "0")} ${choice.title}${choice.ready ? "" : " · " + tr("需要登录")}`;
  return (
    <div ref={menuRef} id="terminal-create-menu" className="terminal-create-menu terminal-create-form"
      role="group" aria-label={tr("{0} 终端", agent.title)}>
      {choices.length > 1 ? <label>{tr("启动账号")}
        <InlineSelect inline aria-label={tr("启动账号")} value={chosen} disabled={busy} onValueChange={setAccount}>
          {choices.map((choice) => <option key={choice.value} value={choice.value}>{name(choice)}</option>)}
        </InlineSelect>
      </label> : <strong>{tr("{0} 终端", agent.title)}</strong>}
      {agent.terminal?.resume && <label className="check-line"><input type="checkbox" checked={resume} disabled={busy}
        onChange={(event) => setResume(event.target.checked)} />{tr("继续上次对话")}</label>}
      <button className="primary" disabled={busy}
        onClick={() => onStart({ agent: agent.id, account: chosen === AGENT_ACCOUNT_AUTO ? "" : chosen, resume })}>{tr("打开终端")}</button>
    </div>
  );
}

// AgentTokenUsage is the token record of the account page: Claude's, and
// that of every agent whose accounts plugin reads its counts, one at a
// time. With no such agent it is Claude's panel as it always was.
export function AgentTokenUsage({ onConfirm }) {
  const tr = useTranslation();
  const { agents } = useAgents(true);
  const others = tokenStatsAgents(agents);
  const [chosen, setChosen] = useState("");
  const agent = others.find((entry) => entry.id === chosen);
  const header = others.length > 0 && (
    <div className="token-segments" role="group" aria-label={tr("统计对象")}>
      <button type="button" aria-pressed={!agent} onClick={() => setChosen("")}>Claude</button>
      {others.map((entry) => (
        <button type="button" key={entry.id} aria-pressed={agent?.id === entry.id} onClick={() => setChosen(entry.id)}>{entry.title}</button>
      ))}
    </div>
  );
  return <TokenUsagePanel key={agent?.id || ""} onConfirm={onConfirm} header={header || null}
    endpoint={tokenUsageEndpoint(agent)} agentTitle={agent?.title || ""} />;
}

// AgentHandoff continues an agent tab's conversation as another account,
// where the agent's accounts plugin can move a conversation: the plugin
// copies it to the chosen account, and a new terminal opens there on it.
// The terminal it came from, and its account's history, stay as they are.
export function AgentHandoff({ tab, agent, apps, onMoved }) {
  const tr = useTranslation();
  const root = useRef(null);
  const [open, setOpen] = useState(false);
  const [target, setTarget] = useState("");
  const [confirmed, setConfirmed] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => {
    if (!open) return;
    const dismiss = (event) => { if (!root.current?.contains(event.target)) setOpen(false); };
    const onKey = (event) => { if (event.key === "Escape") { event.stopPropagation(); setOpen(false); } };
    document.addEventListener("pointerdown", dismiss);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("pointerdown", dismiss);
      document.removeEventListener("keydown", onKey);
    };
  }, [open]);
  if (!tab || !can(agent, "handoff")) return null;
  const targets = handoffTargets(tab, apps);
  const chosen = targets.some((account) => account.id === target) ? target : targets[0]?.id || "";
  const move = async () => {
    if (busy || !chosen) return;
    setBusy(true); setError("");
    try {
      const result = await api("/app-accounts", handoffRequest(tab, chosen));
      setOpen(false); setConfirmed(false);
      onMoved?.(result);
    } catch (e) { setError(e.message); } finally { setBusy(false); }
  };
  return (
    <section ref={root} className="session-account session-account--inline" aria-label={tr("会话账号")}>
      <button type="button" className="session-account-pill" aria-expanded={open} onClick={() => setOpen((value) => !value)}>
        <span className="session-account-name">{tr("用其他账号继续")}</span><ChevronDown size={13} aria-hidden="true" />
      </button>
      {open && <div className="session-account-options">
        <label>{tr("接续账号")}<InlineSelect aria-label={tr("接续账号")} value={chosen} disabled={busy || !targets.length}
          onValueChange={(value) => { setTarget(value); setConfirmed(false); }}>
          {targets.length ? targets.map((account) => <option key={account.id} value={account.id}>{`#${account.number} ${accountTitle(account)}`}</option>)
            : <option value="">{tr("无可用账号")}</option>}
        </InlineSelect></label>
        <p>{tr("在所选账号下打开一个新终端并接着这段对话，原终端和原账号的历史保留不动。")}</p>
        <label className="check-line"><input type="checkbox" checked={confirmed} disabled={!chosen} onChange={(event) => setConfirmed(event.target.checked)} />{tr("允许将此会话历史交给所选账号")}</label>
        <button type="button" disabled={busy || !chosen || !confirmed} onClick={move}>{busy ? tr("正在交接…") : tr("用所选账号继续")}</button>
        {error && <p role="alert">{tr(error)}</p>}
      </div>}
    </section>
  );
}
