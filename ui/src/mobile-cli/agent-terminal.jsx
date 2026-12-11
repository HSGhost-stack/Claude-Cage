import { mobileText } from "./language.mjs";
import React, { useEffect, useRef, useState } from "react";
import { ArrowLeft, Plus, SquareTerminal, X } from "lucide-react";
import { Terminal } from "@xterm/xterm";
import { FitAddon } from "@xterm/addon-fit";
import "@xterm/xterm/css/xterm.css";
import { accessDenied, request } from "./transport.mjs";
import { decodeOutput, inputPieces, nextPosition, projectTerminals, retryDelay, terminalKeys, terminalPath } from "./agent-terminal.mjs";
import "./agent-terminal.css";

// The terminals of the agents besides Claude, on the phone. Claude's
// conversations reach the phone as structured records; another agent has
// only its terminal program, so the phone shows that terminal itself. The
// device link carries no stream: output is read piece by piece, each
// request waiting at the position the last one ended.

// AgentTerminalRows lists a project's open agent terminals and, for each
// agent that can run, a row that starts a new one.
export function AgentTerminalRows({ catalog, project, current, disabled, starting, onOpen, onNew }) {
  const terminals = projectTerminals(catalog?.terminals, project);
  const agents = catalog?.agents || [];
  if (!terminals.length && !agents.length) return null;
  return <>
    {terminals.map(terminal => <li key={terminal.id}>
      <button type="button" className="session-select agent-terminal-row" aria-current={terminal.id === current ? "page" : undefined}
        disabled={disabled} onClick={() => onOpen(terminal)}>
        <SquareTerminal size={15} /><span className="row-detail"><strong>{terminal.title}</strong></span>
      </button>
    </li>)}
    {agents.map(agent => <li key={"new:" + agent.id}>
      <button type="button" className="session-select agent-terminal-new" disabled={disabled || !catalog.ready || starting}
        onClick={() => onNew(project, agent)}>
        <Plus size={15} /><span className="row-detail">{mobileText("{0} 终端", agent.title)}</span>
      </button>
    </li>)}
  </>;
}

// AgentTerminal shows one terminal and types into it.
export function AgentTerminal({ id, visible, onDenied, onMissing, onClosed, onBack }) {
  const box = useRef(null);
  const instance = useRef(null);
  const send = useRef(() => {});
  const handlers = useRef({ onDenied, onMissing });
  handlers.current = { onDenied, onMissing };
  const [state, setState] = useState("connecting");
  const [closing, setClosing] = useState(false);

  useEffect(() => {
    const terminal = new Terminal({
      cursorBlink: true, fontSize: 13, lineHeight: 1.25, scrollback: 4000,
      fontFamily: "ui-monospace, SFMono-Regular, Menlo, Consolas, monospace",
      theme: { background: "#15171c", foreground: "#e6e8ee", cursor: "#e6e8ee" },
    });
    const fitter = new FitAddon();
    terminal.loadAddon(fitter);
    terminal.open(box.current);
    instance.current = terminal;
    const controller = new AbortController();
    const options = { signal: controller.signal };
    let disposed = false;
    const failed = error => {
      if (disposed || controller.signal.aborted) return true;
      if (accessDenied(error)) { handlers.current.onDenied(error); return true; }
      if (error.status === 404) { handlers.current.onMissing(); return true; }
      return false;
    };

    // Typed input goes out in order, one request at a time; what is typed
    // meanwhile waits and leaves together.
    let pending = "", sending = false;
    const flush = async () => {
      if (sending || disposed) return;
      sending = true;
      try {
        while (pending && !disposed) {
          const [piece, rest] = inputPieces(pending);
          pending = rest;
          try { await request(terminalPath(id) + "/input", { ...options, body: { data: piece } }); }
          catch (error) { if (failed(error)) return; pending = ""; }
        }
      } finally { sending = false; }
    };
    send.current = data => { pending += data; void flush(); };
    const typed = terminal.onData(data => send.current(data));

    // The terminal takes the size of the phone's screen.
    let sized = "", resizeTimer;
    const fit = () => {
      if (disposed || !box.current?.offsetWidth) return;
      try { fitter.fit(); } catch { return; }
      const size = terminal.cols + "x" + terminal.rows;
      if (size === sized || terminal.cols < 2 || terminal.rows < 2) return;
      clearTimeout(resizeTimer);
      resizeTimer = setTimeout(() => {
        sized = size;
        request(terminalPath(id) + "/resize", { ...options, body: { cols: terminal.cols, rows: terminal.rows } }).catch(error => { failed(error); });
      }, 150);
    };
    const observer = typeof ResizeObserver === "function" ? new ResizeObserver(fit) : null;
    observer?.observe(box.current);
    fit();

    // Output: the latest first, then whatever follows the last position.
    (async () => {
      let position = null, failures = 0;
      while (!disposed) {
        try {
          const out = await request(terminalPath(id) + (position === null ? "" : "?after=" + position), options);
          if (disposed) return;
          failures = 0;
          if (out.reset) terminal.reset();
          const data = decodeOutput(out.data);
          if (data.length) terminal.write(data);
          position = nextPosition(position, out);
          if (out.closed && !data.length) { setState("ended"); return; }
          setState("live");
        } catch (error) {
          if (failed(error)) return;
          setState("retrying");
          await new Promise(resolve => setTimeout(resolve, retryDelay(failures++)));
        }
      }
    })();

    return () => {
      disposed = true;
      controller.abort();
      clearTimeout(resizeTimer);
      observer?.disconnect();
      typed.dispose();
      terminal.dispose();
      instance.current = null;
    };
  }, [id]);

  useEffect(() => { if (visible) instance.current?.focus(); }, [visible, id]);

  const close = async () => {
    if (closing) return;
    setClosing(true);
    try { await request(terminalPath(id) + "/close", { body: {} }); onClosed(); }
    catch (error) {
      if (accessDenied(error)) onDenied(error);
      else if (error.status === 404) onClosed();
      else setClosing(false);
    }
  };
  const note = state === "connecting" ? mobileText("正在连接终端…") : state === "retrying" ? mobileText("连接中断，正在重试…")
    : state === "ended" ? mobileText("终端已结束") : "";
  return <section className="agent-terminal" aria-label={mobileText("终端")}>
    {note && <p className="agent-terminal-note" role="status">{note}</p>}
    <div className="agent-terminal-screen" ref={box} />
    <div className="agent-terminal-keys" role="toolbar" aria-label={mobileText("终端按键")}>
      {onBack && <button type="button" aria-label={mobileText("返回会话")} title={mobileText("返回会话")} onClick={onBack}><ArrowLeft size={16} /></button>}
      {terminalKeys.map(([label, data]) => <button key={label} type="button" disabled={state === "ended"}
        onPointerDown={event => event.preventDefault()} onClick={() => { send.current(data); instance.current?.focus(); }}>{label}</button>)}
      <button type="button" className="agent-terminal-close" disabled={closing} aria-label={mobileText("关闭终端")} title={mobileText("关闭终端")}
        onClick={close}><X size={16} /></button>
    </div>
  </section>;
}
