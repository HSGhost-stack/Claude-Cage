import React, { useEffect, useLayoutEffect, useRef, useState, useSyncExternalStore } from "react";
import { createPortal } from "react-dom";
import { TriangleAlert } from "lucide-react";
import {
  dismissDisplaySizeWarning,
  displaySizeWarning,
  displaySizeWarningsVersion,
  subscribeDisplaySizeWarnings,
} from "./display-size-warnings.mjs";
import { useTranslation } from "./interface-language.mjs";

// The keys among `keys` whose display failed to resize and whose warning the
// user has not closed.
function useDisplaySizeWarnings(keys) {
  useSyncExternalStore(subscribeDisplaySizeWarnings, displaySizeWarningsVersion);
  return keys.filter((key) => displaySizeWarning(key));
}

// The row's own link takes focus when the warning button goes away under it.
const rowOf = (element) => element?.closest(".account-desktop-row, .account-desktop-nav") ?? null;
const focusRow = (row) => row?.querySelector(".sidebar-link")?.focus();

function DisplaySizePopover({ anchor, label, onRetry, onDismiss, onClose }) {
  const tr = useTranslation();
  const node = useRef(null);
  const closeRef = useRef(onClose);
  closeRef.current = onClose;
  const [position, setPosition] = useState({ left: 8, top: 8, ready: false });
  useLayoutEffect(() => {
    const element = node.current;
    if (!element || !anchor?.isConnected) {
      closeRef.current();
      return;
    }
    const rect = element.getBoundingClientRect();
    const box = anchor.getBoundingClientRect();
    const width = rect.width || 260;
    const height = rect.height || 120;
    const left = Math.max(8, Math.min(box.left, window.innerWidth - width - 8));
    const top = box.bottom + 4 + height <= window.innerHeight - 8 ? box.bottom + 4 : Math.max(8, box.top - height - 4);
    setPosition({ left, top, ready: true });
    const outside = (event) => {
      if (!element.contains(event.target) && !anchor.contains(event.target)) closeRef.current();
    };
    const keydown = (event) => {
      if (event.key !== "Escape" || event.defaultPrevented) return;
      event.preventDefault();
      event.stopPropagation();
      anchor.focus();
      closeRef.current();
    };
    const dismiss = () => closeRef.current();
    const onScroll = (event) => {
      if (!element.contains(event.target)) dismiss();
    };
    document.addEventListener("click", outside, true);
    document.addEventListener("keydown", keydown);
    document.addEventListener("scroll", onScroll, true);
    document.addEventListener("cage-close-modal", dismiss);
    window.addEventListener("resize", dismiss);
    return () => {
      document.removeEventListener("click", outside, true);
      document.removeEventListener("keydown", keydown);
      document.removeEventListener("scroll", onScroll, true);
      document.removeEventListener("cage-close-modal", dismiss);
      window.removeEventListener("resize", dismiss);
    };
  }, [anchor]);
  useEffect(() => {
    if (position.ready) node.current?.querySelector("button")?.focus();
  }, [position.ready]);
  return createPortal(
    <div
      ref={node}
      className="display-size-popover"
      role="dialog"
      aria-label={tr("{0} 的画面尺寸未能同步", label)}
      style={{ left: position.left, top: position.top, visibility: position.ready ? "visible" : "hidden" }}
    >
      <p>{tr("画面尺寸未能同步，显示比例可能不准确。")}</p>
      <div className="display-size-popover-actions">
        <button type="button" className="primary" onClick={onRetry}>{tr("重试调整")}</button>
        <button type="button" onClick={onDismiss}>{tr("关闭")}</button>
      </div>
    </div>,
    document.body,
  );
}

// DisplaySizeWarning is the warning icon on an application's sidebar row.
// `keys` names the displays it stands for: one for an application row, or
// every Desktop under the collapsed "Claude Desktop" heading.
export function DisplaySizeWarning({ keys, label, className = "" }) {
  const tr = useTranslation();
  const active = useDisplaySizeWarnings(keys);
  const [open, setOpen] = useState(false);
  const button = useRef(null);
  const row = useRef(null);
  const hadFocus = useRef(false);
  const shown = active.length > 0;
  useEffect(() => {
    if (shown) return;
    setOpen(false);
    // The display resized after a retry: keep the keyboard user on the row.
    if (hadFocus.current) {
      hadFocus.current = false;
      if (!document.activeElement || document.activeElement === document.body) focusRow(row.current);
    }
  }, [shown]);
  if (!shown) return null;
  const name = tr("{0} 的画面尺寸未能同步", label);
  return (
    <span
      ref={(element) => { if (element) row.current = rowOf(element); }}
      className={`display-size-warning ${className}`.trim()}
      onFocus={() => { hadFocus.current = true; }}
      onBlur={(event) => { if (!event.currentTarget.contains(event.relatedTarget)) hadFocus.current = false; }}
    >
      <button
        ref={button}
        type="button"
        className="icon-button display-size-warning-button"
        aria-label={name}
        title={name}
        aria-haspopup="dialog"
        aria-expanded={open}
        onClick={() => setOpen((value) => !value)}
      >
        <TriangleAlert size={14} aria-hidden="true" />
      </button>
      {open && (
        <DisplaySizePopover
          anchor={button.current}
          label={label}
          onRetry={() => {
            for (const key of active) displaySizeWarning(key)?.();
          }}
          onDismiss={() => {
            setOpen(false);
            hadFocus.current = false;
            focusRow(row.current);
            for (const key of active) dismissDisplaySizeWarning(key);
          }}
          onClose={() => setOpen(false)}
        />
      )}
    </span>
  );
}
