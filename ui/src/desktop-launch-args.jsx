import React, { useEffect, useState } from "react";
import { api } from "./api";
import { localizeBackendMessage } from "./backend-message.mjs";
import { useTranslation } from "./interface-language.mjs";
import { formatLaunchArgs, parseLaunchArgs, sameLaunchArgs } from "./desktop-launch-args-state.mjs";
import { desktopAppPath } from "./plugin-desktop-app-state.mjs";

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
  const apps = plugin?.contributes?.desktop_apps || [];
  if (!plugin?.name || !apps.length || hidden) return null;
  return (
    <div className="plugin-desktop-launch-settings">
      {apps.map(app => {
        const path = desktopAppPath(plugin.name, app.id) + "/launch-args";
        return <PluginLaunchArgs key={path} path={path} title={app.title || app.id} multiple={apps.length > 1} />;
      })}
    </div>
  );
}

function PluginLaunchArgs({ path, title, multiple }) {
  const tr = useTranslation();
  const [args, setArgs] = useState(null);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const [saved, setSaved] = useState(false);

  useEffect(() => {
    let cancelled = false;
    void api(path).then(reply => {
      if (!cancelled) setArgs(Array.isArray(reply?.args) ? reply.args : []);
    }).catch(e => {
      if (!cancelled) setError(localizeBackendMessage(e.message));
    });
    return () => { cancelled = true; };
  }, [path]);

  const save = async nextArgs => {
    setSaving(true);
    setError("");
    setSaved(false);
    try {
      const reply = await api(path, { args: nextArgs });
      setArgs(Array.isArray(reply?.args) ? reply.args : nextArgs);
      setSaved(true);
    } catch (e) {
      setError(localizeBackendMessage(e.message, tr));
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="plugin-desktop-launch-item">
      {error && <p className="account-error" role="alert">{error}</p>}
      <DesktopLaunchArgsForm
        args={args || []}
        label={multiple ? tr("{0} 启动参数", title) : tr("自定义启动参数")}
        ariaLabel={tr("{0} 启动参数", title)}
        hint={tr("启动桌面应用时附加的参数，多个参数用空格分隔，修改后需重启应用窗口生效。")}
        busy={saving || args === null}
        onSave={save}
      />
      {saved && <p className="field-help" role="status">{tr("启动参数已保存，重启应用窗口后生效。")}</p>}
    </div>
  );
}
