import React, { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { MessageSquare, Monitor, TerminalSquare } from "lucide-react";
import { chatKey } from "./project-agents.mjs";
import { AgentIcon } from "./agent-icon";
import { AgentLaunchForm, AgentMenuItems } from "./agents.jsx";
import { accountCaption } from "./account-privacy";
import { InlineSelect } from "./inline-select";
import { inSelectPopup } from "./select-popup";
import { useTranslation } from "./interface-language.mjs";
import { TERMINAL_LIMIT } from "./session-order.mjs";
import {
  autoSelectionUnavailable,
  defaultTerminalAccount,
  eligibleAutoAccounts,
  reconcileTerminalAccount,
  terminalWorktreeNameValid,
  terminalWorktreeRequest,
} from "./terminal-menu-state.mjs";

export function TerminalMenu({ choice, busy, atLimit = false, profiles, usesOfficialCLI, agents, appAccounts, onClose, onSelect,
  builtinEnabled, builtinAgent, chats = [], accountLabel, onChat, desktops = [], onDesktop, fallback = "" }) {
  const tr = useTranslation();
  const accounts = useMemo(() => profiles.accounts?.filter(profile => !profile.browser_profile || profile.email) ?? null, [profiles.accounts]);
  const menu = useRef(null);
  const [configuring, setConfiguring] = useState(false);
  // The declared agent whose launch form shows instead of the menu.
  const [launching, setLaunching] = useState(null);
  const form = configuring || Boolean(launching);
  const [account, setAccount] = useState("auto");
  const [handoff, setHandoff] = useState(false);
  const [worktree, setWorktree] = useState(false);
  const [worktreeName, setWorktreeName] = useState("");
  const manualAccount = useRef(false);
  const manualHandoff = useRef(false);
  const close = useRef(onClose);
  close.current = onClose;
  useLayoutEffect(() => {
    const node = menu.current;
    const anchor = choice.anchor;
    if (!anchor?.isConnected) {
      close.current();
      return;
    }
    anchor.setAttribute("aria-expanded", "true");
    anchor.setAttribute("aria-controls", "terminal-create-menu");
    node.querySelector("button:not(:disabled)")?.focus();
    const dismiss = (restoreFocus = false) => {
      if (restoreFocus) anchor.focus();
      close.current();
    };
    const outside = (event) => {
      if (node.contains(event.target) || anchor.contains(event.target)) return;
      if (inSelectPopup(node, event.target)) return;
      dismiss();
    };
    const keydown = (event) => {
      if (event.defaultPrevented) return;
      if (event.key === "Escape" || !form && event.key === "Tab") {
        if (event.key === "Escape") event.preventDefault();
        event.stopPropagation();
        dismiss(true);
      } else if (!form && ["ArrowDown", "ArrowUp", "Home", "End"].includes(event.key)) {
        event.preventDefault();
        const items = [...node.querySelectorAll("button:not(:disabled)")];
        const index = items.indexOf(document.activeElement);
        const next = event.key === "Home" ? 0 : event.key === "End" ? items.length - 1
          : (index + (event.key === "ArrowDown" ? 1 : -1) + items.length) % items.length;
        items[next]?.focus();
      }
    };
    const closeCommand = () => dismiss(true);
    document.addEventListener("click", outside, true);
    document.addEventListener("keydown", keydown);
    document.addEventListener("cage-close-modal", closeCommand);
    return () => {
      anchor.setAttribute("aria-expanded", "false");
      anchor.removeAttribute("aria-controls");
      document.removeEventListener("click", outside, true);
      document.removeEventListener("keydown", keydown);
      document.removeEventListener("cage-close-modal", closeCommand);
    };
  }, [choice, form]);

  const applyAccount = (id, { userInitiated = false } = {}) => {
    if (userInitiated) {
      manualAccount.current = true;
      manualHandoff.current = false;
    }
    setAccount(id);
    if (userInitiated || !manualHandoff.current) {
      setHandoff(id === "auto" && profiles.scheduling.switch_policy === "allow");
    }
  };
  const selectAccount = (id) => applyAccount(id, { userInitiated: true });
  useEffect(() => {
    if (!configuring) return;
    const next = reconcileTerminalAccount({
      account,
      accounts,
      manual: manualAccount.current,
    });
    if (next !== account) applyAccount(next);
  }, [configuring, account, accounts, profiles.scheduling?.switch_policy]);
  const configureCode = () => {
    if (!usesOfficialCLI) { onSelect(builtinAgent.terminal.kind); return; }
    manualAccount.current = false;
    manualHandoff.current = false;
    applyAccount(defaultTerminalAccount(accounts));
    setWorktree(false);
    setWorktreeName("");
    setConfiguring(true);
    void profiles.load();
  };
  const startAgent = (options) => onSelect("agent", "", undefined, options);
  if (launching) {
    return <AgentLaunchForm menuRef={menu} agent={launching} apps={appAccounts} busy={busy} onStart={startAgent} />;
  }
  if (configuring && builtinEnabled) {
    const eligible = eligibleAutoAccounts(accounts);
    const autoDisabled = autoSelectionUnavailable(accounts);
    const worktreeError = worktree && !terminalWorktreeNameValid(worktreeName);
    const sources = account === "auto" ? eligible : (accounts || []).filter(a => a.id === account);
    const hasBackup = sources.some(a => a.handoff_group && eligible.some(other =>
      other.id !== a.id && other.handoff_group === a.handoff_group));
    const handoffNote = account === "login" ? "登录后按该账号的接续分组查找备用账号。"
      : hasBackup ? "使用同一接续分组内的可用账号。"
      : "目前没有同组备用账号。在账号管理中设置接续分组并启用备用账号后生效。";
    return <div ref={menu} id="terminal-create-menu" className="terminal-create-menu terminal-create-form"
      role="group" aria-label={tr("{0} 终端", builtinAgent?.title)}>
      <label>{tr("启动账号")}
        <InlineSelect aria-label={tr("启动账号")} value={account} disabled={busy} onValueChange={selectAccount}>
          <option value="auto" disabled={autoDisabled}>{tr("自动选择账号")}</option>
          {(accounts || []).map(a => <option key={a.id} value={a.id}>
            {accountCaption(a, profiles.hideNames, tr)}{a.status === "ready" ? "" : " · " + tr("需要登录")}
          </option>)}
          <option value="login">{tr("在此终端登录")}</option>
        </InlineSelect>
      </label>
      <label className="check-line"><input type="checkbox" checked={handoff} disabled={busy}
        onChange={e => { manualHandoff.current = true; setHandoff(e.target.checked); }} />{tr("额度用尽后自动接续")}</label>
      {handoff && <small>{tr(handoffNote)}</small>}
      <label className="check-line"><input type="checkbox" checked={worktree} disabled={busy}
        onChange={e => setWorktree(e.target.checked)} />{tr("在独立 Git 工作树中启动")}</label>
      {worktree && <>
        <label className="terminal-worktree-name">{tr("工作树名称")}
          <input type="text" value={worktreeName} disabled={busy} maxLength={64} spellCheck={false} autoComplete="off"
            placeholder={tr("留空自动生成")} aria-invalid={worktreeError || undefined}
            aria-describedby="terminal-worktree-note" onChange={e => setWorktreeName(e.target.value)} />
        </label>
        {worktreeError && <small role="alert">{tr("名称只能包含字母、数字、- 和 _，以字母或数字开头，最多 64 个字符，且不能全为数字")}</small>}
        <small id="terminal-worktree-note">{tr("工作树位于项目的 .claude/worktrees/<名称>，分支为 worktree-<名称>。项目需是 Git 仓库根目录；项目组的附加文件夹仍使用原目录。归档或删除会话不会删除工作树文件或分支。")}</small>
      </>}
      <button className="primary" disabled={busy || (autoDisabled && account === "auto") || worktreeError}
        onClick={() => onSelect(builtinAgent.terminal.kind, account, handoff, undefined, terminalWorktreeRequest(worktree, worktreeName))}>{tr("打开终端")}</button>
    </div>;
  }
  return (
    <div ref={menu} id="terminal-create-menu" className="menu terminal-create-menu" role="menu" aria-label={choice.split?.side === "right" ? tr("向右拆分") : choice.split?.side === "bottom" ? tr("向下拆分") : tr("新建终端")}
      aria-describedby={atLimit ? "terminal-limit-note" : undefined}>
      {atLimit && <p id="terminal-limit-note" className="terminal-limit-note">
        {tr("最多同时运行 {0} 个终端，请先关闭或归档不用的会话", TERMINAL_LIMIT)}
      </p>}
      {fallback && <p className="terminal-limit-note" role="status">{fallback}</p>}
      {builtinEnabled && <button role="menuitem" disabled={busy || atLimit} onClick={configureCode}>
        <AgentIcon />{tr("{0} 终端", builtinAgent.title)}
      </button>}
      <AgentMenuItems agents={agents} apps={appAccounts} disabled={busy || atLimit} onStart={startAgent} onConfigure={setLaunching} />
      <button role="menuitem" disabled={busy || atLimit} onClick={() => onSelect("shell")}>
        <TerminalSquare size={16} />{tr("普通终端")}
      </button>
      {!choice.split && (chats.length > 0 || desktops.length > 0) && <>
        <div className="menu-separator" role="separator" />
        {chats.map(chat => {
          const label = [chat.agentTitle, chat.sourceTitle || chat.kind,
            accountLabel(chat.agent, chat.account, chat.account_title)].join(" · ");
          return <button key={chatKey(chat)} type="button" role="menuitem" disabled={busy} title={label}
            onClick={() => onChat({ ...chat, workspace: choice.path })}>
            <MessageSquare size={15} /><span className="project-chat-option">{label}</span>
          </button>;
        })}
        {desktops.map(item => {
          const windowLabel = !item.builtin && item.account === "default" ? tr("应用默认窗口") : item.label;
          const label = tr("打开 {0}", [item.title, tr("桌面版"), windowLabel].filter(Boolean).join(" · "));
          return <button key={item.agent + "/" + item.account} type="button" role="menuitem" disabled={busy || item.pending}
            title={label} onClick={() => onDesktop(item)}>
            <Monitor size={15} /><span className="project-chat-option">{label}</span>
          </button>;
        })}
      </>}
    </div>
  );
}
