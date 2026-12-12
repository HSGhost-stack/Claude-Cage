import { mobileText } from "./language.mjs";
import React, { useEffect, useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { LoaderCircle, PanelLeft, Zap } from "lucide-react";
import { accessDenied, mobileRequest } from "./transport.mjs";
import { loadShellInfo, pluginViewsBase } from "./device-shell.mjs";
import { createPluginViewHost, ERRORS, ProtocolError } from "../plugin-view-host.mjs";
import "./plugin-views.css";
import { conversationViews, resultText, viewKey } from "./plugin-views.mjs";

export { viewKey };

// What plugins add to the phone (contributes.mobileViews): pages in the
// side panel's tools, cards on top of the side panel, and quick actions.
// A page or card is the plugin's own HTML, framed with scripts but no
// origin of its own, so it reaches only its plugin's tools, through the
// messages answered here (the protocol desktop plugin pages speak).


// usePluginViewsBase is where the phone app serves plugin pages; "" when
// this page does not run in the phone app.
export function usePluginViewsBase() {
  const [base, setBase] = useState("");
  useEffect(() => {
    let live = true;
    void loadShellInfo().then(info => { if (live) setBase(pluginViewsBase(info)); });
    return () => { live = false; };
  }, []);
  return base;
}

const TOKENS = ["paper", "ink", "strong", "muted", "line", "chrome", "soft", "accent", "danger", "success"];
function currentTheme() {
  const style = getComputedStyle(document.documentElement);
  const tokens = {};
  for (const name of TOKENS) {
    const value = style.getPropertyValue("--" + name).trim();
    if (value) tokens[name] = value;
  }
  return { scheme: matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light", tokens };
}

const stateKey = view => "cage-phone-view-state:" + viewKey(view);
function loadState(view) {
  try { const value = localStorage.getItem(stateKey(view)); return value === null ? null : JSON.parse(value); } catch { return null; }
}
function saveState(view, state) {
  try { localStorage.setItem(stateKey(view), JSON.stringify(state)); } catch { /* Storage may be unavailable. */ }
}

// PluginFrame frames one page or card and answers its requests.
export function PluginFrame({ view, base, presentation = "page", height, conversation, onUnavailable, onOpenUrl, onNotify, onConfirm, onDenied }) {
  const frame = useRef(null);
  const actions = useRef({});
  actions.current = { onOpenUrl, onNotify, onConfirm, onDenied, onUnavailable };
  const openUrls = JSON.stringify(view.open_urls || []);
  const context = JSON.stringify(conversation);
  const source = base && view.entry ? base + view.plugin + "/" + view.id + "/" + view.entry : "";
  useLayoutEffect(() => {
    if (!source) return undefined;
    let live = true;
    const timeout = context && setTimeout(() => actions.current.onUnavailable?.(), 8000);
    const send = message => frame.current?.contentWindow?.postMessage(message, "*");
    const host = createPluginViewHost({
      plugin: view.plugin, view: view.id, presentation, openUrls: JSON.parse(openUrls), hasServer: Boolean(view.server),
      locale: document.documentElement.lang || "zh-CN",
      call: async request => {
        try { return await mobileRequest("/views/call", { body: { plugin: view.plugin, view: view.id, ...request } }); }
        catch (error) {
          if (accessDenied(error)) actions.current.onDenied?.(error);
          throw new ProtocolError(ERRORS.failed, error.message);
        }
      },
      confirm: ({ title, message, confirmLabel, danger }) => actions.current.onConfirm({ title, message, confirmLabel, danger }),
      openUrl: url => actions.current.onOpenUrl(url),
      copy: text => navigator.clipboard?.writeText(text),
      notify: (message, tone) => actions.current.onNotify(message, tone),
      loadState: () => loadState(view),
      saveState: state => saveState(view, state),
      resize: () => {},
      theme: currentTheme,
    });
    const receive = event => {
      if (!frame.current || event.source !== frame.current.contentWindow) return;
      void host.handle(event.data).then(reply => {
        if (!live || !reply) return;
        if (context && event.data?.method === "ui/initialize" && reply.result) {
          clearTimeout(timeout);
          reply.result.capabilities.conversation = true;
          reply.result.conversation = JSON.parse(context);
        }
        send(reply);
      });
    };
    window.addEventListener("message", receive);
    return () => { live = false; clearTimeout(timeout); window.removeEventListener("message", receive); };
  }, [source, view.plugin, view.id, view.server, presentation, openUrls, context]);
  if (!source) return <div className="plugin-frame-empty"><PanelLeft size={22} /><p>{mobileText("这个插件页面只能在 Cage 手机 App 里打开。")}</p></div>;
  return <iframe ref={frame} className={"plugin-frame plugin-frame-" + presentation} src={source} title={view.title} onError={onUnavailable}
    style={height ? { height: height + "px" } : undefined} sandbox="allow-scripts" referrerPolicy="no-referrer" />;
}

// Preserve a draft when users switch back from a custom conversation view.
// The key supplied by the caller scopes consent to this conversation.
export function ConversationPage({ catalog, row, base, headerSlot, onConfirm, onNotify, onOpenUrl, onDenied, children }) {
  const options = conversationViews(catalog, row, base);
  const [choice, choose] = useState(null);
  const pageKey = page => JSON.stringify([viewKey(page), options.owner, options.context, page.entry, page.server, page.open_urls]);
  const view = options?.pages.find(page => choice === null ? viewKey(page) === options.automatic : pageKey(page) === choice);
  const key = view && pageKey(view);
  useEffect(() => {
    if (key && choice === null) choose(key);
    if (choice && !key) choose("");
  }, [choice, key]);
  const open = async page => {
    if (page.plugin !== options.owner && !await onConfirm({
      title: mobileText("用插件打开会话"),
      message: mobileText("插件 {0} 将获得本次会话的标识、来源和账号标识。", page.plugin),
      confirmLabel: mobileText("打开"),
    })) return;
    choose(pageKey(page));
  };
  const header = view && <div className="chat-header chat-header--inline">
    <h1>{row.title || view.title}</h1>
    <button type="button" className="quick-action" onClick={() => choose("")}>{mobileText("标准视图")}</button>
  </div>;
  return <>
    {view ? <>
      {headerSlot ? createPortal(header, headerSlot) : <section className="chat-header chat-header--bar">{header}</section>}
      <section className="plugin-page" aria-label={view.title}>
        <PluginFrame key={key} view={view} base={base} onOpenUrl={onOpenUrl} onNotify={onNotify} onConfirm={onConfirm}
          onDenied={onDenied} conversation={options.context} onUnavailable={() => {
            choose(""); onNotify(mobileText("插件页面未响应，已切回标准视图。"), "error");
          }} />
      </section>
    </> : options && <div className="quick-actions" role="group" aria-label={mobileText("会话视图")}>
      {options.pages.map(page => <button key={viewKey(page)} type="button" className="quick-action" onClick={() => open(page)}>
        <PluginIcon view={page} />{page.title}
      </button>)}
    </div>}
    <React.Activity mode={view ? "hidden" : "visible"}>{children}</React.Activity>
  </>;
}

// PluginPageTools lists the plugins' pages among the side panel's tools,
// each with the plugin's icon when it has one.
export function PluginPageTools({ pages, active, onOpen }) {
  return (pages || []).map(view => <button key={viewKey(view)} type="button" className="tool-link"
    aria-current={active === "view:" + viewKey(view) ? "page" : undefined} onClick={() => onOpen(viewKey(view))}>
    <PluginIcon view={view} /><span>{view.title}</span>
  </button>);
}

function PluginIcon({ view }) {
  const [data, setData] = useState("");
  useEffect(() => {
    if (!view.icon) return undefined;
    let live = true, url = "";
    fetch("/api/mobile/views/icon/" + view.plugin + "/" + view.id, { credentials: "same-origin" })
      .then(r => r.ok ? r.blob() : null).then(blob => { if (live && blob) { url = URL.createObjectURL(blob); setData(url); } }).catch(() => {});
    return () => { live = false; if (url) URL.revokeObjectURL(url); };
  }, [view.plugin, view.id, view.icon]);
  return data ? <img className="plugin-tool-icon" src={data} alt="" width="19" height="19" /> : <PanelLeft size={19} />;
}

// PluginCards shows the cards plugins add, on top of the side panel.
export function PluginCards({ views, base, onOpenUrl, onNotify, onConfirm, onDenied }) {
  const cards = (views || []).filter(view => view.kind === "card");
  if (!cards.length || !base) return null;
  return <section className="plugin-cards" aria-label={mobileText("插件卡片")}>
    {cards.map(view => <article key={viewKey(view)} className="plugin-card" aria-label={view.title}>
      <PluginFrame view={view} base={base} presentation="card" height={view.height} onOpenUrl={onOpenUrl} onNotify={onNotify} onConfirm={onConfirm} onDenied={onDenied} />
    </article>)}
  </section>;
}

// QuickActions are the plugins' one-tap actions, for the project shown.
export function QuickActions({ views, workspace, compact = false, onNotify, onConfirm, onDenied }) {
  const [running, setRunning] = useState("");
  const list = (views || []).filter(view => view.kind === "action");
  if (!list.length) return null;
  const run = async view => {
    if (running) return;
    if (view.confirm && !await onConfirm({ title: view.title, message: view.confirm })) return;
    setRunning(viewKey(view));
    try {
      const result = await mobileRequest("/views/action", { body: { plugin: view.plugin, view: view.id, workspace: workspace || "" } });
      onNotify(resultText(result) || mobileText("{0} 已完成", view.title), result?.isError ? "error" : "info");
    } catch (error) {
      if (accessDenied(error)) onDenied?.(error); else onNotify(error.message, "error");
    } finally { setRunning(""); }
  };
  return <div className={"quick-actions" + (compact ? " compact" : "")} role="toolbar" aria-label={mobileText("快捷操作")}>
    {list.map(view => <button key={viewKey(view)} type="button" className="quick-action" disabled={Boolean(running) || (view.workspace && !workspace)}
      title={view.title} onClick={() => run(view)}>
      {running === viewKey(view) ? <LoaderCircle size={14} className="spin" /> : <Zap size={14} />}<span>{view.title}</span>
    </button>)}
  </div>;
}

// usePhoneDialogs gives plugin pages and actions a confirmation dialog and
// a short notice, the phone's own, never the plugin's.
export function usePhoneDialogs() {
  const [ask, setAsk] = useState(null);
  const [note, setNote] = useState(null);
  const timer = useRef(0);
  const confirm = ({ title, message, confirmLabel, danger }) => new Promise(resolve => setAsk({ title, message, confirmLabel, danger, resolve }));
  const notify = (message, tone = "info") => {
    clearTimeout(timer.current);
    setNote({ message, tone });
    timer.current = setTimeout(() => setNote(null), 5000);
  };
  const dialogs = <>
    {ask && <ConfirmDialog {...ask} onDone={value => { ask.resolve(value); setAsk(null); }} />}
    {note && <p className={"phone-toast" + (note.tone === "error" ? " error" : "")} role="status">{note.message}</p>}
  </>;
  return { confirm, notify, dialogs };
}

function ConfirmDialog({ title, message, confirmLabel, danger, onDone }) {
  const panel = useRef(null);
  useEffect(() => { panel.current.showModal(); }, []);
  return <dialog className="session-dialog" ref={panel} aria-label={title} onCancel={event => { event.preventDefault(); onDone(false); }}>
    <h2>{title}</h2>
    <p>{message}</p>
    <footer className="confirm-actions">
      <button type="button" className="action secondary" onClick={() => onDone(false)}>{mobileText("取消")}</button>
      <button type="button" className={"action primary" + (danger ? " danger" : "")} autoFocus onClick={() => onDone(true)}>{confirmLabel || mobileText("确定")}</button>
    </footer>
  </dialog>;
}
