import { mobileText } from "./language.mjs";
import { desktopEntryAccount } from "./session-catalog.mjs";
import React, { useState } from "react";
import { ChevronDown, ChevronRight, Monitor } from "lucide-react";

// The desktop programs of the agents this computer has, among the side
// panel's tools (GET /api/mobile/apps). Each opens in the
// remote window; a program with several accounts opens on the default
// window or, from the list under it, on one account's.

export const appKey = (app, account = "") => "app:" + app + (account ? ":" + account : "");

export function AppTools({ apps, active, onOpen }) {
  const [open, setOpen] = useState(() => new Set());
  return (apps || []).map(app => {
    const accounts = app.accounts || [];
    const entry = desktopEntryAccount(app);
    const hasPreference = Boolean(app.preferred_desktop);
    const expanded = open.has(app.id);
    const toggle = () => setOpen(previous => {
      const next = new Set(previous);
      if (next.has(app.id)) next.delete(app.id); else next.add(app.id);
      return next;
    });
    return <React.Fragment key={app.id}>
      <div className="tool-row">
        <button type="button" className="tool-link" disabled={!entry}
          title={!entry ? mobileText("会话状态已变化，请重新选择。") : undefined}
          aria-current={entry && active === appKey(app.id, entry.id) ? "page" : undefined}
          onClick={() => onOpen(app, entry.id, entry.title)}>
          <Monitor size={19} /><span>{app.title}</span>
        </button>
        {(accounts.length > 0 || hasPreference) && <button type="button" className="icon-button tool-expand" aria-expanded={expanded}
          aria-label={mobileText("{0} 的账号窗口", app.title)} onClick={toggle}>{expanded ? <ChevronDown size={16} /> : <ChevronRight size={16} />}</button>}
      </div>
      {expanded && hasPreference && <button type="button" className="tool-link tool-sub"
        aria-current={active === appKey(app.id) ? "page" : undefined} onClick={() => onOpen(app, "")}>
        <span>{mobileText("默认账号")}</span>
      </button>}
      {expanded && accounts.map(account => <button key={account.id} type="button" className="tool-link tool-sub"
        aria-current={active === appKey(app.id, account.id) ? "page" : undefined} onClick={() => onOpen(app, account.id, account.title)}>
        <span>{account.title || mobileText("未命名账号")}</span>
      </button>)}
    </React.Fragment>;
  });
}
