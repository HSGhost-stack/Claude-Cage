import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

// No bundled provider. The CLI, display label, account plugin and desktop
// package intentionally have different names.
const agent = {
  id: "spruce", title: "Lumen", terminal: { kind: "agent", command: "light-cli" },
  source: "studio-accounts", capabilities: ["terminal", "desktop", "private_login"],
  desktop_plugin: "studio-tools", desktop_app_id: "editor",
};
const desktop = { name: "studio-tools", enabled: true, supported: true,
  contributes: { desktop_apps: [{ id: "editor", title: "Lumen Studio" }] } };
let running = false;
const updates = [];
const fixture = await createWorkbench({
  beforeNavigate: async (page, state) => {
    Object.assign(state.status, { vm_running: true, ready: true, local_vm_storage: true });
    state.settings.agent_preferences = {};
    await page.route("**/api/agents", route => route.fulfill({ json: { agents: [agent], cli: { default: agent.id, disabled: [] } } }));
    await page.route("**/api/host-tools", route => route.fulfill({ json: { plugins: [desktop] } }));
    await page.route("**/api/desktop-apps/studio-tools/editor/status", route => route.fulfill({
      json: { installed: true, running, version: "1.2.3" },
    }));
    await page.route("**/api/desktop-apps/studio-tools/editor/update", route => {
      updates.push(route.request().postDataJSON());
      return route.fulfill({ json: { id: "update", running: false } });
    });
  },
});
const { browser, page, errors, state } = fixture;
const button = name => page.getByRole("button", { name, exact: true });
page.setDefaultTimeout(6000);
try {
  await button("打开 Lumen Studio").waitFor();
  assert.equal(await button("Claude Desktop").count(), 0);
  await Promise.all([
    page.waitForResponse(r => r.url().endsWith("/api/terminals") && r.request().method() === "POST"),
    page.getByRole("button", { name: /使用 Lumen 新建会话/ }).click(),
  ]);
  const launch = state.requests.find(item => item.path === "/terminals" && item.method === "POST");
  assert.equal(launch?.body.agent, "spruce");
  assert.equal(launch.body.kind, "agent");
  await page.locator('.sidebar-footer-actions button[aria-label="设置"]').click();
  await button("通用").click();
  assert.equal(await page.getByLabel("终端启动命令", { exact: true }).inputValue(), "light-cli");
  await page.getByRole("switch", { name: /无痕标签页登录/ }).waitFor();
  await button("会话管理").click();
  await page.locator('.session-matrix [aria-label="显示Lumen · 桌面版"]').waitFor();
  assert.equal(await page.locator(".session-matrix tbody").count(), 1);
  await button("环境与恢复").click();
  await button("更新 Lumen Studio").waitFor();
  assert.equal(await button("更新 Claude Desktop").count(), 0);
  assert.match(await page.locator(".environment-tool-table").innerText(), /v1\.2\.3/);
  // Simulate an independent launch after this page read "stopped".
  running = true;
  await button("更新 Lumen Studio").click();
  await button("更新应用").waitFor();
  assert.deepEqual(updates, []);
  await page.keyboard.press("Escape");
  await button("更新应用").waitFor({ state: "hidden" });
  assert.deepEqual(updates, []);
  await button("更新 Lumen Studio").click();
  await Promise.all([
    page.waitForResponse(r => r.url().endsWith("/studio-tools/editor/update")),
    button("更新应用").click(),
  ]);
  assert.deepEqual(updates, [{ restart_running: true }]);
  assert.deepEqual(errors, []);
  console.log("PASS: provider-neutral launch, preferences, history sources and desktop versions");
} catch (error) {
  console.error((await page.locator("body").innerText()).slice(0, 700), errors);
  throw error;
} finally {
  await browser.close();
}
