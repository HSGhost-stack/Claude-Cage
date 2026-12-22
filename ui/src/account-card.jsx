import React, { useEffect, useMemo, useState } from "react";
import { Check, Globe2, Layers, Pencil, SlidersHorizontal, Terminal, Trash2 } from "lucide-react";
import { InlineSelect } from "./inline-select";
import { useTranslation } from "./interface-language.mjs";
import "./claude-accounts.css";

// The parts every account card is made of, Claude's and each plugin app's
// alike (item 7): the heading with the name, its status and the
// participation switch; the terminal command; the settings with the number,
// the command name, the egress node and the handoff group; and delete.
// What only one app has (Claude's Code and Desktop sign-ins, its usage
// checks) is passed in by that app's card.

export const accountNumber = (number) => "#" + String(number).padStart(2, "0");

// AccountHeading is the card's top row. lead is put before the avatar (the
// drag handle of an ordered list); badges follow the plan; meta is the row
// under the name. rename.onSave gets the new label; with fallback, an empty
// one saves the fallback instead (Claude's accounts show their address).
// onRenaming hears when the label is being edited.
export function AccountHeading({ lead, avatar, caption, plan, badges, meta, displayName, busy, enabled, onEnabled, rename, onRenaming }) {
  const tr = useTranslation();
  const [renaming, setRenamingState] = useState(false);
  const setRenaming = (value) => { setRenamingState(value); onRenaming?.(value); };
  const [label, setLabel] = useState("");
  const saved = label.trim() || rename?.fallback || "";
  return (
    <div className={`claude-profile-heading${lead ? " has-reorder" : ""}`}>
      {lead}
      <span className="claude-profile-avatar" aria-hidden="true">{avatar}</span>
      <div className="claude-profile-identity">
        {renaming ? <form className="claude-profile-rename" onSubmit={(e) => {
          e.preventDefault();
          void rename.onSave(saved).then((ok) => { if (ok !== false) setRenaming(false); });
        }}>
          <input autoFocus aria-label={tr("账号备注")} maxLength={rename.maxLength || 64} placeholder={rename.placeholder || tr("账号名称")} value={label} onChange={(e) => setLabel(e.target.value)} />
          <button disabled={busy || !saved && !rename.allowEmpty} aria-label={tr("保存备注")}><Check size={15} /></button>
          <button type="button" disabled={busy} onClick={() => setRenaming(false)}>{tr("取消")}</button>
        </form> : <div className="claude-profile-name">
          <h4 title={caption}>{caption}</h4>
          {plan && <span className="claude-profile-plan">{plan}</span>}
          {badges}
          {rename && <button type="button" className="icon-button claude-profile-edit" disabled={busy} aria-label={tr("修改 {0} 的备注", displayName)}
            title={tr("账号备注")} onClick={() => { setLabel(rename.initial || ""); setRenaming(true); }}><Pencil size={13} /></button>}
        </div>}
        {meta && <div className="claude-profile-meta">{meta}</div>}
      </div>
      {onEnabled && <label className="check-line claude-participation" title={enabled ? tr("参与分配") : tr("仅手动选择")}>
        <input type="checkbox" aria-label={tr("参与自动分配")} checked={enabled} disabled={busy}
          onChange={(e) => onEnabled(e.target.checked)} />
        <span className="claude-switch-track" aria-hidden="true" />
      </label>}
    </div>
  );
}

// AccountCommand is how a terminal opens the account, once it has a name.
export function AccountCommand({ command }) {
  const tr = useTranslation();
  return (
    <p className="claude-profile-command">
      <span>{tr(command ? "终端" : "账号命令名")}</span>
      {command ? <code dir="ltr">{command}</code> : <span>{tr("未设置")}</span>}
    </p>
  );
}

// useNodeName names the account's egress node for its chip: "" when it
// follows the environment's.
export function useNodeName(proxySources, nodeId, legacy = false) {
  const tr = useTranslation();
  return useMemo(() => {
    if (!nodeId) return legacy ? tr("已有手动网络") : "";
    for (const source of proxySources || []) {
      const found = source.nodes.find((node) => node.id === nodeId);
      if (found) return found.name;
    }
    return tr("已绑定节点不可用");
  }, [nodeId, legacy, proxySources, tr]);
}

// AccountConfigChips are the settings shown while they are folded.
export function AccountConfigChips({ nodeName, group, launchArgs, onOpen }) {
  const tr = useTranslation();
  const hasLaunchArgs = Array.isArray(launchArgs) && launchArgs.length > 0;
  if (!nodeName && !group && !hasLaunchArgs) return null;
  return (
    <div className="claude-config-chips">
      {nodeName && <button type="button" className="claude-config-chip" onClick={onOpen} title={tr("账号出口")}><Globe2 size={12} /><span>{nodeName}</span></button>}
      {group && <button type="button" className="claude-config-chip" onClick={onOpen} title={tr("接续分组")}><Layers size={12} /><span>{group}</span></button>}
      {hasLaunchArgs && <button type="button" className="claude-config-chip" onClick={onOpen} title={tr("启动参数")}><Terminal size={12} /><span dir="ltr">{launchArgs.join(" ")}</span></button>}
    </div>
  );
}

// AccountConfigToggle opens and folds the settings; the dot says some are set.
export function AccountConfigToggle({ open, marked, onToggle }) {
  const tr = useTranslation();
  return (
    <button type="button" className={`quiet-button claude-config-toggle ${open ? "open" : ""}`} aria-expanded={open} onClick={onToggle}>
      <SlidersHorizontal size={13} />{tr("设置")}
      {marked && <i className="claude-config-dot" aria-hidden="true" />}
    </button>
  );
}

// AccountDetails are the account's fixed facts.
export function AccountDetails({ number, id, email, emailLabel }) {
  const tr = useTranslation();
  return (
    <dl className="claude-account-details">
      {!!number && <div><dt>{tr("Cage 编号")}</dt><dd><bdi>{accountNumber(number)}</bdi></dd></div>}
      <div><dt>{tr("Cage ID")}</dt><dd><code dir="ltr">{id}</code></dd></div>
      {emailLabel && <div><dt>{emailLabel}</dt><dd>{email ? <bdi>{email}</bdi> : "—"}</dd></div>}
    </dl>
  );
}

// AccountNameForm edits the name after `cage`; onSave gets the new name.
export function AccountNameForm({ name, busy, onSave, remark = false }) {
  const tr = useTranslation();
  const [draft, setDraft] = useState(null);
  const saved = name || "";
  const value = draft ?? saved;
  const next = remark ? value.trim() : value;
  const changed = next !== saved && (remark || Boolean(next.trim()));
  return <form className="claude-account-setting-form" onSubmit={(event) => {
    event.preventDefault();
    if (!busy && changed) void onSave(next).then((ok) => { if (ok !== false) setDraft(null); });
  }}>
    <label><span>{remark ? tr("账号备注") : tr("账号命令名")}</span>
      <input dir="auto" autoCapitalize="none" autoComplete="off" spellCheck={false} required={!remark} maxLength={remark ? 40 : undefined}
        placeholder={remark ? tr("账号名称") : "sarah"} value={value} readOnly={busy} onChange={(event) => setDraft(event.target.value)}
        onKeyDown={(event) => { if (event.key === "Escape" && !busy && !event.nativeEvent.isComposing) { event.preventDefault(); setDraft(null); } }} />
    </label>
    <button type="submit" aria-label={remark ? tr("保存备注") : tr("保存名称")} disabled={busy || !changed}>{tr("保存")}</button>
  </form>;
}

// AccountEgressSelect picks the account's egress node; "" follows the
// environment's. legacy is a network set up by hand, kept until changed.
export function AccountEgressSelect({ proxySources, nodeId, legacy = false, displayName, busy, onChange }) {
  const tr = useTranslation();
  const sources = proxySources || [];
  return (
    <label className="claude-config-field"><span>{tr("账号出口")}</span>
      <InlineSelect inline aria-label={displayName + " " + tr("的代理节点")}
        value={nodeId || (legacy ? "legacy" : "")} disabled={busy} onValueChange={onChange}>
        <option value="">{tr("跟随环境出口")}</option>
        {legacy && <option value="legacy" disabled>{tr("已有手动网络")}</option>}
        {nodeId && !sources.some((source) => source.nodes.some((node) => node.id === nodeId)) &&
          <option value={nodeId} disabled>{tr("已绑定节点不可用")}</option>}
        {sources.map((source) => <optgroup label={source.name} key={source.id}>
          {source.nodes.map((node) => <option value={node.id} key={node.id} disabled={Boolean(node.blocked_reason || node.relay_required)}>{node.blocked_reason ? tr("{0}（需迁移）", node.name) : node.name}</option>)}
        </optgroup>)}
      </InlineSelect>
    </label>
  );
}

// AccountGroupForm edits the handoff group: accounts of one group take over
// each other's work.
export function AccountGroupForm({ group, displayName, busy, maxLength = 32, onSave }) {
  const tr = useTranslation();
  const [value, setValue] = useState(group || "");
  useEffect(() => { setValue(group || ""); }, [group]);
  return (
    <form className="claude-account-setting-form" onSubmit={(event) => { event.preventDefault(); void onSave(value); }}>
      <label><span>{tr("接续分组")}</span><input aria-label={tr("{0} 的接续分组", displayName)} value={value} maxLength={maxLength} placeholder={tr("未分组，不跨账号接续")} onChange={(event) => setValue(event.target.value)} /></label>
      <button disabled={busy || value === (group || "")}>{tr("保存")}</button>
    </form>
  );
}

// AccountDeleteButton is the card's last action.
export function AccountDeleteButton({ disabled, title, onClick }) {
  const tr = useTranslation();
  return (
    <button type="button" className="icon-button claude-profile-delete" disabled={disabled} aria-label={tr("删除账号")}
      title={title || tr("删除账号")} onClick={onClick}>
      <Trash2 size={14} />
    </button>
  );
}
