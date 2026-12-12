import React, { useEffect, useRef, useState } from "react";
import { KeyRound, Network, Plus, RefreshCw, Trash2 } from "lucide-react";
import { api } from "./api";
import { Modal } from "./modal";
import "./password-vault.css";
import "./plugin-secrets.css";
import { useTranslation } from "./interface-language.mjs";
import { consoleHost, describeInject, nodeLabel, releaseReminder, splitHosts } from "./plugin-secrets-state.mjs";

// The 「密钥」 page: secrets and network credentials plugins keep in Cage's
// vault, the nodes each plugin may use, and the usage log. Values are typed
// here or in the request window and are never shown again.
export function PluginSecretSettings({ onConfirm }) {
  const tr = useTranslation();
  const [store, setStore] = useState(null);
  const [error, setError] = useState(""), [message, setMessage] = useState("");
  const [busy, setBusy] = useState(false), [rotating, setRotating] = useState(null), [value, setValue] = useState("");
  const [adding, setAdding] = useState(null);
  const alive = useRef(true);
  const refresh = async () => {
    const data = await api("/plugin-vault");
    if (alive.current) setStore(data);
  };
  useEffect(() => {
    alive.current = true;
    refresh().catch(failure => alive.current && setError(failure.message));
    return () => { alive.current = false; };
  }, []);
  const run = async (input, success) => {
    setBusy(true); setError(""); setMessage("");
    try {
      await api("/plugin-vault", input);
      setRotating(null); setAdding(null); setValue("");
      await refresh();
      setMessage(success);
    } catch (failure) { if (alive.current) setError(failure.message); }
    finally { if (alive.current) setBusy(false); }
  };
  if (!store) return <section className="vault-settings"><div className="section-title"><h3>{tr("密钥")}</h3></div>{error ? <p className="account-error" role="alert">{error}</p> : <p>{tr("正在读取密钥…")}</p>}</section>;
  const nodes = store.nodes || [];
  const plugins = store.plugins || [];
  const guestPlugin = name => plugins.find(plugin => plugin.name === name)?.kind === "guest";
  const secretPlugins = plugins.filter(plugin => plugin.hosts?.length);
  return <section className="vault-settings plugin-secrets">
    <div className="section-title"><h3>{tr("密钥")}</h3><p>{tr("插件使用的密钥加密保存在这台电脑，随 Cage 一起解锁和锁定。插件只拿到名称，发送请求时由 Cage 在电脑上填入密钥。")}</p></div>
    {!store.unlocked && <p className="account-error" role="status">{tr("Cage 已锁定：解锁后才能添加、更换或使用密钥。")}</p>}
    {error && <p className="account-error" role="alert">{tr(error)}</p>}
    {message && <p role="status">{message}</p>}
    <div className="vault-toolbar plugin-secrets-toolbar">
      <span />
      <button disabled={busy || !secretPlugins.length || !store.unlocked} onClick={() => setAdding({ plugin: secretPlugins[0]?.name || "", label: "", hosts: "", type: "header", name: "Authorization", prefix: "Bearer ", field: "", value: "" })}><Plus size={15} />{tr("添加密钥")}</button>
    </div>
    {adding && <form className="vault-editor" onSubmit={event => {
      event.preventDefault();
      const inject = adding.type === "json" ? { type: "json", field: adding.field } : adding.type === "query" ? { type: "query", name: adding.name } : { type: "header", name: adding.name, ...(adding.prefix ? { prefix: adding.prefix } : {}) };
      void run({ action: "add", plugin: adding.plugin, value: adding.value, secret: { label: adding.label, hosts: splitHosts(adding.hosts), inject } }, tr("密钥已保存"));
    }}>
      <h4>{tr("添加密钥")}</h4>
      <fieldset disabled={busy}>
        <label>{tr("插件")}<select value={adding.plugin} onChange={event => setAdding({ ...adding, plugin: event.target.value })}>{secretPlugins.map(plugin => <option key={plugin.name} value={plugin.name}>{plugin.title}</option>)}</select></label>
        <label>{tr("名称")}<input maxLength={80} value={adding.label} onChange={event => setAdding({ ...adding, label: event.target.value })} /></label>
        <label>{tr("可发送到的网站（逗号分隔）")}<input required placeholder="api.example.com, *.example.com" value={adding.hosts} onChange={event => setAdding({ ...adding, hosts: event.target.value })} /></label>
        <small>{tr("插件允许的范围：{0}", (secretPlugins.find(plugin => plugin.name === adding.plugin)?.hosts || []).join(", "))}</small>
        <label>{tr("填入位置")}<select value={adding.type} onChange={event => setAdding({ ...adding, type: event.target.value })}>
          <option value="header">{tr("请求头")}</option><option value="query">{tr("查询参数")}</option><option value="json">{tr("JSON 字段")}</option>
        </select></label>
        {adding.type === "json"
          ? <label>{tr("字段名")}<input required maxLength={64} value={adding.field} onChange={event => setAdding({ ...adding, field: event.target.value })} /></label>
          : <label>{tr("名称")}<input required maxLength={64} value={adding.name} onChange={event => setAdding({ ...adding, name: event.target.value })} /></label>}
        {adding.type === "header" && <label>{tr("前缀")}<input maxLength={32} value={adding.prefix} onChange={event => setAdding({ ...adding, prefix: event.target.value })} /></label>}
        <label>{tr("密钥")}<input type="password" autoComplete="off" required maxLength={16384} value={adding.value} onChange={event => setAdding({ ...adding, value: event.target.value })} /></label>
        <div className="vault-actions"><button className="primary" type="submit">{tr("保存密钥")}</button><button type="button" onClick={() => setAdding(null)}>{tr("取消")}</button></div>
      </fieldset>
    </form>}
    {!store.credentials.length && !store.settings?.length ? <div className="vault-empty"><KeyRound size={24} /><p>{tr("还没有插件保存密钥")}</p></div> :
      <div className="vault-list">
        {store.credentials.map(credential => <article className="vault-entry" key={credential.handle}>
          <div className="vault-entry-row">
            <div className="vault-entry-meta">
              <strong>{credential.label || credential.id}</strong>
              <span>{credential.plugin} · {credential.kind === "secret" ? tr("密钥") + " " + credential.masked : credential.kind === "oauth" ? tr("登录") + " " + credential.masked : tr("仅网络")}{credential.ever_released ? " · " : ""}{credential.ever_released && <em className="plugin-secrets-visible">{tr("曾交出")}</em>}{credential.relogin ? " · " : ""}{credential.relogin && <em className="plugin-secrets-visible">{tr("需要重新登录")}</em>}{credential.released ? " · " : ""}{credential.released && <em className="plugin-secrets-visible">{tr("环境内可见")}</em>}</span>
              {credential.kind !== "network" && <span>{tr("可发送到")}：{(credential.hosts || []).filter(host => !(credential.extra_hosts || []).includes(host)).join(", ")} · {describeInject(credential.inject, tr)}</span>}
              {(credential.extra_hosts || []).map(host => <span key={host} className="plugin-secrets-extra">
                <em className="plugin-secrets-visible">{tr("不在插件声明范围内")}</em> {host}
                <button className="text-button" disabled={busy} onClick={() => void run({ action: "unhost", handle: credential.handle, host }, tr("已撤销这个网站"))}>{tr("撤销这个网站")}</button>
              </span>)}
              <span>{tr("出口")}：{nodeLabel(credential, tr)}</span>
              {credential.kind !== "secret" && <span>{credential.node ? tr("登录在环境内浏览器中进行，经节点「{0}」", credential.node_name || credential.node) : tr("登录在环境内浏览器中进行，经环境出口")}</span>}
            </div>
            <div className="vault-entry-actions">
              {credential.kind === "secret" && <button type="button" className="icon-button" title={tr("更换密钥")} aria-label={tr("更换密钥")} disabled={busy || !store.unlocked} onClick={async () => {
                const reminder = releaseReminder(credential, guestPlugin(credential.plugin), tr);
                if (reminder && !await onConfirm({ title: tr("更换前请注意"), body: reminder, confirm: tr("仍然更换") })) return;
                setRotating(credential.handle); setValue("");
              }}><RefreshCw size={14} /></button>}
              <button type="button" className="icon-button vault-delete-btn" title={tr("撤销")} aria-label={tr("撤销")} disabled={busy}
                onClick={async () => { if (await onConfirm({ title: tr("撤销这个凭据？"), body: [tr("{0} · {1}。插件将无法再使用它。已经交给环境的值无法收回，请到服务商处一并作废。", credential.plugin, credential.label || credential.id), releaseReminder(credential, guestPlugin(credential.plugin), tr)].filter(Boolean).join(" "), confirm: tr("撤销"), danger: true })) await run({ action: "revoke", handle: credential.handle }, tr("已撤销")); }}><Trash2 size={14} /></button>
            </div>
          </div>
          <div className="plugin-secrets-controls">
            <label><Network size={14} /><span>{tr("出口")}</span>
              <select disabled={busy} value={credential.node || ""} onChange={event => void run({ action: "node", handle: credential.handle, node: event.target.value }, tr("出口已更改"))}>
                <option value="">{tr("跟随环境出口")}</option>
                {nodes.map(node => <option key={node.id} value={node.id}>{node.name}{node.region ? ` (${node.region})` : ""}{node.online ? "" : " · " + tr("离线")}</option>)}
              </select>
            </label>
            {credential.released && <button className="text-button" disabled={busy} onClick={() => void run({ action: "unrelease", handle: credential.handle }, tr("下次交出前会再次询问"))}>{tr("收回交出许可")}</button>}
            {consoleHost(credential.console_url) && <button className="text-button" disabled={busy} onClick={() => void run({ action: "open_console", handle: credential.handle }, "")}>{tr("打开服务商控制台（{0}）", consoleHost(credential.console_url))}</button>}
          </div>
          {rotating === credential.handle && <form className="vault-inline-verify" onSubmit={event => { event.preventDefault(); void run({ action: "rotate", handle: credential.handle, value }, tr("密钥已更换")); }}>
            <label className="vault-inline-verify-field"><span>{tr("新的密钥")}</span><input type="password" autoComplete="off" autoFocus required maxLength={16384} value={value} onChange={event => setValue(event.target.value)} /></label>
            <div className="vault-inline-verify-actions"><button className="primary" disabled={busy} type="submit">{tr("保存密钥")}</button><button type="button" onClick={() => setRotating(null)}>{tr("取消")}</button></div>
          </form>}
        </article>)}
        {(store.settings || []).map(setting => <article className="vault-entry" key={setting.plugin + "/" + setting.id}>
          <div className="vault-entry-meta"><strong>{setting.title}</strong><span>{setting.plugin} · {tr("设置项")}{setting.guest ? " · " : ""}{setting.guest && <em className="plugin-secrets-visible">{tr("环境内可见")}</em>}</span><span>{tr("在插件的「设置」中更换或清除")}</span></div>
        </article>)}
      </div>}
    {store.approvals?.length > 0 && <section className="vault-blocked"><h4>{tr("插件可以使用的节点")}</h4>{store.approvals.map(approval => <div key={approval.plugin + approval.node}>
      <span>{approval.plugin} · {approval.node_name || approval.node}</span>
      <button disabled={busy} onClick={() => void run({ action: "unapprove", plugin: approval.plugin, node: approval.node }, tr("已收回，绑定到这个节点的凭据会被切断"))}>{tr("收回")}</button>
    </div>)}</section>}
    {store.browser_hosts?.length > 0 && <section className="vault-blocked"><h4>{tr("插件浏览器可以打开的额外网站")}</h4>{store.browser_hosts.map(item => <div key={item.plugin + item.host}>
      <span>{item.plugin} · {item.host} · <em className="plugin-secrets-visible">{tr("不在插件声明范围内")}</em></span>
      <button disabled={busy} onClick={() => void run({ action: "unbrowse", plugin: item.plugin, host: item.host }, tr("已撤销这个网站"))}>{tr("撤销这个网站")}</button>
    </div>)}</section>}
    {store.usage?.length > 0 && <section className="plugin-secrets-usage"><h4>{tr("使用记录")}</h4>
      <table><tbody>{store.usage.slice(0, 100).map((entry, index) => <tr key={index}>
        <td>{new Date(entry.time).toLocaleString()}</td><td>{entry.handle}</td><td>{entry.action}</td><td>{entry.method} {entry.host}</td><td>{entry.code || entry.status || ""}</td>
      </tr>)}</tbody></table>
    </section>}
    {store.legacy_file && <section className="vault-blocked"><h4>{tr("旧版密钥文件")}</h4><div>
      <span>{tr("0.2.5 之前的设置项密钥仍保留在旧文件中，供退回旧版本时使用；新版本不再读取它。")}</span>
      <button disabled={busy} onClick={async () => { if (await onConfirm({ title: tr("清理旧版密钥文件？"), body: tr("删除后无法恢复。之后如果退回 0.2.4 或更早的版本，需要重新填写插件的密钥类设置。"), confirm: tr("清理旧版密钥文件"), danger: true })) await run({ action: "remove_legacy" }, tr("已清理旧版密钥文件")); }}>{tr("清理旧版密钥文件")}</button>
    </div></section>}
    <p className="footnote">{tr("密钥不会同步到其他设备。记录只含时间、插件、目标网站和结果，不含密钥、路径或内容。")}</p>
  </section>;
}

// PluginRequestWindow is Cage's own window for what plugins ask: a secret
// to add or replace, a node to use, a secret to hand over. It shows over
// the workbench, one question at a time.
export function PluginRequestWindow({ ready }) {
  const tr = useTranslation();
  const [pending, setPending] = useState([]), [value, setValue] = useState(""), [label, setLabel] = useState("");
  const [busy, setBusy] = useState(false), [error, setError] = useState(""), [accepted, setAccepted] = useState([]);
  const current = pending[0];
  useEffect(() => {
    if (!ready) return undefined;
    let cancelled = false, timer;
    const poll = async () => {
      try {
        const data = await api("/plugin-vault/requests");
        if (!cancelled) setPending(data.requests || []);
      } catch { /* shown again on the next poll */ }
      if (!cancelled) timer = setTimeout(poll, 2000);
    };
    void poll();
    return () => { cancelled = true; clearTimeout(timer); };
  }, [ready]);
  useEffect(() => { setValue(""); setLabel(current?.label || ""); setError(""); setAccepted([]); }, [current?.id]);
  if (!current) return null;
  const mustAccept = [...(current.extra_hosts || []), ...(current.vendor_outside ? current.vendor_hosts || [] : [])];
  const allAccepted = mustAccept.every(host => accepted.includes(host));
  const tick = host => <label key={host} className="plugin-request-extra">
    <input type="checkbox" checked={accepted.includes(host)} onChange={event => setAccepted(list => event.target.checked ? [...list, host] : list.filter(item => item !== host))} />
    <span><strong>{host}</strong> · <em className="plugin-secrets-visible">{tr("不在插件声明范围内")}</em> · {tr("确认允许这个网站")}</span>
  </label>;
  const declared = (current.hosts || []).filter(host => !(current.extra_hosts || []).includes(host));
  const answer = async allow => {
    setBusy(true); setError("");
    try {
      await api("/plugin-vault", { action: "answer", request: current.id, allow, ...(allow ? { accepted } : {}), ...(current.kind === "secret" && allow ? { value, label } : current.kind === "oauth" && allow ? { label } : {}) });
      setPending(list => list.filter(item => item.id !== current.id));
    } catch (failure) { setError(failure.message); }
    finally { setBusy(false); }
  };
  const title = current.kind === "browser" ? tr("插件「{0}」请求在环境内浏览器中打开网站", current.plugin) : current.kind === "oauth" ? tr("插件「{0}」请求登录 {1}", current.plugin, current.recipe) : current.kind === "secret" ? (current.rotate ? tr("插件「{0}」请求更换密钥", current.plugin) : tr("插件「{0}」请求添加密钥", current.plugin))
    : current.kind === "node" ? tr("插件「{0}」请求经节点联网", current.plugin)
      : current.guest_visible ? tr("插件「{0}」请求把密钥交给环境", current.plugin) : tr("插件「{0}」请求把密钥交给主机插件", current.plugin);
  return <Modal title={title} onClose={() => void answer(false)}>
    <form className="plugin-request" onSubmit={event => { event.preventDefault(); void answer(true); }}>
      {error && <p className="account-error" role="alert">{tr(error)}</p>}
      {current.kind === "secret" && <>
        {current.hint && <p>{current.hint}</p>}
        <dl>
          <dt>{tr("可发送到")}</dt><dd>{declared.join(", ")}</dd>
          <dt>{tr("填入位置")}</dt><dd>{describeInject(current.inject, tr)}</dd>
          {current.node && <><dt>{tr("出口")}</dt><dd>{current.node_name}{current.node_needs_approval ? " · " + tr("首次使用这个节点") : ""}</dd></>}
        </dl>
        <p className="footnote">{tr("密钥只保存在这台电脑。插件拿到的只是名称；请求由 Cage 在电脑上填入密钥后发出，只能发往上面的网站。")}</p>
        {!current.rotate && <label>{tr("名称")}<input maxLength={80} value={label} onChange={event => setLabel(event.target.value)} /></label>}
        <label>{current.rotate ? tr("新的密钥") : tr("密钥")}<input type="password" autoComplete="off" autoFocus required maxLength={16384} value={value} onChange={event => setValue(event.target.value)} /></label>
      </>}
      {current.kind === "oauth" && <>
        <p>{tr("允许后 Cage 会在环境内的浏览器里、用这个凭据单独的资料打开登录页（绑定了节点时经该节点）；登录完成后令牌保存在这台电脑，插件只拿到名称。")}</p>
        <dl>
          <dt>{tr("登录服务")}</dt><dd>{current.vendor_outside ? "" : (current.vendor_hosts || []).join(", ")}{current.first_login ? " · " + tr("首次登录这个服务") : ""}</dd>
          {current.client_id && <><dt>{tr("客户端编号")}</dt><dd>{current.client_id}</dd></>}
          <dt>{tr("可发送到")}</dt><dd>{declared.join(", ")}</dd>
          <dt>{tr("填入位置")}</dt><dd>{describeInject(current.inject, tr)}</dd>
          {current.node && <><dt>{tr("出口")}</dt><dd>{current.node_name}{current.node_needs_approval ? " · " + tr("首次使用这个节点") : ""}</dd></>}
        </dl>
        {!current.rotate && <label>{tr("名称")}<input maxLength={80} value={label} onChange={event => setLabel(event.target.value)} /></label>}
      </>}
      {current.ever_released && <p className="account-error" role="alert">{releaseReminder({ ever_released: true, plugin: current.plugin, console_url: current.console_url }, current.guest_visible, tr)}
        {consoleHost(current.console_url) && <> <button type="button" className="text-button" onClick={() => void api("/plugin-vault", { action: "open_console", handle: current.plugin + "/" + current.credential_id }).catch(() => {})}>{tr("打开服务商控制台（{0}）", consoleHost(current.console_url))}</button></>}</p>}
      {current.kind === "browser" && <p>{tr("允许后，这个插件的凭据可以在环境内的浏览器里打开这个网站。")}</p>}
      {current.kind === "node" && <p>{tr("允许后，这个插件的凭据可以绑定到节点「{0}」，经它联网。以后用同一个节点不再询问，可在设置的「密钥」中收回。", current.node_name)}</p>}
      {current.kind === "release" && <p>{current.guest_visible
        ? tr("插件要拿到密钥「{0}」本身。交出后它在环境里可见，环境里的其他程序（包括其他 Agent）也可能读到。", current.label || current.credential_id)
        : tr("插件要拿到密钥「{0}」本身，在这台电脑上使用。", current.label || current.credential_id)}</p>}
      {mustAccept.length > 0 && <fieldset className="plugin-request-extras"><legend>{tr("插件声明范围以外的网站")}</legend>{mustAccept.map(tick)}</fieldset>}
      <div className="vault-actions">
        <button className="primary" type="submit" disabled={busy || !allAccepted}>{current.kind === "secret" ? tr("保存密钥") : current.kind === "oauth" ? tr("允许并打开登录页") : tr("允许")}</button>
        <button type="button" disabled={busy} onClick={() => void answer(false)}>{current.kind === "secret" ? tr("取消") : tr("拒绝")}</button>
      </div>
    </form>
  </Modal>;
}
