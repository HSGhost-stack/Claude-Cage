import React, { useEffect, useRef, useState } from "react";
import { ArrowUp, LoaderCircle, MessageSquare, Monitor, Square, SquareTerminal } from "lucide-react";
import { api } from "./api";
import { useTranslation } from "./interface-language.mjs";
import { chatKey } from "./project-agents.mjs";
import { actionSource } from "./conversation-actions.mjs";
import { ConversationActions } from "./conversation-actions.jsx";
import { MessageBody, ToolActivity, TranscriptContext } from "./mobile-cli/transcript.jsx";

// Desktop uses the selected workbench host, never the paired phone's route.
// The transcript renderer is shared. A CLI conversation may also reopen in
// a terminal when the adapter declares an exact resume command.
export function ProjectChat({ target, model, ready, visible, onDesktop, onResume, onTerminal, onCreated, onWeb }) {
  const tr = useTranslation();
  const reader = model.readers.find(item => item.id === target.agent);
  const fresh = target.id === "new" && !target.builtin;
  const key = chatKey(target);
  const path = target.builtin ? "/cli/sessions/" + encodeURIComponent(target.id)
    : "/conversations/" + [target.agent, target.account, target.id].map(encodeURIComponent).join("/");
  const [view, setView] = useState(fresh ? { source: target.source, can_send: true } : null);
  const [draft, setDraft] = useState(() => model.drafts.get(key)?.text || "");
  const [failure, setFailure] = useState("");
  const [readError, setReadError] = useState("");
  const [busy, setBusy] = useState(false);
  const scroll = useRef(null);
  const follow = useRef(true);
  const current = useRef(null);
  const mounted = useRef(false);
  const pending = useRef(false);
  const source = reader?.sources?.find(item => item.id === (view?.source || target.source));
  const agent = reader?.title || target.agentTitle || target.agent;
  const label = [agent, source?.title || target.sourceTitle || target.source,
    target.account_title || (target.account === "default" ? tr("默认账号") : target.account)].join(" · ");
  const last = view?.turns?.at(-1);
  const running = view?.running || last?.status === "running" || last?.status === "queued";
  const update = value => {
    if (value) { current.current = value; setView(value); }
    setReadError("");
  };
  useEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; };
  }, []);
  useEffect(() => {
    if (!ready || fresh || !visible || busy) return;
    const controller = new AbortController();
    let timer;
    const read = async () => {
      const known = current.current;
      const query = target.builtin
        ? known?.generation ? "?after=" + known.revision + "&epoch=" + encodeURIComponent(known.generation) : ""
        : known?.token ? "?known=" + encodeURIComponent(known.token) : "";
      let interval = 4000;
      try {
        const next = await api(path + query, undefined, undefined, {}, { signal: controller.signal });
        if (controller.signal.aborted || pending.current) return;
        update(next);
        const value = current.current;
        if (value?.active && !value.notice && !value.turns?.at(-1)?.approval) interval = 800;
      } catch (error) {
        if (controller.signal.aborted) return;
        setReadError(error.message);
      }
      timer = setTimeout(read, interval);
    };
    void read();
    return () => { clearTimeout(timer); controller.abort(); };
  }, [path, target.builtin, ready, fresh, visible, busy]);
  useEffect(() => {
    if (follow.current && scroll.current) scroll.current.scrollTop = scroll.current.scrollHeight;
  }, [view]);

  const act = async (action, body) => {
    if (!ready || pending.current) return;
    pending.current = true;
    setBusy(true);
    setFailure("");
    try {
      const reply = await api(path + "/" + action, body);
      if (action === "send") model.drafts.delete(key);
      if (!mounted.current) return;
      if (action === "terminal") { onTerminal(reply); return; }
      if (action === "send") setDraft("");
      if (fresh) {
        onCreated({ ...target, id: reply.id, title: reply.title });
      } else update(reply);
    } catch (error) {
      if (mounted.current) setFailure(error.message);
    } finally {
      pending.current = false;
      if (mounted.current) setBusy(false);
    }
  };
  const send = event => {
    event.preventDefault();
    if (!draft.trim() || !view?.can_send || busy) return;
    // A retry after a lost response reuses the same request id.
    const saved = model.drafts.get(key);
    const request = { text: draft, request_id: saved?.request_id || crypto.randomUUID() };
    model.drafts.set(key, request);
    void act("send", fresh ? { ...request, workspace: target.workspace, source: target.source } : request);
  };
  const resume = () => target.builtin ? onResume({ ...target, running: view.running, paused: view.paused })
    : act("terminal", { source: view.source, workspace: target.workspace });
  const canSend = !target.builtin && source?.send && !reader.problem;
  const canResume = !fresh && (target.builtin || source?.terminal) && view && (!running || view.paused);
  const canOpen = onDesktop && (target.builtin || source?.desktop);
  const plugin = !readError && actionSource(reader, target, view, target.workspace);
  const runPlugin = async body => {
    if (!ready || pending.current) return;
    pending.current = true;
    setBusy(true);
    setFailure("");
    try {
      const result = await api(path + "/action", body);
      if (mounted.current) {
        current.current = null;
        model.refresh();
      }
      return result;
    } finally {
      pending.current = false;
      if (mounted.current) setBusy(false);
    }
  };
  return <section className="project-chat" aria-label={label}>
    <div className="project-chat-bar">
      <strong title={target.workspace}>{label}</strong>
      {plugin && <ConversationActions key={JSON.stringify([key, plugin.id, plugin.provider, plugin.actions])}
        source={plugin} title={target.title || view.title || target.id} subtitle={label} workspace={target.workspace}
        disabled={!ready || !visible} busy={busy} tr={tr} onRun={runPlugin} />}
      {canResume && <button type="button" disabled={!ready || busy} onClick={resume}>
        <SquareTerminal size={15} />{tr("在终端继续")}</button>}
      {canOpen && <button type="button" disabled={!ready || busy} onClick={onDesktop}
        title={tr("打开此账号的桌面窗口，会话需在应用内选择")}>
        <Monitor size={15} />{tr("打开桌面窗口")}</button>}
    </div>
    <div className="project-chat-thread" ref={scroll} onScroll={event => {
      const node = event.currentTarget;
      follow.current = node.scrollHeight - node.scrollTop - node.clientHeight < 64;
    }}>
      {!view && ready && !readError && <p role="status">{tr("正在读取会话…")}</p>}
      {fresh && <div className="project-chat-start"><MessageSquare size={25} />
        <strong>{tr("发送第一条消息")}</strong><span>{target.workspace}</span></div>}
      {view?.history_truncated && <p>{tr("仅显示最近的对话内容。")}</p>}
      <TranscriptContext.Provider value={{ sessionID: "", openWeb: onWeb }}>
        {view?.turns?.map((turn, index) => <React.Fragment key={turn.id || index}>
          {turn.prompt && <article className="project-chat-prompt"><MessageBody text={turn.prompt} /></article>}
          <article className="project-chat-reply">
            {turn.progress && <details className="agent-progress" open={turn.status === "running" && !turn.text}>
              <summary>{tr("处理进度")}</summary><MessageBody text={turn.progress} />
            </details>}
            <ToolActivity tools={turn.tools} />
            {turn.text && <MessageBody text={turn.text} />}
            {turn.truncated && <small>{tr("本轮对话只保留了部分内容。")}</small>}
            {turn.error && <p role="alert">{turn.error}</p>}
            {!turn.error && ["stopped", "failed", "interrupted"].includes(turn.status) && <small>
              {turn.status === "stopped" ? tr("已停止") : turn.status === "failed" ? tr("失败") : tr("已中断")}</small>}
            {!target.builtin && turn === last && turn.approval?.id && <section className="project-chat-approval">
              <strong>{tr("允许使用 {0}？", turn.approval.tool)}</strong>
              {turn.approval.preview && <p>{tr("这里只显示部分内容，请在应用中核对完整操作。")}</p>}
              <pre>{JSON.stringify(turn.approval.input ?? {}, null, 2)}</pre>
              {[false, true].map(allow => <button key={String(allow)} type="button" disabled={busy || !ready}
                onClick={() => act("respond", { approval_id: turn.approval.id, allow })}>
                {allow ? tr("允许一次") : tr("拒绝")}</button>)}
            </section>}
          </article>
        </React.Fragment>)}
      </TranscriptContext.Provider>
      {running && <p className="project-chat-running" role="status"><LoaderCircle size={14} className="spin" />{tr("正在运行")}</p>}
    </div>
    {!ready && <p role="status">{tr("请先启动环境。")}</p>}
    {(view?.notice || reader?.problem) && <p role="status">{view?.notice || reader.problem}</p>}
    {(failure || readError) && <p role="alert">{failure || readError}</p>}
    {canSend && <form onSubmit={send}>
      <textarea rows={3} placeholder={tr("给 {0} 发消息", agent)} aria-label={tr("消息")} value={draft} disabled={!ready || busy}
        onChange={event => {
          setDraft(event.target.value);
          if (event.target.value) model.drafts.set(key, { text: event.target.value });
          else model.drafts.delete(key);
        }} onKeyDown={event => {
          if (event.key === "Enter" && !event.nativeEvent.isComposing && (event.ctrlKey || event.metaKey)) send(event);
        }} />
      {running && view?.can_stop !== false && <button type="button" disabled={busy || !ready}
        onClick={() => act("stop", { request_id: crypto.randomUUID() })}><Square size={15} />{tr("停止")}</button>}
      <button type="submit" className="primary" disabled={busy || !ready || !draft.trim() || !view?.can_send}>
        <ArrowUp size={15} />{tr("发送")}</button>
    </form>}
  </section>;
}
