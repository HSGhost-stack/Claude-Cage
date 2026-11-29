import React, { useEffect, useState } from "react";
import { CheckCircle2, LoaderCircle, TriangleAlert } from "lucide-react";
import { api } from "./api";
import { InlineSelect } from "./inline-select";
import { useTranslation } from "./interface-language.mjs";
import { normalizeSearchView, providerLabel, searchReasonLabel } from "./host-search-settings.mjs";
import "./notification-settings.css";

// Which provider answers Claude's project searches. Saved through the host
// tools route, which only this computer's own window may use, like the
// approval settings.
export function HostSearchSettings() {
  const tr = useTranslation();
  const [search, setSearch] = useState(normalizeSearchView());
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    let cancelled = false;
    api("/host-tools")
      .then((view) => {
        if (!cancelled) setSearch(normalizeSearchView(view?.search));
      })
      .catch((e) => {
        if (!cancelled) setError(e.message || tr("无法读取搜索设置，请重试。"));
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, []);

  const save = async (provider) => {
    setSaving(true);
    setError("");
    try {
      const view = await api("/host-tools", { search_provider: provider });
      setSearch(normalizeSearchView(view?.search));
    } catch (e) {
      setError(e.message || tr("无法保存搜索设置，请重试。"));
    } finally {
      setSaving(false);
    }
  };

  return (
    <section className="notification-settings host-search-settings" aria-label={tr("项目搜索")}>
      <div className="section-title">
        <h3>{tr("项目搜索")}</h3>
        <p>{tr("Claude 搜索共享项目时使用的搜索提供者。换提供者不会丢失排除规则。只能在这台电脑的 Cage 窗口中修改。")}</p>
      </div>

      <div className="notification-row">
        <div className="notification-row-copy">
          <strong>{tr("搜索提供者")}</strong>
          <small>
            {search.available ? <CheckCircle2 size={14} aria-hidden="true" /> : <TriangleAlert size={14} aria-hidden="true" />}{" "}
            {search.available ? tr("搜索工具可用") : tr("搜索工具不可用，Claude 会改用它自己的搜索方式")}
            {!search.available && search.reason && <> {searchReasonLabel(search.reason, tr)}</>}
          </small>
        </div>
        <div className="notification-row-control">
          <InlineSelect aria-label={tr("搜索提供者")} value={search.provider} disabled={loading || saving} onValueChange={(value) => void save(value)}>
            {search.providers.map((provider) => (
              <option key={provider.name} value={provider.name}>
                {providerLabel(provider, tr)}
              </option>
            ))}
          </InlineSelect>
        </div>
      </div>

      <div className="notification-row">
        <div className="notification-row-copy">
          <strong>{tr("所有项目共用的排除规则")}</strong>
          <small>
            <code>{search.common.join("  ")}</code>
            {search.rules && <><br />{tr("Claude 添加的规则按项目保存在：{0}", search.rules)}</>}
          </small>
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
