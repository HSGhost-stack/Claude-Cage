import React, { useEffect, useRef, useState } from "react";
import { ChevronDown, CircleAlert, LoaderCircle, MessageSquare, Monitor, Pin, Plus, SquareTerminal } from "lucide-react";
import { api } from "./api";
import { useTranslation } from "./interface-language.mjs";
import { startSessionPolling } from "./cli-session-state.mjs";
import { previewSessionRows, SESSION_PREVIEW_LIMIT } from "./session-order.mjs";
import { chatChoices, chatKey, projectGroupsBySource } from "./project-agents.mjs";
import { SessionRowActions } from "./workspace-tabs";
import "./project-agents.css";

const read = (path, signal) => api(path, undefined, undefined, {}, { signal });

export function useProjectAgents(scope, active, registry) {
  const [catalog, setCatalog] = useState(null);
  const [revision, setRevision] = useState(0);
  const [chat, setChat] = useState(null);
  const drafts = useRef(new Map());
  useEffect(() => {
    drafts.current.clear();
    setChat(null);
    setCatalog(null);
  }, [scope]);
  useEffect(() => {
    if (!active) return;
    return startSessionPolling(signal => read("/conversation-agents", signal), {
      onResult: value => setCatalog({ scope, management: value.management, readers: value.agents || [] }),
      onError: error => setCatalog({ scope, readers: [], error: error.message }),
    }, { interval: 30000 });
  }, [scope, active, revision]);
  useEffect(() => {
    const refresh = () => setRevision(value => value + 1);
    window.addEventListener("cage-cli-sessions-changed", refresh);
    return () => window.removeEventListener("cage-cli-sessions-changed", refresh);
  }, []);
  const readers = catalog?.scope === scope ? catalog.readers : [];
  return {
    scope, active, revision, readers, management: catalog?.scope === scope && catalog.management, error: catalog?.scope === scope ? catalog.error : "",
    refresh: () => setRevision(value => value + 1),
    target: chat?.scope === scope ? chat.target : null,
    setTarget: target => setChat({ scope, target }), drafts: drafts.current,
    choices: chatChoices(readers, registry.cli?.disabled),
    agents: registry.agents,
  };
}

function ProjectSource({ group, active, current, busy, model, renderTabs }) {
  const tr = useTranslation();
  const [all, setAll] = useState(false);
  const Icon = group.kind === "desktop" ? Monitor : SquareTerminal;
  const source = group.sourceTitle || (group.kind === "desktop" ? tr("桌面版") : "CLI");
  const heading = group.id ? [group.title, source].join(" · ") : tr("普通终端");
  const visible = previewSessionRows(group.rows, active, all);
  const chats = group.conversations.filter((chat, index) => all || index < SESSION_PREVIEW_LIMIT || chatKey(chat) === current);
  const extra = all ? group.rows.length > SESSION_PREVIEW_LIMIT || group.conversations.length > SESSION_PREVIEW_LIMIT
    : visible.length !== group.rows.length || chats.length !== group.conversations.length;
  return <section className="project-source" aria-label={heading}>
    <h4 title={heading}><Icon size={13} /><span>{heading}</span></h4>
    {visible.length > 0 && renderTabs(visible, heading)}
    {chats.length > 0 && <div className="sidebar-tabs">{chats.map(chat => {
      const key = chatKey(chat);
      const label = model.accountLabel(chat.agent, chat.account, chat.account_title);
      const title = chat.title || tr("新会话");
      const handoff = model.handoff(chat);
      return <div key={key} className={"sidebar-tab" + (current === key ? " active" : "")}>
        <button type="button" className="project-chat-link sidebar-session" onClick={() => model.onOpen(chat)}
          aria-keyshortcuts={model.management ? "F2" : undefined} onKeyDown={event => {
            if (model.management && event.key === "F2" && !event.repeat && !event.altKey && !event.ctrlKey && !event.metaKey && !event.shiftKey) {
              event.preventDefault();
              model.rename(chat);
            }
          }}
          aria-current={current === key ? "page" : undefined} disabled={busy} title={[title, label].filter(Boolean).join(" · ")}>
          {chat.running ? <LoaderCircle className="spin" size={14} aria-label={tr("正在运行")} /> : <MessageSquare size={14} />}
          <span>{title}</span><small>{label}</small>
          {chat.pinned && <Pin size={11} className="tab-pin" aria-label={tr("已置顶")} />}
        </button>
        {model.management && <SessionRowActions title={title} pinned={chat.pinned} busy={busy} running={chat.running}
          onAccount={handoff ? () => model.onAccount(handoff) : null}
          onPin={() => model.pin(chat)} onRename={() => model.rename(chat)} archive onClose={anchor => model.archive(chat, anchor)} />}
      </div>;
    })}</div>}
    {extra && <button className="project-session-toggle" aria-expanded={all} onClick={() => setAll(value => !value)}>
      {all ? tr("收起显示") : tr("展开显示")}</button>}
  </section>;
}

export function ProjectSources({ workspace, expanded, rows, sessions, model, active, busy, renderTabs }) {
  const tr = useTranslation();
  const [reply, setReply] = useState(null);
  const [retry, setRetry] = useState(0);
  const marker = useRef(null);
  const [nearby, setNearby] = useState(typeof IntersectionObserver === "undefined");
  const { scope, active: visible, readers, revision, agents, current } = model;
  const available = JSON.stringify(readers.filter(reader => !reader.builtin && !reader.problem).map(reader => reader.id));
  // Projects start expanded. Only ask each plugin about folders that are
  // near the viewport, including a folder with no local terminal rows yet.
  useEffect(() => {
    const project = marker.current?.closest(".sidebar-project");
    if (!project || typeof IntersectionObserver === "undefined") { setNearby(true); return; }
    const observer = new IntersectionObserver(entries => setNearby(entries[0].isIntersecting),
      { root: project.closest(".sidebar-scroll"), rootMargin: "200px 0px" });
    observer.observe(project);
    return () => observer.disconnect();
  }, []);
  useEffect(() => {
    if (!expanded || !nearby || !visible || available === "[]") return;
    return startSessionPolling(signal => read("/conversations?workspace=" + encodeURIComponent(workspace), signal), {
      onResult: value => setReply({ scope, workspace, ...value }),
      onError: error => setReply({ scope, workspace, error: error.message }),
    }, { interval: 15000 });
  }, [scope, workspace, revision, expanded, nearby, visible, available, retry]);
  const result = reply?.scope === scope && reply.workspace === workspace && available !== "[]" ? reply : null;
  const groups = projectGroupsBySource(rows, sessions, readers, agents, result?.conversations, model.hidden, model.accountLabel);
  const errors = result?.error || result?.problems?.map(problem => problem.agent + " · " + problem.message).join("\n");
  return <>
    <span ref={marker} hidden />
    {groups.map(group => <ProjectSource key={group.key} group={group} active={active} current={current}
      busy={busy} model={model} renderTabs={renderTabs} />)}
    {errors && <button type="button" className="project-reader-error" title={errors} onClick={() => setRetry(value => value + 1)}>
      <CircleAlert size={13} />{tr("部分会话读取失败，点此重试")}</button>}
  </>;
}

export function ProjectLaunchButtons({ project, path, busy, model, prepare, onMenu }) {
  const tr = useTranslation();
  const label = model.quick ? tr("使用 {0} 新建会话", model.quick.title) : tr("选择会话来源");
  return <>
    <button type="button" className="icon-button" aria-label={project + " · " + label} title={label}
      data-terminal-location={path} disabled={busy || model.launching}
      onClick={event => { prepare(); model.onQuick(path, event.currentTarget); }}>
      <Plus size={16} />
    </button>
    <button type="button" className="icon-button project-choose" aria-label={tr("为 {0} 选择会话来源和账号", project)}
      title={tr("选择会话来源和账号")} aria-haspopup="menu" data-terminal-location={path}
      disabled={busy || model.launching} onClick={event => { prepare(); onMenu(path, event.currentTarget); }}>
      <ChevronDown size={15} />
    </button>
  </>;
}
