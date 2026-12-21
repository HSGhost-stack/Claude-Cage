import React, { useCallback, useEffect, useRef, useState } from "react";
import { ChevronDown } from "lucide-react";
import { api } from "./api";
import { AgentIcon } from "./agent-icon";
import { InlineSelect } from "./inline-select";
import { useTranslation } from "./interface-language.mjs";
import { AGENT_ACCOUNT_AUTO, AGENT_ACCOUNT_DEFAULT, agentAccountChoices, can, handoffRequest, handoffTargets, hasExactConversation, needsLaunchForm, terminalAgents, tokenStatsAgents, tokenUsageEndpoint } from "./agents.mjs";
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
      setCLI(value?.cli || { default: value?.agents?.find(item => item.builtin)?.id || "", disabled: [] });
      setAgents(value?.agents || []);
      return value?.agents || [];
    } catch {
      // A transient failure must not change the last known selection.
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

// A masked account title is already its number.
function accountOptionTitle(account) {
  const title = accountTitle(account);
  const number = account.number ? "#" + String(account.number).padStart(2, "0") : "";
  return !number || number === title ? title : `${number} ${title}`;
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
    : accountOptionTitle(choice.account) + (choice.ready ? "" : " · " + tr("需要登录"));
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

// Pick the user's preferred agent if it reports usage, otherwise the first
// enabled provider. Disabled providers remain available for past statistics.
export function AgentTokenUsage({ onConfirm }) {
  const tr = useTranslation();
  const { agents, cli } = useAgents(true);
  const providers = tokenStatsAgents(agents);
  const [chosen, setChosen] = useState("");
  const agent = providers.find(item => item.id === (chosen || cli.default)) ||
    providers.find(item => !cli.disabled.includes(item.id)) || providers[0];
  if (!agent) return null;
  const header = providers.length > 1 && (
    <div className="token-segments" role="group" aria-label={tr("统计对象")}>
      {providers.map(entry => (
        <button type="button" key={entry.id} aria-pressed={agent.id === entry.id} onClick={() => setChosen(entry.id)}>{entry.title}</button>
      ))}
    </div>
  );
  return <TokenUsagePanel key={agent.id} onConfirm={onConfirm} header={header || null}
    endpoint={tokenUsageEndpoint(agent)} agentTitle={agent.title} builtin={agent.builtin} />;
}

// AgentHandoff continues an agent tab's conversation as another account,
// where the agent's accounts plugin can move a conversation: the plugin
// copies it to the chosen account, and a new terminal opens there on it.
// The terminal it came from, and its account's history, stay as they are.
export function AgentHandoff({ tab, agent, apps, onMoved, dialog = false, accountLabel }) {
  const tr = useTranslation();
  const root = useRef(null);
  const [open, setOpen] = useState(false);
  const [target, setTarget] = useState("");
  const [confirmed, setConfirmed] = useState("");
  const [selection, setSelection] = useState(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => {
    if (!open) {
      setConfirmed("");
      setSelection(null);
      setError("");
      return;
    }
    // Show the reader's current title next to the bound ID. Do not use the
    // terminal's display name or a different record from the same project.
    const controller = new AbortController();
    const { signal } = controller;
    const account = tab.agent_account_source === AGENT_ACCOUNT_DEFAULT ? AGENT_ACCOUNT_DEFAULT : tab.agent_account_id;
    api("/conversations?workspace=" + encodeURIComponent(tab.workspace), undefined, undefined, {}, { signal })
      .then(value => {
        if (signal.aborted) return;
        const row = value.conversations?.find(item => item.agent === tab.agent && item.account === account &&
          item.id === tab.conversation && item.source === tab.source && item.workspace === tab.workspace);
        setSelection(row || { missing: true });
      })
      .catch(e => { if (!signal.aborted) setError(e.message); });
    const dismiss = (event) => { if (!root.current?.contains(event.target)) setOpen(false); };
    const onKey = (event) => { if (event.key === "Escape") { event.stopPropagation(); setOpen(false); } };
    document.addEventListener("pointerdown", dismiss);
    document.addEventListener("keydown", onKey);
    return () => {
      controller.abort();
      document.removeEventListener("pointerdown", dismiss);
      document.removeEventListener("keydown", onKey);
    };
  }, [open, tab?.workspace, tab?.agent, tab?.agent_account_id, tab?.agent_account_source, tab?.conversation, tab?.source]);
  if (!hasExactConversation(tab) || !can(agent, "handoff_by_id")) {
    return dialog ? <p role="status">{tr("无可用账号")}</p> : null;
  }
  const targets = handoffTargets(tab, apps);
  if (!dialog && !targets.length) return null;
  const ready = dialog || (selection && !selection.running && !selection.missing);
  const chosen = targets.some((account) => account.id === target) ? target : targets[0]?.id || "";
  const move = async () => {
    const body = handoffRequest(tab, chosen);
    if (!ready || busy || !body || confirmed !== chosen) return;
    setBusy(true); setError("");
    try {
      const result = await api("/app-accounts", body);
      setOpen(false); setConfirmed("");
      onMoved?.(result);
    } catch (e) { setError(e.message); } finally { setBusy(false); }
  };
  return (
    <section ref={root} className={dialog ? "session-account" : "session-account session-account--inline"} aria-label={tr("会话账号")}>
      {!dialog && <button type="button" className="session-account-pill" aria-expanded={open} onClick={() => setOpen((value) => !value)}>
        <span className="session-account-name">{tr("用其他账号继续")}</span><ChevronDown size={13} aria-hidden="true" />
      </button>}
      {(dialog || open) && <div className="session-account-options">
        {dialog ? <div className="handoff-summary">
          <strong>{tab.title || tr("新会话")}</strong>
          <p>{[agent.title, accountLabel(tab.agent, tab.agent_account_id, tab.accountTitle)].filter(Boolean).join(" · ")}</p>
        </div> : <div className="terminal-handoff-summary">
          <p>{tr("打开终端时选择的会话")}</p>
          {selection?.title && <strong>{selection.title}</strong>}
          <p><bdi>{tab.conversation}</bdi></p>
          {!selection && !error && <p role="status">{tr("正在读取会话…")}</p>}
          {selection?.missing && <p role="alert">{tr("原终端正在处理其他任务或会话已变化，请检查原终端。")}</p>}
          {selection?.running && <p role="status">{tr("会话正在运行")}</p>}
        </div>}
        <label>{tr("接续账号")}<InlineSelect aria-label={tr("接续账号")} value={chosen} disabled={!ready || busy || !targets.length}
          onValueChange={(value) => { setTarget(value); setConfirmed(""); }}>
          {targets.length ? targets.map((account) => <option key={account.id} value={account.id}>{accountOptionTitle(account)}</option>)
            : <option value="">{tr("无可用账号")}</option>}
        </InlineSelect></label>
        <p>{tr("在所选账号下打开一个新终端并接着这段对话，原终端和原账号的历史保留不动。")}</p>
        <label className="check-line"><input type="checkbox" checked={confirmed === chosen && !!chosen} disabled={!ready || busy || !chosen} onChange={(event) => setConfirmed(event.target.checked ? chosen : "")} />{tr("允许将此会话历史交给所选账号")}</label>
        <button type="button" className={dialog ? "primary" : undefined} disabled={!ready || busy || !chosen || confirmed !== chosen} onClick={move}>{busy ? tr("正在交接…") : tr("用所选账号继续")}</button>
        {error && <p role="alert">{tr(error)}</p>}
      </div>}
    </section>
  );
}
