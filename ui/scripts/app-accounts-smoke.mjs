// Only fixture accounts and routes. No guest, desktop or login is started.
import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

const original = { id: "a".repeat(24), number: 1, source: "default", enabled: true, status: "ready", email: "original@example.invalid" };
const mutations = [];
const other = { id: "b".repeat(24), number: 2, enabled: true, status: "ready", email: "second@example.invalid", label: "Second" };
const app = { app: "example", title: "Example", desktop: true, desktop_plugin: "studio-tools", desktop_app_id: "editor",
  default: { status: "ready", email: "original@example.invalid" }, accounts: [other], scheduling: { mode: "balanced", switch_policy: "ask" } };
const plugin = { name: "studio-tools", enabled: true, supported: true,
  contributes: { desktop_apps: [{ id: "editor", title: "Example" }] } };
const { page, browser, errors } = await createWorkbench({
  beforeNavigate: async (page, state) => {
    Object.assign(state.status, { vm_running: true, ready: true, local_vm_storage: true });
    await page.route("**/api/host-tools", route => route.fulfill({ json: { plugins: [plugin] } }));
    await page.route("**/api/app-accounts", route => {
      if (route.request().method() === "GET") return route.fulfill({ json: { apps: [app] } });
      const body = route.request().postDataJSON();
      if (body.action !== "refresh") mutations.push(body);
      if (body.action === "prefer_desktop") app.preferred_desktop = body.id;
      if (body.action === "default_launch_args") app.default_launch_args = body.launch_args;
      if (body.action === "join") {
        original.launch_args = app.default_launch_args;
        app.default.listed = true;
        app.accounts.push(original);
      }
      if (body.action === "update") {
        if (body.order) app.accounts = body.order.map(id => app.accounts.find(a => a.id === id));
        else Object.assign(app.accounts.find(a => a.id === body.id), body);
        if (body.enabled === false && body.id === app.preferred_desktop) app.preferred_desktop = "";
      }
      return route.fulfill({ json: { ok: true } });
    });
    await page.route("**/api/app-accounts/example/*/desktop/status", route =>
      route.fulfill({ json: { installed: false, running: false } }));
  },
});
page.setDefaultTimeout(6000);
const button = (name, root = page) => root.getByRole("button", { name, exact: true });
const manage = button("Example 账号管理");
const cards = page.locator(".app-accounts article");
const rows = page.locator(".app-desktop-nav .account-desktop-list .account-desktop-row");
const rowLabels = () => rows.locator(".account-desktop-label").allTextContents();
const second = page.getByRole("article", { name: /Second/ });
try {
  await manage.click();
  await button("Example 的账号窗口").click();
  const detected = page.locator(".app-accounts .claude-detected");
  await button("设为默认", second).click();
  await button("设为默认", detected).waitFor();
  assert.equal(await cards.first().getAttribute("aria-label"), "#02 Second");
  assert.deepEqual(await rowLabels(), ["Second", original.email]);
  assert.deepEqual(mutations, [{ app: "example", action: "prefer_desktop", id: other.id }]);
  await button("设置", detected).click();
  await detected.getByRole("textbox", { name: "账号备注" }).fill("Local");
  await button("保存备注", detected).click();
  await detected.getByText("Local", { exact: true }).waitFor();
  assert.deepEqual(await rowLabels(), ["Second", "Local"]);
  assert.equal(mutations.length, 1, "a display name never joins or edits the host account");
  await page.reload();
  await manage.click();
  await button("Example 的账号窗口").click();
  await detected.getByText("Local", { exact: true }).waitFor();
  assert.deepEqual(await rowLabels(), ["Second", "Local"]);
  await button("隐藏账号名和邮箱").click();
  assert.doesNotMatch(await detected.innerHTML() + await rows.last().innerHTML(), /original@example|Local/);
  await button("隐藏账号名和邮箱").click();
  await rows.last().hover();
  await button("重命名", rows.last()).click();
  const dialog = page.getByRole("dialog");
  await dialog.getByRole("textbox", { name: "账号备注" }).fill("Original");
  await button("保存名称", dialog).click();
  await detected.getByText("Original", { exact: true }).waitFor();
  await button("设为默认", detected).click();
  await button("设为默认", second).waitFor();
  assert.deepEqual(await rowLabels(), ["Original", "Second"]);
  assert.equal(await cards.first().getAttribute("aria-label"), "Original");
  assert.equal(app.preferred_desktop, "");
  assert.deepEqual(app.accounts, [other]);
  await button("设置", detected).click();
  const initialArgs = detected.getByRole("textbox", { name: "Original 的启动参数" });
  const save = button("保存", detected.locator(".desktop-launch-args-form"));
  await initialArgs.fill("--remote-debugging-port=0");
  await save.click();
  await page.getByText("启动参数已保存，重启应用窗口后生效。").waitFor();
  assert.deepEqual(app.default_launch_args, ["--remote-debugging-port=0"]);
  assert.equal(other.launch_args, undefined);
  await initialArgs.fill("");
  await save.click();
  await button("加入调度", detected).click();
  assert.deepEqual(app.default_launch_args, []);
  const first = page.getByRole("article", { name: /Original/ });
  await button("设置", first).click();
  assert.deepEqual(await rowLabels(), ["Original", "Second"]);
  assert.equal(original.label, "Original");
  assert.deepEqual(app.accounts.map(a => a.id), [other.id, original.id]);
  assert.equal(await first.getByRole("textbox", { name: "账号备注" }).inputValue(), "Original");
  await first.getByRole("textbox", { name: "账号命令名" }).fill("original");
  await button("保存名称", first).click();
  const args = first.getByRole("textbox", { name: "Original 的启动参数" });
  assert.equal(await args.inputValue(), "");
  await args.fill("--remote-debugging-port=0");
  const saveJoined = button("保存", first.locator(".desktop-launch-args-form"));
  await saveJoined.click();
  await page.waitForFunction(() => document.querySelector(".desktop-launch-args-form button")?.disabled);
  await page.getByText("启动参数已保存，重启应用窗口后生效。").waitFor();
  assert.deepEqual(original.launch_args, ["--remote-debugging-port=0"]);
  assert.equal(other.launch_args, undefined);
  await button("设为默认", second).click();
  await button("设为默认", first).waitFor();
  assert.deepEqual(await rowLabels(), ["Second", "Original"]);
  assert.equal(original.name, "original");
  assert.deepEqual(original.launch_args, ["--remote-debugging-port=0"]);
  assert.equal(other.launch_args, undefined);
  assert.equal(await cards.first().getAttribute("aria-label"), "#02 Second");
  await button("设为默认", first).click();
  await button("设为默认", second).waitFor();
  assert.deepEqual(await rowLabels(), ["Original", "Second"]);
  await button("设为默认", second).click();
  await button("设为默认", first).waitFor();
  assert.equal(mutations.some(m => m.order), false);
  await button("均衡分配").click();
  const priority = page.locator(".app-account-priority");
  await button("下移", priority.getByRole("group", { name: "Second" })).click();
  await priority.getByRole("group").first().getByText("Original").waitFor();
  assert.deepEqual(app.accounts.map(a => a.id), [original.id, other.id]);
  assert.equal(app.preferred_desktop, other.id);
  assert.deepEqual(await rowLabels(), ["Second", "Original"]);
  assert.equal(await cards.first().getAttribute("aria-label"), "#02 Second");
  await button("均衡分配").click();
  await button("隐藏账号名和邮箱").click();
  const panel = page.locator(".app-accounts");
  await panel.getByRole("article", { name: "#02", exact: true }).waitFor();
  assert.doesNotMatch(await panel.innerHTML(), /Original|Second|second@example/);
  await button("隐藏账号名和邮箱").click();
  await Promise.all([
    page.waitForResponse(r => r.url().endsWith(`/example/${other.id}/desktop/status`)),
    page.locator(".app-desktop-nav .sidebar-link").first().click(),
  ]);
  await manage.click();
  await second.getByRole("checkbox").first().click();
  await page.getByText("首选账号已停用或移除，已恢复应用默认窗口。").waitFor();
  assert.equal(app.preferred_desktop, "");
  assert.deepEqual(errors, []);
} catch (error) {
  console.error((await page.locator("body").innerText()).slice(0, 600), errors);
  throw error;
} finally {
  await browser.close();
}
