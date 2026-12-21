import React, { useEffect, useState } from "react";
import { api } from "./api";
import { RefreshCw } from "lucide-react";
import { desktopPackages, installedDesktops, requestDesktopUpdate } from "./environment-desktops.mjs";
import { nativeProvider } from "./native-session-adapter.mjs";
import { desktopAvailability } from "./plugin-desktop-app-state.mjs";
import { SafetyMessage } from "./safety-message";
import { useTranslation } from "./interface-language.mjs";

export function EnvironmentVersions({ status, onConfirm, agents, desktopPages, builtinDesktop }) {
  const tr = useTranslation();
  const [data, setData] = useState(null), [desktops, setDesktops] = useState([]), [error, setError] = useState(""), [loading, setLoading] = useState(false), [starting, setStarting] = useState(false);
  const packages = JSON.stringify(desktopPackages(agents, desktopPages, builtinDesktop));
  const readDesktops = () => status.vm_running ? installedDesktops(JSON.parse(packages), api) : Promise.resolve([]);
  const refresh = async () => {
    setLoading(true);
    try {
      const [versions, desktopState] = await Promise.all([api("/environment/versions"), readDesktops()]);
      setData(versions);
      setDesktops(desktopState);
      setError("");
    } catch (e) { setError(e.message); }
    finally { setLoading(false); }
  };
  useEffect(() => {
    let live = true;
    setLoading(true);
    Promise.all([api("/environment/versions"), readDesktops()])
      .then(([next, desktopState]) => {
        if (!live) return;
        setData(next);
        setDesktops(desktopState);
        setError("");
      })
      .catch((e) => { if (live) setError(e.message); })
      .finally(() => { if (live) setLoading(false); });
    return () => { live = false; };
  }, [status.vm_running, status.job?.running, packages]);
  const busy = Boolean(status.job?.running) || starting;
  const update = async (tools) => {
    if (!(await onConfirm({
      title: tools ? "更新环境工具？" : "更新环境组件？",
      body: "请先保存浏览器和编辑器中的内容。浏览器、编辑器会短暂重启，编辑器内的终端可能结束；工作台终端、项目文件和登录状态会保留。",
      confirm: tools ? "更新工具" : "更新组件",
    }))) return;
    setStarting(true); setError("");
    try { await api(tools ? "/environment/tools" : "/environment/update", {}); }
    catch (e) { setError(e.message); }
    finally { setStarting(false); }
  };
  const updateDesktop = async desktop => {
    setStarting(true); setError("");
    try {
      let job = await requestDesktopUpdate(desktop, api, onConfirm, tr);
      if (!job) return;
      while (job?.running) {
        await new Promise((resolve) => setTimeout(resolve, 500));
        job = await api("/agent/jobs/" + job.id);
      }
      if (job?.error || job?.canceled) throw new Error(job.error || tr("操作已取消"));
      await refresh();
    } catch (e) {
      setError(e.message);
      const latest = await readDesktops();
      setDesktops(latest);
    } finally {
      setStarting(false);
    }
  };
  const componentLabels = { current: "已同步", update_required: "需要更新", stopped: "环境已停止", unknown: "暂时无法确认" };
  const toolNames = { chromium: "Chromium", firefox: "Firefox ESR", code_server: "文件编辑器", [nativeProvider(agents).id]: nativeProvider(agents).title + " CLI", mise: "工具版本管理器", node: "Node.js", python: "Python", git: "Git", gh: "GitHub CLI", proxy: "代理核心" };
  const toolRows = data?.tools ? Object.entries(toolNames).filter(([key]) => data.tools[key]) : [];
  return (
    <section className="environment-versions" aria-label={tr("环境版本")}>
      <h4>{tr("版本与组件")}</h4>
      <div className="setting-summary-row"><span>{tr("控制服务")}</span><strong>{data?.controller?.version || "—"}</strong></div>
      <div className="setting-summary-row"><span>{tr("环境组件")}</span><strong>{componentLabels[data?.components?.status] ? tr(componentLabels[data.components.status]) : (loading ? tr("正在读取…") : tr("暂时无法确认"))}</strong></div>
      {(toolRows.length > 0 || desktops.length > 0) && <table className="environment-tool-table">
        <thead><tr><th>{tr("工具")}</th><th>{tr("当前版本")}</th><th>{tr("受管版本")}</th></tr></thead>
        <tbody>
          {toolRows.map(([key, name]) => <tr key={key}><td>{tr(name)}</td><td>{data.tools[key]?.current || "—"}</td><td>{tr(data.tools[key]?.required || "—")}</td></tr>)}
          {desktops.map(({path, title, state}) => <tr key={path}><td>{title}</td><td>{state.version ? `v${state.version}` : "—"}</td><td>{tr("官方软件源")}</td></tr>)}
        </tbody>
      </table>}
      {(error || data?.error) && <p role="alert" className="error-message"><SafetyMessage message={error || data.error} /></p>}
      <div className="environment-version-actions">
        {/* A fixed label keeps the buttons after it in place while reading. */}
        <button disabled={loading || busy} aria-busy={loading} onClick={refresh}><RefreshCw size={14} className={loading ? "spin" : undefined} aria-hidden="true" />{tr("刷新版本")}</button>
        {data?.components?.update_required && <button className="primary" disabled={busy || !status.vm_running} onClick={() => update(false)}>{tr("更新环境组件")}</button>}
        <button disabled={busy || !data?.tools_update_allowed} onClick={() => update(true)}>{tr("更新环境工具")}</button>
        {desktops.map(desktop => <button key={desktop.path} disabled={busy || loading || desktop.state.busy || !desktopAvailability(status).maintain}
          onClick={() => updateDesktop(desktop)}>{tr("更新 {0}", desktop.title)}</button>)}
      </div>
      <p className="field-help">{tr("组件更新保留虚拟磁盘与终端。工具更新需先启动环境并同步组件，依赖通过已选代理下载；无需放行业务网络，也不会自动恢复已暂停的外网。")}</p>
    </section>
  );
}
