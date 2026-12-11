import React, { useCallback, useEffect, useState } from "react";
import { CircleAlert, Download, LoaderCircle, Trash2, TriangleAlert } from "lucide-react";
import { api } from "./api";
import claudeLogo from "./claude-logo.svg";
import { translate, useTranslation } from "./interface-language.mjs";
import { localizeBackendMessage } from "./backend-message.mjs";
import { claudeComponentInstalled, claudeComponentTexts, claudeDesktopComponent, withClaudeComponentEntries } from "./claude-components-state.mjs";

// The plugin page's part of this fork's removable Claude parts; see
// claude-components-state.mjs.

const pause = ms => new Promise(resolve => setTimeout(resolve, ms));

// useClaudeComponents reads which parts are installed and changes them.
// revision is anything that changes when the list may have: it is read again.
export function useClaudeComponents(revision, onChanged) {
  const [components, setComponents] = useState(null);
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const refresh = useCallback(async () => {
    try {
      const value = await api("/claude-components");
      if (Array.isArray(value?.components)) setComponents(value.components);
    } catch {
      // Locked, or an application without this list: keep what is shown.
    }
  }, []);
  useEffect(() => { refresh(); }, [refresh, revision]);
  const change = useCallback(async (name, action) => {
    setBusy(`${action}:${name}`);
    setError("");
    try {
      let reply = await api(`/claude-components/${name}/${action}`, {});
      if (!Array.isArray(reply?.components)) {
        // Removing Desktop is a job: wait for it, then read the list.
        while (reply?.running) {
          await pause(500);
          reply = await api("/agent/jobs/" + reply.id);
        }
        if (reply?.error || reply?.canceled) throw new Error(reply.error || translate("操作已取消"));
        reply = await api("/claude-components");
      }
      if (Array.isArray(reply?.components)) setComponents(reply.components);
      onChanged?.(name);
      return true;
    } catch (e) {
      setError(e.message);
      return false;
    } finally {
      setBusy("");
    }
  }, [onChanged]);
  const install = useCallback(name => change(name, "install"), [change]);
  const remove = useCallback(async (name, onConfirm) => {
    const texts = claudeComponentTexts[name];
    if (name === claudeDesktopComponent) {
      // Asked before the question, so nobody confirms a removal that is then refused.
      const desktop = await api("/claude-desktop").catch(() => null);
      if (desktop?.any_running ?? desktop?.running) {
        setError("请先保存工作并关闭所有 Claude Desktop 窗口，再卸载。");
        return false;
      }
    }
    if (onConfirm && !(await onConfirm({ title: translate("卸载 {0}？", translate(texts.title)), body: translate(texts.removal), confirm: translate("卸载") }))) return false;
    return change(name, "remove");
  }, [change]);
  return { components, busy, error, install, remove, refresh };
}

// withClaudeComponents hands the parts to the plugin page with its model.
export const withClaudeComponents = (model, parts) => ({ ...model, components: parts });

export const claudeComponentEntries = (entries, model) => withClaudeComponentEntries(entries, model.components?.components, claudeLogo);

export const claudeComponentShown = (parts, name) => claudeComponentInstalled(parts?.components, name);

// RemovedClaudeComponents lists removed parts in the plugin sidebar, where
// they can be installed again without the market having been read.
export function RemovedClaudeComponents({ entries, Section, render }) {
  const tr = useTranslation();
  const [open, setOpen] = useState(true);
  const removed = entries.filter(entry => entry.component);
  if (!removed.length) return null;
  return <Section title={tr("未安装的内置功能")} count={removed.length} open={open} onToggle={() => setOpen(value => !value)}>{removed.map(render)}</Section>;
}

// ClaudeComponentPage is the plugin page of one part.
export function ClaudeComponentPage({ entry, model, onConfirm }) {
  const tr = useTranslation();
  const parts = model.components;
  const name = entry.name, texts = claudeComponentTexts[name], installed = Boolean(entry.plugin);
  const working = Boolean(parts?.busy) || Boolean(model.busy);
  const removing = parts?.busy === `remove:${name}`, installing = parts?.busy === `install:${name}`;
  return (
    <article className="plugin-page">
      <header className="plugin-hero">
        <span className="plugin-icon picture" aria-hidden="true" style={{ "--plugin-icon-size": "96px" }}>
          <img src={claudeLogo} alt="" draggable="false" />
        </span>
        <div className="plugin-hero-text">
          <div className="plugin-hero-name"><h2>{tr(texts.title)}</h2><code>{name}</code></div>
          <div className="plugin-hero-meta">
            <span>{tr("内置")}</span>
            <span className={`plugin-state ${installed ? "online" : ""}`}><i />{installed ? tr("已安装") : tr("可安装")}</span>
          </div>
          <p>{tr(texts.description)}</p>
          <div className="plugin-hero-actions">
            {installed ? <button type="button" disabled={working} onClick={() => parts.remove(name, onConfirm)}>
              {removing ? <LoaderCircle size={15} className="spin" /> : <Trash2 size={15} />}{removing ? tr("正在卸载…") : tr("卸载")}
            </button> : <button type="button" className="primary" disabled={working} onClick={() => parts.install(name)}>
              {installing ? <LoaderCircle size={15} className="spin" /> : <Download size={15} />}{installing ? tr("正在安装…") : tr("安装")}
            </button>}
          </div>
        </div>
      </header>
      {parts?.error && <div className="plugin-banner problem" role="alert"><TriangleAlert size={17} /><div>
        <strong>{tr("操作失败")}</strong>
        <p>{localizeBackendMessage(parts.error, tr)}</p>
      </div></div>}
      <div className="plugin-banner" role="status"><CircleAlert size={17} /><div>
        <strong>{tr("卸载")}</strong>
        <p>{tr(texts.removal)}</p>
      </div></div>
    </article>
  );
}
