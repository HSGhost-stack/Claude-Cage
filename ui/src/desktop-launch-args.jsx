import React, { useEffect, useState } from "react";
import { api } from "./api";
import { localizeBackendMessage } from "./backend-message.mjs";
import { useTranslation } from "./interface-language.mjs";
import { formatLaunchArgs, parseLaunchArgs, sameLaunchArgs } from "./desktop-launch-args-state.mjs";

export function DesktopLaunchArgsForm({
  args = [],
  label,
  ariaLabel,
  placeholder = "--remote-debugging-port=0",
  hint,
  busy = false,
  onSave,
}) {
  const tr = useTranslation();
  const formatted = formatLaunchArgs(args);
  const [value, setValue] = useState(formatted);
  const [parseError, setParseError] = useState("");

  useEffect(() => {
    setValue(formatted);
    setParseError("");
  }, [formatted]);

  const parsed = parseLaunchArgs(value);
  const dirty = Boolean(parsed.error) || !sameLaunchArgs(parsed.args, args);

  const submit = async (event) => {
    event.preventDefault();
    const result = parseLaunchArgs(value);
    if (result.error) {
      setParseError(tr("启动参数引号未闭合"));
      return;
    }
    setParseError("");
    await onSave(result.args);
  };

  return (
    <div className="desktop-launch-args-block">
      <form className="claude-account-setting-form desktop-launch-args-form" onSubmit={submit}>
        <label>
          <span>{label || tr("启动参数")}</span>
          <input
            dir="ltr"
            autoCapitalize="none"
            autoComplete="off"
            spellCheck={false}
            aria-label={ariaLabel || label || tr("启动参数")}
            placeholder={placeholder}
            value={value}
            readOnly={busy}
            onChange={(event) => {
              setValue(event.target.value);
              if (parseError) setParseError("");
            }}
          />
        </label>
        <button type="submit" disabled={busy || !dirty}>{tr("保存")}</button>
      </form>
      {parseError && <p className="field-help desktop-launch-args-error" role="alert">{parseError}</p>}
      {hint && <p className="field-help">{hint}</p>}
    </div>
  );
}

export function PluginDesktopAppLaunchSettings({ plugin, hidden = false }) {
  const tr = useTranslation();
  const apps = plugin?.contributes?.desktop_apps || [];
  const [argsByApp, setArgsByApp] = useState({});
  const [savingApp, setSavingApp] = useState("");
  const [error, setError] = useState("");
  const [savedApp, setSavedApp] = useState("");

  useEffect(() => {
    if (!plugin?.name || !apps.length) return;
    let cancelled = false;
    setError("");
    setSavedApp("");
    void Promise.all(apps.map(async (app) => {
      const path = `/desktop-apps/${encodeURIComponent(plugin.name)}/${encodeURIComponent(app.id)}/launch-args`;
      try {
        const reply = await api(path);
        return [app.id, Array.isArray(reply?.args) ? reply.args : []];
      } catch {
        return [app.id, []];
      }
    })).then((entries) => {
      if (!cancelled) setArgsByApp(Object.fromEntries(entries));
    });
    return () => { cancelled = true; };
  }, [plugin?.name, apps.map((app) => app.id).join("\0")]);

  if (!apps.length || hidden) return null;

  const save = async (appId, nextArgs) => {
    setSavingApp(appId);
    setError("");
    setSavedApp("");
    try {
      const path = `/desktop-apps/${encodeURIComponent(plugin.name)}/${encodeURIComponent(appId)}/launch-args`;
      const reply = await api(path, { args: nextArgs });
      const saved = Array.isArray(reply?.args) ? reply.args : nextArgs;
      setArgsByApp((prev) => ({ ...prev, [appId]: saved }));
      setSavedApp(appId);
    } catch (e) {
      setError(localizeBackendMessage(e.message, tr));
    } finally {
      setSavingApp("");
    }
  };

  return (
    <div className="plugin-desktop-launch-settings">
      {error && <p className="account-error" role="alert">{error}</p>}
      {apps.map((app) => (
        <div key={app.id} className="plugin-desktop-launch-item">
          <DesktopLaunchArgsForm
            args={argsByApp[app.id] || []}
            label={apps.length > 1 ? tr("{0} 启动参数", app.title || app.id) : tr("自定义启动参数")}
            ariaLabel={tr("{0} 启动参数", app.title || app.id)}
            hint={tr("启动桌面应用时附加的参数，多个参数用空格分隔，修改后需重启应用窗口生效。")}
            busy={savingApp === app.id}
            onSave={(nextArgs) => save(app.id, nextArgs)}
          />
          {savedApp === app.id && (
            <p className="field-help" role="status">{tr("启动参数已保存，重启应用窗口后生效。")}</p>
          )}
        </div>
      ))}
    </div>
  );
}
