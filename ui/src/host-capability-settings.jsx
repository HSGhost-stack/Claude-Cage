import React, { useEffect, useState } from "react";
import { CheckCircle2, LoaderCircle, Lock, ShieldAlert, X } from "lucide-react";
import { api } from "./api";
import { InlineSelect } from "./inline-select";
import { useTranslation } from "./interface-language.mjs";
import { formatList, normalizeCapabilityView, normalizeEgress, parseHosts, parsePorts } from "./host-capability-settings.mjs";
import "./notification-settings.css";

// The capability table: for each kind of thing a command or plugin does on
// this computer, whether it runs, is asked about, or is refused. Saved
// through the host tools route, which only this computer's own window may
// use.
export function HostCapabilitySettings() {
  const tr = useTranslation();
  const [view, setView] = useState(normalizeCapabilityView());
  const [egress, setEgress] = useState(normalizeEgress({ state: "unsupported", supported: false }));
  const [portsText, setPortsText] = useState("");
  const [hostsText, setHostsText] = useState("");
  const [program, setProgram] = useState("");
  const [assignTo, setAssignTo] = useState("dev_tools");
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  const labels = {
    read_project: tr("读项目文件"),
    write_project: tr("改项目文件"),
    vcs_sync: tr("版本控制同步"),
    local_dev_service: tr("本机开发服务"),
    dev_tools: tr("开发工具和构建"),
    screen_input: tr("屏幕与键鼠"),
    delete_files: tr("删除文件"),
    outside_files: tr("项目外文件"),
    plugin_network: tr("插件联网"),
    plugin_commands: tr("插件运行命令"),
    host_info: tr("宿主机网络与环境信息"),
    system_change: tr("系统修改"),
    egress: tr("申请联网"),
    unrecognized: tr("无法识别的命令"),
  };
  const hints = {
    read_project: tr("读取已共享项目文件夹里的文件"),
    write_project: tr("在已共享项目文件夹里新建或修改文件"),
    vcs_sync: tr("svn、git 的查询、更新与提交"),
    local_dev_service: tr("访问下面列出的本机端口，以及调用转接本机 MCP 的插件"),
    dev_tools: tr("python、node、dotnet、msbuild 等开发与构建程序"),
    screen_input: tr("插件查看屏幕或操作键盘鼠标"),
    delete_files: tr("删除文件或文件夹"),
    outside_files: tr("读写已共享项目文件夹以外的文件"),
    plugin_network: tr("插件自己访问网络；默认每次询问，也可以设为始终允许"),
    plugin_commands: tr("第三方插件自己在这台电脑上运行命令"),
    host_info: tr("网卡和 IP、代理设置、系统信息、主机名、时区语言、环境变量、已装软件、硬件信息"),
    system_change: tr("装卸软件、注册表、服务、计划任务、防火墙、执行策略"),
    egress: tr("访问下面列出的本机端口和局域网主机以外的网络。明显联网的命令或 Agent 带上联网参数时会弹出「申请联网」窗口；默认每次询问、只对那一次运行生效，设为始终允许后直接联网。联网从这台电脑直接发出，不改变模型的出口。没申请就联网的连接会被拦截。"),
    unrecognized: tr("无法确定会调用哪个程序，或不在任何能力里的命令"),
  };

  const apply = (raw) => {
    const next = normalizeCapabilityView(raw?.capabilities);
    setView(next);
    setEgress(normalizeEgress(raw?.egress));
    setPortsText(formatList(next.ports));
    setHostsText(formatList(next.lanHosts));
  };

  useEffect(() => {
    let cancelled = false;
    api("/host-tools")
      .then((raw) => {
        if (!cancelled) apply(raw);
      })
      .catch((e) => {
        if (!cancelled) setError(e.message || tr("无法读取能力表，请重试。"));
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, []);

  const egressText = {
    ok: tr("已生效：Agent 运行的命令只能连接上面列出的本机端口和局域网主机，申请联网并经你批准的那一次除外。"),
    missing: tr("没有安装：为安全起见，所有本机命令都会被拒绝。安装需要一次管理员授权。"),
    mismatch: tr("与当前设置不一致，需要重新安装（需要管理员授权）。在此之前所有本机命令都会被拒绝。"),
    broken: tr("已失效：所有本机命令都会被拒绝，请重新安装。"),
    unsupported: tr("这个系统没有出网保护。"),
  };
  const installEgress = async () => {
    setSaving(true);
    setError("");
    try {
      apply(await api("/host-tools", { egress: "install" }));
    } catch (e) {
      setError(e.message || tr("无法保存能力表，请重试。"));
    } finally {
      setSaving(false);
    }
  };

  const save = async (capability) => {
    setSaving(true);
    setError("");
    try {
      apply(await api("/host-tools", { capability }));
      return true;
    } catch (e) {
      setError(e.message || tr("无法保存能力表，请重试。"));
      setPortsText(formatList(view.ports));
      setHostsText(formatList(view.lanHosts));
      return false;
    } finally {
      setSaving(false);
    }
  };

  const commitPorts = () => {
    const ports = parsePorts(portsText);
    if (ports === null) {
      setError(tr("端口须是 1 到 65535 之间的整数，用逗号分隔"));
      setPortsText(formatList(view.ports));
      return;
    }
    if (formatList(ports) !== formatList(view.ports)) void save({ ports });
  };
  const commitHosts = () => {
    const hosts = parseHosts(hostsText);
    if (formatList(hosts) !== formatList(view.lanHosts)) void save({ lan_hosts: hosts });
  };
  const addProgram = async () => {
    if (!program.trim()) return;
    if (await save({ program: program.trim(), assign_to: assignTo })) setProgram("");
  };
  const disabled = loading || saving;
  const assignable = view.capabilities.filter((c) => c.assignable);

  return (
    <section className="notification-settings host-capability-settings" aria-label={tr("能力表")}>
      <div className="section-title">
        <h3>{tr("能力表")}</h3>
        <p>{tr("Agent 在这台电脑上运行命令或使用插件时，按每一部分需要的能力决定直接执行、先问你还是直接拒绝：全部属于始终允许就直接执行，有一部分需要询问就弹窗，有一部分被拒绝或无法识别就整条拒绝。设置对所有项目生效，只能在这台电脑的 Cage 窗口中修改。")}</p>
      </div>

      {egress.supported && (
        <div className="notification-row" role="status">
          <div className="notification-row-copy">
            <strong>
              {egress.state === "ok" ? <CheckCircle2 size={14} aria-hidden="true" /> : <ShieldAlert size={14} aria-hidden="true" />}{" "}
              {tr("出网保护")}
            </strong>
            <small>
              {egressText[egress.state]}
              {egress.detail ? " " + egress.detail : ""}
              {" "}
              {tr("修改端口或局域网主机后会自动重新安装，需要管理员授权。")}
            </small>
            {egress.message && <small className="error-message">{egress.message}</small>}
          </div>
          <div className="notification-row-control">
            <button type="button" disabled={disabled} onClick={() => void installEgress()}>
              {egress.state === "missing" ? tr("安装保护") : tr("重新安装保护")}
            </button>
          </div>
        </div>
      )}

      {view.capabilities.map((c) => (
        <div className="notification-row" key={c.id}>
          <div className="notification-row-copy">
            <strong>{labels[c.id]}</strong>
            <small>
              {hints[c.id]}
              {c.allow_on_timeout ? " · " + tr("超时可放行") : ""}
            </small>
          </div>
          <div className="notification-row-control">
            {c.red_line ? (
              <span className="host-capability-locked" title={tr("红线，不能更改")}>
                <Lock size={14} aria-hidden="true" /> {tr("直接拒绝")}
              </span>
            ) : c.no_always ? (
              <span className="host-capability-locked" title={tr("联网每次都要确认，不能始终允许")}>
                <Lock size={14} aria-hidden="true" /> {tr("每次询问")}
              </span>
            ) : (
              <InlineSelect
                aria-label={labels[c.id]}
                value={c.mode}
                disabled={disabled}
                onValueChange={(mode) => void save({ capability: c.id, mode })}
              >
                <option value="allow">{tr("始终允许")}</option>
                <option value="ask">{tr("询问")}</option>
              </InlineSelect>
            )}
          </div>
        </div>
      ))}

      <div className="notification-row">
        <div className="notification-row-copy">
          <strong>{tr("本机端口")}</strong>
          <small>{tr("命令可以连接的本机 127.0.0.1 端口，用逗号分隔，例如 18080。其他本机端口（包括代理端口）一律断开。")}</small>
        </div>
        <div className="notification-row-control">
          <input
            type="text"
            aria-label={tr("本机端口")}
            value={portsText}
            disabled={disabled}
            onChange={(e) => setPortsText(e.target.value)}
            onBlur={commitPorts}
            onKeyDown={(e) => {
              if (e.key === "Enter") commitPorts();
            }}
          />
        </div>
      </div>

      <div className="notification-row">
        <div className="notification-row-copy">
          <strong>{tr("局域网主机")}</strong>
          <small>{tr("命令可以连接的局域网主机 IP，可带端口，用逗号分隔，例如 SVN 服务器 10.20.30.40。其他局域网设备一律断开。")}</small>
        </div>
        <div className="notification-row-control">
          <input
            type="text"
            aria-label={tr("局域网主机")}
            value={hostsText}
            disabled={disabled}
            onChange={(e) => setHostsText(e.target.value)}
            onBlur={commitHosts}
            onKeyDown={(e) => {
              if (e.key === "Enter") commitHosts();
            }}
          />
        </div>
      </div>

      <div className="notification-row host-capability-programs">
        <div className="notification-row-copy">
          <strong>{tr("程序归类")}</strong>
          <small>{tr("把内置列表里没有的程序归到一项能力下，填程序名或完整路径。")}</small>
          {view.assigned.length ? (
            <ul>
              {view.assigned.map((row) => (
                <li key={row.program}>
                  <code dir="ltr">{row.program}</code>
                  <span className="host-program-category">{labels[row.capability]}</span>
                  <button
                    type="button"
                    disabled={disabled}
                    aria-label={tr("移除 {0}", row.program)}
                    onClick={() => void save({ program: row.program, assign_to: "" })}
                  >
                    <X size={13} aria-hidden="true" />
                  </button>
                </li>
              ))}
            </ul>
          ) : (
            <small>{tr("还没有归类的程序。")}</small>
          )}
        </div>
        <div className="notification-row-control">
          <input
            type="text"
            aria-label={tr("程序名或完整路径")}
            placeholder={tr("程序名或完整路径")}
            value={program}
            disabled={disabled}
            onChange={(e) => setProgram(e.target.value)}
          />
          <InlineSelect aria-label={tr("归到能力")} value={assignTo} disabled={disabled} onValueChange={setAssignTo}>
            {assignable.map((c) => (
              <option key={c.id} value={c.id}>
                {labels[c.id]}
              </option>
            ))}
          </InlineSelect>
          <button type="button" disabled={disabled || !program.trim()} onClick={() => void addProgram()}>
            {tr("添加")}
          </button>
        </div>
      </div>

      {saving && <LoaderCircle size={15} className="spin" aria-hidden="true" />}
      {error && (
        <p className="error-message" role="alert">
          {tr(error)}
        </p>
      )}
    </section>
  );
}
