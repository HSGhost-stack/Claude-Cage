import { mobileText } from "./language.mjs";
import React, { useEffect, useRef, useState } from "react";
import { Check, ChevronDown, Info, Monitor, Pencil, Trash2, X } from "lucide-react";
import { deviceCommand } from "./device-navigation.mjs";
import { canSwitch, deviceList, interfaceNotice, interfaceReasons, shellCan } from "./device-shell.mjs";
import "./device-switcher.css";

// The phone app keeps every computer it has paired with. The heading of the
// side panel names the computer shown; with more than one, it opens a list
// to switch to another (connecting a saved one), rename or remove one. The
// app answers by sending the list again (the "cage-devices" event).

function useDevices() {
  const [state, setState] = useState(() => window.__cageDevices || { current: "", devices: [] });
  useEffect(() => {
    const update = event => setState(event.detail || { current: "", devices: [] });
    window.addEventListener("cage-devices", update);
    if (window.__cageDevices) setState(window.__cageDevices);
    return () => window.removeEventListener("cage-devices", update);
  }, []);
  return state;
}

export function DeviceHeading({ name }) {
  const devices = useDevices();
  const shell = window.__cageShell;
  const [open, setOpen] = useState(false);
  const title = name || mobileText("远程工作台");
  if (!canSwitch(shell, devices)) {
    return <header className="drawer-heading"><Monitor size={18} /><h2>{title}</h2></header>;
  }
  return <header className="drawer-heading">
    <button type="button" className="device-heading" aria-haspopup="dialog" aria-label={mobileText("切换电脑，当前 {0}", title)}
      onClick={() => setOpen(true)}>
      <Monitor size={18} /><h2>{title}</h2><ChevronDown size={16} />
    </button>
    {open && <DeviceDialog devices={devices} shell={shell} onClose={() => setOpen(false)} />}
  </header>;
}

function DeviceDialog({ devices, shell, onClose }) {
  const panel = useRef(null);
  const [editing, setEditing] = useState("");
  const [draft, setDraft] = useState("");
  const [removing, setRemoving] = useState("");
  useEffect(() => { panel.current.showModal(); }, []);
  const list = deviceList(devices);
  const select = id => { if (id !== devices.current) deviceCommand("select", { id }); onClose(); };
  const rename = id => { deviceCommand("rename", { id, name: draft.trim() }); setEditing(""); };
  return <dialog className="session-dialog device-dialog" ref={panel} aria-label={mobileText("切换电脑")}
    onCancel={event => { event.preventDefault(); onClose(); }}>
    <h2>{mobileText("切换电脑")}</h2>
    <ul className="device-list">{list.map(device => <li key={device.id}>
      {editing === device.id ? <form className="device-rename" onSubmit={event => { event.preventDefault(); rename(device.id); }}>
        <input autoFocus value={draft} maxLength={120} aria-label={mobileText("电脑名称")}
          placeholder={mobileText("留空则使用电脑自己的名称")} onChange={event => setDraft(event.target.value)} />
        <button type="submit" aria-label={mobileText("保存名称")}><Check size={16} /></button>
        <button type="button" aria-label={mobileText("取消")} onClick={() => setEditing("")}><X size={16} /></button>
      </form> : removing === device.id ? <div className="device-remove">
        <span>{mobileText("从手机移除 {0}？之后要重新扫码配对。", device.name || mobileText("这台电脑"))}</span>
        <button type="button" className="danger" onClick={() => { deviceCommand("forget", { id: device.id }); setRemoving(""); }}>{mobileText("移除")}</button>
        <button type="button" onClick={() => setRemoving("")}>{mobileText("取消")}</button>
      </div> : <div className="device-row">
        <button type="button" className="device-select" aria-current={device.id === devices.current ? "true" : undefined} onClick={() => select(device.id)}>
          <Monitor size={17} /><span><strong>{device.name || mobileText("未命名电脑")}</strong>
            <small>{device.id === devices.current ? mobileText("正在查看") : device.connected === false ? mobileText("未连接，点按连接") : mobileText("已连接")}</small></span>
        </button>
        {shellCan(shell, "device-rename") && <button type="button" className="icon-button" aria-label={mobileText("重命名 {0}", device.name || "")}
          onClick={() => { setDraft(device.name || ""); setEditing(device.id); setRemoving(""); }}><Pencil size={15} /></button>}
        {shellCan(shell, "device-forget") && <button type="button" className="icon-button" aria-label={mobileText("移除 {0}", device.name || "")}
          onClick={() => { setRemoving(device.id); setEditing(""); }}><Trash2 size={15} /></button>}
      </div>}
    </li>)}</ul>
    <footer><button type="button" onClick={onClose}>{mobileText("关闭")}</button></footer>
  </dialog>;
}

// InterfaceNotice says when the page is the app's own interface because the
// computer's could not be used. Only the phone app serves /link-shell.json.
export function InterfaceNotice() {
  const [reason, setReason] = useState("");
  useEffect(() => {
    if (!window.__cageShell) return;
    let live = true;
    fetch("/link-shell.json", { credentials: "same-origin" }).then(r => r.ok ? r.json() : null)
      .then(info => { if (live) setReason(interfaceNotice(info)); }).catch(() => {});
    return () => { live = false; };
  }, []);
  if (!reason) return null;
  return <p className="interface-notice" role="status"><Info size={14} />
    <span>{mobileText("正在使用 App 内置界面：{0}", mobileText(interfaceReasons[reason]))}</span></p>;
}
