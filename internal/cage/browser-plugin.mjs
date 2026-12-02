// The browser plugin credentials sign in with: each credential has a profile
// of its own (its cookies kept apart, encrypted, under PluginProfiles) and,
// when the credential is bound to a proxy node, goes out through that
// credential's namespace like a bound Claude account's sign-in does, using
// the same per-route proxy. Nothing here changes how accounts sign in.
import { rmSync, writeFileSync } from "node:fs";
import { unlink } from "node:fs/promises";
import { AccountLoginCookies } from "./browser-cookies.mjs";
import { accountProxy, formatCDPDiagnostic } from "./browser-login.mjs";

const keyPattern = /^[a-f0-9]{24}$/;

// pluginBrowserURL is a page a credential's browser may open: https, or a
// local page on a port (a program's own callback or start page), which a
// bound credential reaches inside its namespace only.
export function pluginBrowserURL(address) {
  let url;
  try { url = new URL(address); } catch { return null; }
  if (typeof address !== "string" || address.length > 8192 || url.username || url.password) return null;
  if (url.protocol === "https:") return url;
  if (url.protocol === "http:" && ["localhost", "127.0.0.1"].includes(url.hostname) && url.port) return url;
  return null;
}

// clipboardReadGuard(cdp, own, excluded)(on) denies (on) or gives back (off)
// clipboard reads in the default context and every other context, except
// the credentials' own (own) and those set aside (excluded). The contexts
// are listed with Target.getBrowserContexts: Browser has no such method.
export function clipboardReadGuard(cdp, own, excluded = new Set()) {
  return async on => {
    const { browserContextIds = [] } = await cdp("Target.getBrowserContexts");
    for (const browserContextId of [undefined, ...browserContextIds.filter(id => !excluded.has(id) && !own.has(id))]) {
      const scope = browserContextId ? { browserContextId } : {};
      if (on) await cdp("Browser.setPermission", { permission: { name: "clipboard-read" }, setting: "denied", ...scope });
      else await cdp("Browser.resetPermissions", scope).catch(() => {});
    }
  };
}

export class PluginCookies extends AccountLoginCookies {
  async forget(key) {
    try { await unlink(await this.file(key)); }
    catch (error) { if (error.code !== "ENOENT") throw error; }
  }
}

// Cookies as Storage.setCookies takes them back: host-only cookies stay host
// only, session cookies stay session cookies.
export function restorableCookies(cookies) {
  return cookies.filter(cookie => !cookie.partitionKeyOpaque).map(cookie => {
    const { size, session, partitionKeyOpaque, ...params } = cookie;
    if (session) delete params.expires;
    if (!cookie.domain.startsWith(".")) {
      params.url = (cookie.secure ? "https://" : "http://") + cookie.domain + "/";
      delete params.domain;
    }
    return params;
  });
}

// marker is a file that says "open" while a credential's tab is open or
// opening, and "closed" for linger milliseconds after the last one closed,
// then goes: the shared clipboard reads it, keeps what is copied in the
// browser's display to that display while it exists (a read of a copy made
// just before a tab closed may end later), and gives the display the shared
// clipboard back once it no longer says "open".
//
// guard(on) is called with true before the first credential's tab opens and
// with false once the marker goes: while on, no other page may read the
// clipboard (what is copied in a credential's tab is in it). A guard that
// cannot be put up stops the tab from opening.
export class PluginBrowser {
  constructor(cdp, cookies, { commandTimeout = 12000, navigateWait = 3000, proxy = accountProxy, marker, linger = 5000, guard } = {}) {
    this.cdp = cdp;
    this.cookies = cookies;
    this.commandTimeout = commandTimeout;
    this.navigateWait = navigateWait;
    this.proxy = proxy;
    this.marker = marker;
    this.linger = linger;
    this.lingering = undefined;
    this.guard = guard;
    this.guarded = false;
    this.guarding = Promise.resolve();
    this.opening = 0;
    this.profiles = new Map();
    this.targets = new Map();
  }

  // mark writes the marker before a tab may exist and removes it once none
  // does. A marker that cannot be written stops the tab from opening.
  mark() {
    if (!this.marker) return;
    if (this.opening || this.targets.size) {
      clearTimeout(this.lingering);
      this.lingering = undefined;
      writeFileSync(this.marker, "open\n", { mode: 0o644 });
      return;
    }
    if (this.lingering) return;
    try { writeFileSync(this.marker, "closed\n", { mode: 0o644 }); }
    catch (error) { console.error(`Plugin tab marker not updated: ${error?.code || "unknown"}`); }
    this.lingering = setTimeout(() => {
      this.lingering = undefined;
      try { rmSync(this.marker, { force: true }); }
      catch (error) { console.error(`Plugin tab marker not removed: ${error?.code || "unknown"}`); }
      if (this.guarded) {
        this.guarded = false;
        this.setGuard(false).catch(error => console.error(`Clipboard guard not lifted: ${formatCDPDiagnostic(error)}`));
      }
    }, this.linger);
    this.lingering.unref?.();
  }

  // tab marks a credential's tabs: protected as sign-in tabs are (no
  // cookie access, only the origin and a fixed title shown), scoped to the
  // route, and flagged as a plugin's, so the workbench keeps the agent
  // adapter away from them. Other tabs pass unchanged.
  tab(raw) {
    const key = this.targets.get(raw.targetId) || [...this.profiles].find(([, p]) => p.browserContextId === raw.browserContextId)?.[0];
    if (!key) return raw;
    if (raw.targetId) {
      this.targets.set(raw.targetId, key);
      this.profiles.get(key)?.targets.add(raw.targetId);
    }
    let origin = "about:blank";
    try {
      const url = new URL(raw.url);
      if (["https:", "http:"].includes(url.protocol)) origin = url.origin;
    } catch {}
    return { ...raw, login: true, routeScoped: true, plugin: true, url: origin, title: "插件授权" };
  }

  // setGuard runs guard calls one after another.
  setGuard(on) {
    if (!this.guard) return Promise.resolve();
    const run = this.guarding.then(() => this.guard(on));
    this.guarding = run.catch(() => {});
    return run;
  }

  // contextIds are the credentials' own browser contexts.
  contextIds() {
    return new Set([...this.profiles.values()].map(profile => profile.browserContextId));
  }

  async open(key, address, activate, { route } = {}) {
    if (typeof key !== "string" || !keyPattern.test(key)) throw new Error("插件凭据无效");
    if (route !== undefined && (typeof route !== "string" || !keyPattern.test(route))) throw new Error("插件凭据的出口无效");
    const url = pluginBrowserURL(address);
    if (!url) throw new Error("只能打开 https 地址或本机端口上的页面");
    let profile = this.profiles.get(key);
    // A credential moved to another way out starts afresh there: the old
    // session is discarded, never replayed through another exit.
    if (profile && profile.route !== route) {
      await this.forget(key);
      profile = undefined;
    }
    let stage = "mark";
    this.opening++;
    try {
      this.mark();
      stage = "guard";
      if (!this.guarded) {
        this.guarded = true;
        try { await this.setGuard(true); }
        catch (error) { this.guarded = false; throw error; }
      }
      stage = "create-context";
      if (!profile) {
        const proxy = route ? await this.proxy(route) : undefined;
        try {
          const { browserContextId } = await this.cdp("Target.createBrowserContext", { disposeOnDetach: true, ...proxy?.options }, undefined, this.commandTimeout);
          profile = { browserContextId, proxy, route, targets: new Set() };
        } catch (error) { proxy?.close(); throw error; }
        this.profiles.set(key, profile);
        // Nothing a sign-in page sends down lands in the environment's
        // downloads, where the host and the agent adapter could read it.
        stage = "deny-downloads";
        await this.cdp("Browser.setDownloadBehavior", { behavior: "deny", browserContextId: profile.browserContextId }, undefined, this.commandTimeout);
        stage = "load-cookies";
        const cookies = await this.cookies.load(key);
        if (cookies.length) await this.cdp("Storage.setCookies", { browserContextId: profile.browserContextId, cookies }, undefined, this.commandTimeout);
      }
      stage = "create-target";
      const { targetId } = await this.cdp("Target.createTarget", { browserContextId: profile.browserContextId, url: "about:blank", newWindow: true }, undefined, this.commandTimeout);
      profile.targets.add(targetId);
      this.targets.set(targetId, key);
      stage = "activate-target";
      const sessionId = await activate({ targetId, browserContextId: profile.browserContextId, type: "page", url: url.href });
      stage = "navigate";
      const navigation = Promise.resolve(this.cdp("Page.navigate", { url: url.href }, sessionId));
      let timer;
      await Promise.race([navigation, new Promise(resolve => { timer = setTimeout(resolve, this.navigateWait); timer.unref?.(); })]);
      clearTimeout(timer);
      void navigation.catch(error => console.error(`Plugin browser navigation failed: ${formatCDPDiagnostic(error)}`));
      return { id: targetId };
    } catch (error) {
      console.error(`Plugin browser open failed (stage=${stage}): ${formatCDPDiagnostic(error)}`);
      if (profile && !profile.targets.size) await this.close(key, true).catch(() => {});
      throw new Error("插件的登录页面未能打开");
    } finally {
      this.opening--;
      try { this.mark(); } catch {}
    }
  }

  async targetClosed(id) {
    const key = this.targets.get(id);
    if (!key) return;
    this.targets.delete(id);
    const profile = this.profiles.get(key);
    profile?.targets.delete(id);
    try {
      if (profile && !profile.targets.size) await this.close(key, true);
    } finally { try { this.mark(); } catch {} }
  }

  // close ends the credential's profile, keeping its cookies when keep.
  async close(key, keep) {
    const profile = this.profiles.get(key);
    if (!profile) return;
    this.profiles.delete(key);
    // Its tabs stay plugin tabs, and the marker stays, until the profile is
    // gone: a tab that outlives a failed disposal is still protected, and
    // stops counting only when it closes.
    let disposed = false;
    try {
      if (keep) {
        const { cookies } = await this.cdp("Storage.getCookies", { browserContextId: profile.browserContextId });
        await this.cookies.save(key, restorableCookies(cookies || []));
      }
    } finally {
      try {
        await this.cdp("Target.disposeBrowserContext", { browserContextId: profile.browserContextId });
        disposed = true;
      } finally {
        profile.proxy?.close();
        if (disposed) for (const id of profile.targets) this.targets.delete(id);
        try { this.mark(); } catch {}
      }
    }
  }

  // forget removes everything of a credential that is revoked.
  async forget(key) {
    if (typeof key !== "string" || !keyPattern.test(key)) throw new Error("插件凭据无效");
    await this.close(key, false).catch(() => {});
    await this.cookies.forget(key);
  }

  async shutdown() {
    for (const key of [...this.profiles.keys()]) await this.close(key, true).catch(() => {});
  }
}
