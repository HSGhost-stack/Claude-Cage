// Identical saved argv and account IDs must not make drafts interchangeable.
import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

const removed = "d".repeat(24);
const account = { id: "a".repeat(24), number: 1, enabled: true, status: "ready", label: "Work" };
const apps = ["First", "Second", "Third", "Fourth"].map((title, i) => ({
  app: title.toLowerCase(), title, desktop: true, desktop_plugin: "tools", desktop_app_id: title.toLowerCase(),
  accounts: [account], default: i > 1 ? { status: "ready", email: title + "@example.invalid" } : undefined,
  last_switch: { reason: i ? "quota" : "manual", from: i ? account.id : removed, to: i ? removed : account.id, at: 1000 },
}));
const plugin = { name: "tools", enabled: true, supported: true,
  contributes: { desktop_apps: apps.map(app => ({ id: app.desktop_app_id, title: app.title })) } };
let finishSave;
const gate = new Promise(resolve => { finishSave = resolve; });
const { page, state, browser, errors } = await createWorkbench({
  beforeNavigate: async (page, state) => {
    Object.assign(state.status, { vm_running: true, ready: true, local_vm_storage: true });
    await page.route("**/api/host-tools", route => route.fulfill({ json: { plugins: [plugin] } }));
    await page.route("**/api/app-accounts", route => route.fulfill({ json: { apps } }));
    await page.route("**/api/desktop-apps/tools/first/launch-args", async route => {
      await gate;
      return route.fulfill({ json: route.request().postDataJSON() });
    });
  },
});
page.setDefaultTimeout(15000);
const button = name => page.getByRole("button", { name, exact: true });
const panel = page.locator(".app-accounts");
const manage = title => button(title + " 账号管理").click();
const settings = panel.locator(".claude-scheduling-trigger[aria-expanded]");
const config = panel.locator(".app-account-profile:not(.claude-detected) .claude-config-toggle");
const detected = panel.locator(".claude-detected .claude-config-toggle");
const args = panel.locator(".desktop-launch-args-form input");
try {
  await manage("First");
  await panel.getByText(/最近一次手动接续/).waitFor();
  assert.ok((await panel.innerText()).includes(removed));
  await button("隐藏账号名和邮箱").click();
  assert.match(await panel.innerText(), /最近一次手动接续：First 账号 → #01/);
  await settings.click();
  await config.click();
  for (const i of [0, 1, 2]) await args.nth(i).fill("--draft-" + i);
  await manage("Second");
  assert.match(await panel.innerText(), /最近一次自动接续：#01 → Second 账号/);
  assert.ok(!(await panel.innerHTML()).includes(removed));
  await settings.click();
  await config.click();
  assert.deepEqual(await args.evaluateAll(nodes => nodes.map(n => n.value)), ["", "", ""]);
  assert.equal(await panel.locator(".desktop-launch-args-form button:enabled").count(), 0);

  await manage("Third");
  await detected.click();
  await args.fill("--detected");
  await manage("Fourth");
  await detected.click();
  assert.equal(await args.inputValue(), "");

  await manage("First");
  await settings.click();
  await args.first().fill("--saving");
  const pending = page.waitForRequest("**/api/desktop-apps/tools/first/launch-args");
  await panel.locator(".desktop-launch-args-form button").first().click();
  assert.deepEqual((await pending).postDataJSON(), { args: ["--saving"] });
  await manage("Second");
  await settings.click();
  await args.first().fill("--second");
  const refreshed = page.waitForResponse("**/api/app-accounts");
  finishSave();
  await refreshed;
  assert.equal(await args.first().inputValue(), "--second");
  assert.doesNotMatch(await panel.innerText(), /启动参数已保存/);

  state.status.environment_identity_directory = "/fixture/next";
  await page.waitForFunction(() => !document.querySelector(".app-accounts-launch-args"));
  await settings.click();
  assert.equal(await args.first().inputValue(), "");
  assert.deepEqual(errors, []);
} finally {
  finishSave();
  await browser.close();
}
