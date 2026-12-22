import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";
import { startDisplay } from "./rfb-wire-fixture.mjs";

const viewport = { width: 1335, height: 912 };
const plugin = { name: "qa", supported: true, enabled: true,
  contributes: { desktop_apps: [{ id: "editor", title: "QA Editor" }] } };
async function scenario(independent, deviceScaleFactor) {
  const agent = { id: "codex", title: "Codex", accounts: true, desktop_plugin: "qa", desktop_app_id: "editor",
    capabilities: ["desktop", "accounts", "terminal"], terminal: { kind: "agent" } };
  const account = { id: "fixture", number: 1, enabled: true, status: "ready" };
  const app = { ...agent, app: agent.id, desktop: true, cli: true, login: ["desktop"],
    accounts: [account], preferred_desktop: account.id };
  const display = await startDisplay(process.env.CAGE_UI_URL || "http://127.0.0.1:5198", { frameInterval: 300 });
  const requests = [];
  let fixture;
  try {
    fixture = await createWorkbench({
      mockWebSockets: false, url: display.url, viewport, deviceScaleFactor,
      async beforeNavigate(page, state) {
        state.status.ready = state.status.local_vm_storage = state.status.vm_running = true;
        state.status.account_desktops_supported = true;
        state.status.desktop_catalog_revision = 1;
        await page.route("**/api/app-accounts", route => route.fulfill({ json: { apps: independent ? [app] : [] } }));
        if (independent) await page.route("**/api/agents", route => route.fulfill({ json: {
          agents: [agent], cli: { default: agent.id, disabled: [] },
        } }));
        await page.route("**/api/desktop-instances**", route => route.fulfill({ json: {
          supported: true, instances: [{ id: "default", running: true }], accounts: [], redirects: {}, password: "fixture",
        } }));
        await page.route("**/api/host-tools**", route => route.fulfill({ json: {
          enabled: true, available: true, plugins: [plugin], catalog: [], entries: [], drafts: [],
        } }));
        const path = independent ? "/app-accounts/codex/fixture/desktop" : "/desktop-apps/qa/editor";
        await page.route("**/api" + path + "/**", route => {
          if (route.request().url().endsWith("/resize")) {
            const size = route.request().postDataJSON();
            requests.push(size);
            display.resize(size);
            return route.fulfill({ json: { ok: true, scale: size.scale } });
          }
          return route.fulfill({ json: { installed: true, running: true, id: "e".repeat(24),
            password: "fixture", display_scale: 2, dynamic_scale: true } });
        });
      },
    });
    const { page, errors } = fixture;
    page.setDefaultTimeout(10000);
    await page.getByRole("button", { name: independent ? "Codex" : "打开 QA Editor", exact: true }).click();
    for (const [size, scale] of [[viewport, 1.25], [{ width: 1000, height: 610 }, 1], [viewport, 1.25]]) {
      await page.setViewportSize(size);
      await page.waitForFunction(() => {
        const box = document.querySelector(".plugin-desktop-app .account-desktop-screen");
        const canvas = box?.querySelector("canvas");
        if (!canvas) return false;
        const pane = box.getBoundingClientRect(), shown = canvas.getBoundingClientRect();
        return canvas.width === Math.floor(pane.width * devicePixelRatio) && canvas.height === Math.floor(pane.height * devicePixelRatio)
          && Math.abs(shown.width - pane.width) < 2 && Math.abs(shown.height - pane.height) < 2;
      });
      assert.equal(requests.at(-1).scale, scale * deviceScaleFactor);
    }
    assert.equal(await page.locator(".app-account-window canvas").count(), independent ? 1 : 0);
    assert.deepEqual(requests.at(-1), requests[0]);
    assert.equal(display.stats.connections, 1);
    assert.deepEqual(errors, []);
    console.log("Desktop application stayed connected and followed the pane", requests);
  } finally {
    await fixture?.browser.close();
    await display.close();
  }
}

await scenario(false, 1);
await scenario(true, 1.5);
