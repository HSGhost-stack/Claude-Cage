import { mobileBackendText, mobileText } from "./language.mjs";
import React, { useEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { ArrowUp, LoaderCircle, MessageSquare, Monitor, RefreshCw, Square, SquareTerminal } from "lucide-react";
import { accessDenied, mobileRequest } from "./transport.mjs";
import { MessageBody, ToolActivity, TranscriptContext } from "./transcript";
import { claudeGroups, continueOptions, conversationKey, conversationPath, isCLI, isHidden, isNewTarget, sourceGroups, sourceKey, sourceTitle } from "./agent-conversations.mjs";

// Another agent's conversations on the phone, the way Claude's are shown:
// listed under the agent by where they come from, and opened as a chat.
// The computer reads them through the plugin that knows the agent
// (/api/mobile/conversations); what the page can do to continue one is
// what the agent's source declares.

const statusLabels = {
  running: mobileText("正在运行"), queued: mobileText("消息已送达"), completed: mobileText("已完成"),
  failed: mobileText("运行失败"), stopped: mobileText("已停止"), interrupted: mobileText("运行中断"),
};

// ConversationRows lists one agent's conversations in a project.
export function ConversationRows({ agent, conversations, current, formatTime, onOpen }) {
  const { groups, headings } = sourceGroups(agent, conversations);
  return groups.map(group => <React.Fragment key={"source:" + agent.id + ":" + group.source.id}>
    {headings && <li className="agent-source-title"><span role="heading" aria-level="4">{group.source.title}</span></li>}
    {group.items.map(item => {
      const key = conversationKey(item);
      const detail = [item.account_title, formatTime?.(item.updated_at * 1000),
        item.also && mobileText("也在{0}中用过", sourceTitle(agent, item.also))].filter(Boolean).join(" · ");
      return <li key={key}>
        <button type="button" className="session-select agent-conversation-row" aria-current={key === current ? "page" : undefined} onClick={() => onOpen(item)}>
          {item.running ? <span className="status-light live" aria-label={mobileText("正在运行")} /> : <MessageSquare size={15} />}
          <span className="row-detail"><strong>{item.title || mobileText("未命名对话")}</strong>{detail && <small>{detail}</small>}</span>
        </button>
      </li>;
    })}
  </React.Fragment>);
}

// AgentConversation shows one conversation and, where its source allows,
// continues it.
export function AgentConversation({ target, agent, ready, visible, headerSlot, onDenied, onMissing, onOpenWeb, onTerminal, onDesktop, actions, workspace = "", onCreated }) {
  // A new conversation is an empty chat until its first message is sent;
  // the computer then names it and the page follows it (onCreated).
  const fresh = isNewTarget(target);
  const [view, setView] = useState(null);
  const [error, setError] = useState("");
  const [draft, setDraft] = useState("");
  const [busy, setBusy] = useState(false);
  const [reload, setReload] = useState(0);
  const token = useRef("");
  const fast = useRef(false);
  const retry = useRef(null);
  const [actionError, setActionError] = useState("");
  const update = next => {
    if (!next) return;
    fast.current = next.running && !next.notice && !next.turns?.at(-1)?.approval;
    token.current = next.token || "";
    setView(next);
  };
  const box = useRef(null);
  const follow = useRef(true);
  const path = conversationPath(target);
  const handlers = useRef({ onDenied, onMissing });
  handlers.current = { onDenied, onMissing };

  useEffect(() => {
    token.current = "";
    setView(fresh ? { source: target.source, can_send: true, turns: [], title: mobileText("新对话") } : null); setError("");
  }, [path, fresh, target.source]);
  useEffect(() => {
    if (!visible || fresh || busy || !ready) return undefined;
    const controller = new AbortController();
    let timer;
    const read = async () => {
      try {
        const known = token.current ? "?known=" + encodeURIComponent(token.current) : "";
        const next = await mobileRequest(path + known, { signal: controller.signal });
        if (controller.signal.aborted) return;
        update(next);
        setError("");
      } catch (failure) {
        if (controller.signal.aborted) return;
        if (accessDenied(failure)) { handlers.current.onDenied(failure); return; }
        if (failure.status === 404) { handlers.current.onMissing(); return; }
        fast.current = false;
        setError(failure.message);
      }
      timer = setTimeout(read, fast.current ? 650 : 3000);
    };
    void read();
    return () => { controller.abort(); clearTimeout(timer); };
  }, [path, visible, reload, fresh, busy, ready]);
  useEffect(() => {
    if (follow.current && box.current) box.current.scrollTop = box.current.scrollHeight;
  }, [view]);

  const options = continueOptions(agent, view);
  const last = view?.turns?.at(-1);
  const running = view?.running || last && (last.status === "running" || last.status === "queued");
  const act = async (action, body) => {
    setBusy(true); setActionError(""); setError("");
    try {
      const next = await mobileRequest(path + "/" + action, { body: fresh ? { ...body, workspace, source: target.source } : body });
      if (next && fresh && next.id) { onCreated?.({ agent: target.agent, account: target.account, id: next.id }); return true; }
      update(next);
      return true;
    } catch (failure) {
      if (accessDenied(failure)) onDenied(failure); else setActionError(failure.message);
      return false;
    } finally { setBusy(false); }
  };
  const send = async event => {
    event?.preventDefault();
    const text = draft.trim();
    if (!text || busy || !ready || !view?.can_send) return;
    // Reuse the id after a lost response so retrying cannot start a second turn.
    if (retry.current?.text !== text) retry.current = { request_id: crypto.randomUUID(), text };
    if (await act("send", retry.current)) { retry.current = null; setDraft(""); }
  };
  const context = useMemo(() => ({ sessionID: "", openWeb: onOpenWeb }), [onOpenWeb]);
  const account = agent?.accounts?.find(a => a.id === target.account);
  const subtitle = [agent?.title, sourceTitle(agent, view?.source || target.source),
    agent?.accounts?.length > 1 && (account?.title || target.account)].filter(Boolean).join(" · ");
  const title = view?.title || mobileText("对话");
  const header = <div className="chat-header chat-header--inline">
    <h1 title={title}>{title}</h1>
    {agent && <span className="agent-conversation-agent">{subtitle}</span>}
    {actions}
  </div>;
  return <>
    {headerSlot ? createPortal(header, headerSlot) : <section className="chat-header chat-header--bar">{header}</section>}
    {error && <div className="notice" role="alert">{mobileBackendText(error)}
      <button type="button" className="action secondary" onClick={() => setReload(n => n + 1)}><RefreshCw size={15} />{mobileText("重新读取")}</button></div>}
    {view?.notice && <div className="notice" role="status">{mobileBackendText(view.notice)}</div>}
    {view?.history_truncated && <p className="note">{mobileText("手机显示的历史已截断，完整内容保存在电脑上。")}</p>}
    <section className="transcript" ref={box} aria-label={mobileText("会话消息")} onScroll={event => {
      const node = event.currentTarget; follow.current = node.scrollHeight - node.scrollTop - node.clientHeight < 64;
    }}>
      {!view && !error && <div className="center-message"><LoaderCircle size={25} className="spin" /><strong>{mobileText("正在读取会话…")}</strong></div>}
      {fresh && !view?.turns?.length && <div className="center-message"><MessageSquare size={25} /><strong>{mobileText("发送第一条消息")}</strong>
        <p className="note">{mobileText("{0} 会在所选项目中处理你的请求。", agent?.title || "Agent")}</p></div>}
      <TranscriptContext.Provider value={context}>{view?.turns?.map(turn => <React.Fragment key={turn.id}>
        {turn.prompt && <article className="message user" aria-label={mobileText("你的消息")}><MessageBody text={turn.prompt} /></article>}
        <article className="message" aria-label={mobileText("回复")}>
          {turn.progress && <details className="agent-progress" open={turn.status === "running" && !turn.text}>
            <summary>{mobileText("处理进度")}</summary>
            <MessageBody text={turn.progress} />
          </details>}
          <ToolActivity tools={turn.tools} />
          {turn.text && <MessageBody text={turn.text} />}
          {turn.truncated && <p className="note">{mobileText("本轮输出超过记录上限，仅显示已保存的部分。")}</p>}
          {!turn.text && !turn.progress && (turn.status === "running" || turn.status === "queued") && !turn.approval && <p className="note">{mobileText("等待输出…")}</p>}
          {turn.approval?.id && turn === last && <section className="approval" aria-label={mobileText("工具审批")}>
            <h2>{mobileText("允许使用 {0}？", turn.approval.tool)}</h2>
            {turn.approval.preview && <p className="note">{mobileText("这里只显示部分内容，请在电脑上核对完整操作。")}</p>}
            <pre tabIndex={0}>{JSON.stringify(turn.approval.input ?? {}, null, 2)}</pre>
            <div className="approval-actions">
              <button type="button" className="action secondary" disabled={busy} onClick={() => act("respond", { approval_id: turn.approval.id, allow: false })}>{mobileText("拒绝")}</button>
              <button type="button" className="action primary" disabled={busy} onClick={() => act("respond", { approval_id: turn.approval.id, allow: true })}>{mobileText("允许一次")}</button>
            </div>
          </section>}
          {turn.error && <div className="turn-error">{turn.error}</div>}
          {["failed", "interrupted", "stopped"].includes(turn.status) && <p className="note">{statusLabels[turn.status]}</p>}
        </article>
      </React.Fragment>)}</TranscriptContext.Provider>
    </section>
    {!fresh && ((options.terminal && onTerminal) || (options.desktop && onDesktop)) && <div className="agent-continue" role="group" aria-label={mobileText("继续这段对话")}>
      {options.desktop && onDesktop && <button type="button" className="action secondary" disabled={!ready} onClick={() => onDesktop(view)}><Monitor size={16} />{mobileText("在桌面版里继续")}</button>}
      {options.terminal && onTerminal && !view?.running && <button type="button" className="action secondary" disabled={!ready} onClick={() => onTerminal(view)}><SquareTerminal size={16} />{mobileText("在终端里接着聊")}</button>}
    </div>}
    {actionError && <div role="alert" className="notice">{mobileBackendText(actionError)}</div>}
    {options.send && !view?.notice && <form className="compose" onSubmit={send}>
      <div className="composer-field">
        <textarea aria-label={mobileText("消息")} rows="1" value={draft} disabled={!ready || busy}
          placeholder={mobileText("给 {0} 发消息", agent?.title || "Agent")} onChange={event => setDraft(event.target.value)}
          onKeyDown={event => { if (event.key === "Enter" && !event.nativeEvent.isComposing && (event.ctrlKey || event.metaKey)) { event.preventDefault(); void send(); } }} />
        {running && view?.can_stop !== false && <button type="button" className="composer-action secondary" aria-label={mobileText("停止运行")} disabled={busy} onClick={() => act("stop", { request_id: crypto.randomUUID() })}><Square size={17} /></button>}
        <button type="submit" className="composer-action" aria-label={mobileText("发送")} disabled={!ready || busy || !draft.trim() || !view?.can_send}><ArrowUp size={21} /></button>
      </div>
    </form>}
  </>;
}

// DesktopChoice stands in for the message box of a Claude conversation that
// began in Claude Desktop: go on in the desktop window, or move it to a
// terminal (not while Claude Desktop runs it, so that two do not write it).
export function DesktopChoice({ ready, desktopRunning, onDesktop, onCLI }) {
  return <div className="agent-continue" role="group" aria-label={mobileText("继续这段对话")}>
    <p className="note">{desktopRunning ? mobileText("这段对话正在 Claude Desktop 中运行。") : mobileText("这段对话来自 Claude Desktop。")}</p>
    {onDesktop && <button type="button" className="action secondary" disabled={!ready} onClick={onDesktop}><Monitor size={16} />{mobileText("在桌面版里继续")}</button>}
    {!desktopRunning && <button type="button" className="action secondary" disabled={!ready} onClick={onCLI}><SquareTerminal size={16} />{mobileText("在 CLI 里接着聊")}</button>}
  </div>;
}

// ClaudeSessionRows lists a project's Claude conversations by where they
// began, the terminal's then Claude Desktop's, with headings only when
// both have some; renderRow draws one as the list always has.
export function ClaudeSessionRows({ sessions, renderRow }) {
  const { groups, headings } = claudeGroups(sessions);
  return groups.map(group => <React.Fragment key={"claude:" + group.id}>
    {headings && <li className="agent-source-title"><span role="heading" aria-level="4">{group.id === "desktop" ? mobileText("桌面版") : "CLI"}</span></li>}
    {group.items.map(renderRow)}
  </React.Fragment>);
}

// SourceSettings chooses which agents' sources the project list shows. The
// computer keeps the choice, so every phone paired with it lists the same;
// the tools at the top of the side panel are not affected.
export function SourceSettings({ agents, hidden, cli, onSaved, onDenied }) {
  const [saving, setSaving] = useState("");
  const [error, setError] = useState("");
  const list = (agents || []).filter(agent => agent.sources?.length);
  if (!list.length) return null;
  const toggle = async (agent, source, show) => {
    const key = sourceKey(agent.id, source.id);
    const next = show ? (hidden || []).filter(entry => entry !== key) : [...(hidden || []).filter(entry => entry !== key), key];
    setSaving(key); setError("");
    try {
      const saved = await mobileRequest("/agents/hidden", { body: { hidden: next } });
      onSaved(saved?.hidden || next);
    } catch (failure) {
      if (accessDenied(failure)) onDenied(failure); else setError(failure.message);
    } finally { setSaving(""); }
  };
  return <section className="source-settings" aria-label={mobileText("项目列表显示的会话")}>
    <h2>{mobileText("项目列表显示的会话")}</h2>
    <p className="note">{mobileText("关掉的来源不再出现在项目列表和新建会话里；侧栏上方的工具不受影响。")}</p>
    {error && <p className="note" role="alert">{error}</p>}
    {list.map(agent => <div key={agent.id} className="source-agent">
      <h3>{agent.title || agent.id}</h3>
      {agent.sources.map(source => {
        const key = sourceKey(agent.id, source.id);
        const shown = !isHidden(hidden, agent.id, source.id);
        return <label key={key} className="source-toggle">
          <span>{source.title || source.id}{isCLI(source) && cli?.disabled?.includes(agent.id) && mobileText("（电脑已停用新建）")}</span>
          <input type="checkbox" role="switch" checked={shown} disabled={Boolean(saving)} onChange={event => toggle(agent, source, event.target.checked)} />
        </label>;
      })}
    </div>)}
  </section>;
}
