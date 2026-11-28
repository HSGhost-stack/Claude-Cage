import React, { useEffect, useState } from "react";
import { CheckCircle2, LoaderCircle, TriangleAlert } from "lucide-react";
import { api } from "./api";
import { InlineSelect } from "./inline-select";
import { useTranslation } from "./interface-language.mjs";
import {
  approvalTimeoutModes,
  channelSegmentLabel,
  normalizeApprovalSettings,
  parseWaitSeconds,
  waitSecondsLabel,
} from "./host-approval-settings.mjs";
import "./notification-settings.css";

// How questions about commands and plugins on this computer are handled when
// nobody answers. Saved through the host tools route, which only this
// computer's own window may use.
export function HostApprovalSettings() {
  const tr = useTranslation();
  const [settings, setSettings] = useState(normalizeApprovalSettings());
  const [channel, setChannel] = useState(null);
  const [waitText, setWaitText] = useState(String(settings.wait_seconds));
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  const apply = (view) => {
    const next = normalizeApprovalSettings(view?.approval);
    setSettings(next);
    setWaitText(String(next.wait_seconds));
    setChannel(view?.running ? view?.channel || null : null);
  };

  useEffect(() => {
    let cancelled = false;
    api("/host-tools")
      .then((view) => {
        if (!cancelled) apply(view);
      })
      .catch((e) => {
        if (!cancelled) setError(e.message || tr("无法读取确认设置，请重试。"));
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, []);

  const save = async (patch) => {
    setSaving(true);
    setError("");
    try {
      apply(await api("/host-tools", patch));
    } catch (e) {
      setError(e.message || tr("无法保存确认设置，请重试。"));
      setWaitText(String(settings.wait_seconds));
    } finally {
      setSaving(false);
    }
  };

  const commitWait = () => {
    const seconds = parseWaitSeconds(waitText, settings);
    if (seconds === null) {
      setError(tr("等待时间须在 {0} 秒到 {1} 分钟之间", settings.min_wait_seconds, Math.round(settings.max_wait_seconds / 60)));
      setWaitText(String(settings.wait_seconds));
      return;
    }
    if (seconds !== settings.wait_seconds) void save({ approval_wait_seconds: seconds });
  };

  const modeLabels = {
    pending: tr("返回等待确认"),
    allow: tr("超时默认放行"),
    deny: tr("超时默认拒绝"),
  };
  const modeHints = {
    pending: tr("需要确认时立即告诉 Claude「等待确认中」和任务号，用户点完后由 Claude 取回结果；到时间没点按拒绝处理。"),
    allow: tr("到时间没点时自动放行，但只对删除文件、项目外文件、屏幕与键鼠这几类操作生效，其余一律按拒绝处理；被直接拒绝的操作永远不会自动执行。"),
    deny: tr("到时间没点按拒绝处理。等待超过 50 秒时，Claude 会先收到任务号，稍后取回结果。"),
  };
  const segment = channel && !channel.ok ? channel.segment : 0;

  return (
    <section className="notification-settings host-approval-settings" aria-label={tr("电脑操作确认")}>
      <div className="section-title">
        <h3>{tr("电脑操作确认")}</h3>
        <p>{tr("Claude 在这台电脑上运行命令或使用插件需要你确认时，确认窗口一次只弹一个，等待时间从窗口弹出时开始计算。设置对所有项目生效，只能在这台电脑的 Cage 窗口中修改。")}</p>
      </div>

      <div className="notification-row">
        <div className="notification-row-copy">
          <strong>{tr("超时处理方式")}</strong>
          <small>{modeHints[settings.timeout]}</small>
        </div>
        <div className="notification-row-control">
          <InlineSelect
            aria-label={tr("超时处理方式")}
            value={settings.timeout}
            disabled={loading || saving}
            onValueChange={(value) => void save({ approval_timeout: value })}
          >
            {approvalTimeoutModes.map((value) => (
              <option key={value} value={value}>
                {modeLabels[value]}
              </option>
            ))}
          </InlineSelect>
        </div>
      </div>

      <div className="notification-row">
        <div className="notification-row-copy">
          <strong>{tr("等待时间")}</strong>
          <small>
            {tr("每个确认窗口等你回答的时间，单位为秒，范围 {0} 秒到 {1} 分钟，默认 2 分钟。", settings.min_wait_seconds, Math.round(settings.max_wait_seconds / 60))}
            {" "}
            {tr("当前：{0}", waitSecondsLabel(settings.wait_seconds, tr))}
          </small>
        </div>
        <div className="notification-row-control">
          <input
            type="number"
            className="host-approval-wait"
            aria-label={tr("等待时间（秒）")}
            min={settings.min_wait_seconds}
            max={settings.max_wait_seconds}
            step={10}
            value={waitText}
            disabled={loading || saving}
            onChange={(e) => setWaitText(e.target.value)}
            onBlur={commitWait}
            onKeyDown={(e) => {
              if (e.key === "Enter") commitWait();
            }}
          />
        </div>
      </div>

      {channel && (
        <div className="notification-row" role="status">
          <div className="notification-row-copy">
            <strong>
              {segment ? <TriangleAlert size={14} aria-hidden="true" /> : <CheckCircle2 size={14} aria-hidden="true" />}{" "}
              {segment ? tr("与电脑工具的连接异常") : tr("与电脑工具的连接正常")}
            </strong>
            <small>
              {segment
                ? tr("第 {0} 段（{1}）不通，正在自动恢复。超过 1 分钟仍未恢复时会闪烁任务栏提醒。", segment, channelSegmentLabel(segment, tr))
                : tr("Cage 会定期检查从环境到这台电脑的整条链路，断开时自动恢复。")}
            </small>
          </div>
        </div>
      )}

      {saving && <LoaderCircle size={15} className="spin" aria-hidden="true" />}
      {error && (
        <p className="error-message" role="alert">
          {tr(error)}
        </p>
      )}
    </section>
  );
}
