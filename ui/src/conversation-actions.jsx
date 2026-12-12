import React, { useRef, useState } from "react";
import { Ellipsis } from "lucide-react";
import { confirmedConversationAction } from "./conversation-actions.mjs";
import "./conversation-actions.css";

// Shared by ProjectChat and AgentConversation. The caller owns routing,
// readiness and refresh, including ending polls while the action runs.
export function ConversationActions({ source, title, subtitle, workspace, disabled, busy, tr, onRun }) {
  const panel = useRef(null);
  const pending = useRef(false);
  const attempt = useRef(null);
  const [selected, setSelected] = useState("");
  const [input, setInput] = useState("");
  const [error, setError] = useState("");
  const [result, setResult] = useState("");
  const action = source.actions.find(item => item.id === selected) || source.actions[0];
  const reset = () => { setError(""); setInput(""); setResult(""); attempt.current = null; };
  const submit = async event => {
    event.preventDefault();
    if (busy || pending.current || disabled || result) return;
    // A manual retry of a lost response keeps its original idempotency key.
    if (!attempt.current || attempt.current.input !== input || attempt.current.action !== action.id) {
      attempt.current = { input, action: action.id, id: crypto.randomUUID() };
    }
    const body = confirmedConversationAction(source, action.id, workspace, input, attempt.current.id);
    if (!body) return;
    pending.current = true;
    setError("");
    try {
      const reply = await onRun(body);
      if (!reply?.ok) throw new Error(tr("插件未确认会话操作成功，请核对结果"));
      setResult(reply.message || tr("已完成"));
    } catch (failure) {
      setError(failure.message);
    } finally { pending.current = false; }
  };
  return <>
    <button type="button" className="action secondary" disabled={busy || disabled}
      onClick={() => { reset(); setSelected(source.actions[0].id); panel.current.showModal(); }}>
      <Ellipsis size={16} />{tr("插件操作")}
    </button>
    <dialog className="conversation-actions" ref={panel} aria-label={tr("插件操作")}
      onCancel={event => { if (pending.current) event.preventDefault(); }}>
      <form onSubmit={submit}>
        <h2>{tr("插件操作")}</h2>
        <div><b>{title}</b><small>{subtitle} · {source.provider}</small></div>
        {result ? <p role="status">{result}</p> : <>
          <select aria-label={tr("插件操作")} value={action.id} disabled={busy || disabled}
            onChange={event => { reset(); setSelected(event.target.value); }}>
            {source.actions.map(item => <option value={item.id} key={item.id}>{item.title}</option>)}
          </select>
          {action.input && <label>{action.input}
            <input type="text" required maxLength={256} value={input} disabled={busy || disabled}
              onChange={event => setInput(event.target.value)} />
          </label>}
          <p>{action.confirm}</p>
          {error && <p role="alert">{error}</p>}
        </>}
        <footer>
          <button type="button" disabled={busy} onClick={() => panel.current.close()}>{result ? tr("关闭") : tr("取消")}</button>
          {!result && <button className="primary" type="submit" disabled={disabled || busy || Boolean(action.input && !input.trim())}>
            {busy ? tr("正在处理…") : tr("确认执行")}</button>}
        </footer>
      </form>
    </dialog>
  </>;
}
