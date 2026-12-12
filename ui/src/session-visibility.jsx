import { useCallback, useEffect, useMemo, useState } from "react";
import { clientStorageKey } from "./client-context.mjs";
import { transactPreference } from "./preference-store.mjs";
import { initialHidden, readHidden, withDefaultAliases } from "./session-visibility.mjs";

export function useSessionVisibility(status, registry, removedDesktop, apps) {
  const scope = status?.environment_identity_directory || status?.environment_directory || status?.workspace || "";
  const key = clientStorageKey("cage-session-visibility") + ":" + encodeURIComponent(scope);
  const [revision, refresh] = useState(0);
  const [failure, setFailure] = useState("");
  const saved = useMemo(() => {
    try { return readHidden(localStorage.getItem(key)); }
    catch { return null; }
  }, [key, revision]);
  const disabled = registry.cli.disabled;
  const defaults = useMemo(() => initialHidden(disabled, removedDesktop ? [removedDesktop] : []), [disabled, removedDesktop]);
  const write = useCallback(async transform => {
    const result = await transactPreference({ key, decode: readHidden, encode: (_, next) => JSON.stringify([...next]), transform });
    setFailure(result.ok ? "" : key);
    if (result.ok) refresh(n => n + 1);
  }, [key]);
  useEffect(() => {
    const sync = event => { if (!event.key || event.key === key) refresh(n => n + 1); };
    window.addEventListener("storage", sync);
    return () => window.removeEventListener("storage", sync);
  }, [key]);
  // Seed upgraded profiles once. Future changes to launch permissions or
  // installed components must never overwrite a user's display choices.
  useEffect(() => {
    if (!saved && registry.agents && removedDesktop !== undefined && scope) void write(previous => previous ?? defaults);
  }, [key, saved, registry.agents, removedDesktop, scope, defaults, write]);
  return {
    hidden: useMemo(() => withDefaultAliases(saved ?? defaults, apps), [saved, defaults, apps]),
    failed: failure === key,
    change: (entry, show) => write(previous => {
      const next = new Set(previous ?? defaults);
      if (show) next.delete(entry);
      else next.add(entry);
      return next;
    }),
  };
}
