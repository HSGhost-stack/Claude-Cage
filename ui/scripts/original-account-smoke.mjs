// Exercise the same-version capability handshake, original-home settings and
// long Windows program assignments in an isolated desktop workbench.
import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

const login = { status: "ready", email: "original@example.invalid" };
const other = { id: "a".repeat(24), number: 1, label: "Work", enabled: true, status: "ready" };
const app = { app: "example", title: "Example", desktop: true, desktop_plugin: "studio-tools", desktop_app_id: "editor",
  default_account_settings: true, egress: true, command: "studio", default: login, accounts: [other], preferred_desktop: other.id };
const plugin = { name: "studio-tools", enabled: true, supported: true,
  contributes: { desktop_apps: [{ id: "editor", title: "Example" }] } };
const changes = [];
const programs = ["build-windows.bat", "build-android.bat", "build-linux.bat", "b".repeat(160) + ".bat"]
  .map(file => ({program: "d:\\projects\\cage\\cage\\build\\" + file, capability: "dev_tools"}));
const { page, browser, errors } = await createWorkbench({
  beforeNavigate: async (page, state) => {
    Object.assign(state.status, { vm_running: true, ready: true, local_vm_storage: true, account_desktops_supported: true });
    const capabilities = { assigned: programs, capabilities: [{ id: "dev_tools", mode: "allow", assignable: true }] };
    await page.route("**/api/host-tools", route => route.fulfill({ json: { plugins: [plugin], capabilities } }));
    await page.route("**/api/app-accounts", route => {
      if (route.request().method() === "GET") return route.fulfill({ json: { apps: [app] } });
      const body = route.request().postDataJSON();
      if (body.action !== "refresh") changes.push(body);
      if (body.action === "configure_default") {
        login.listed = true;
        const id = "b".repeat(24);
        app.accounts.push({ id, source: "default", enabled: false, number: 2, email: login.email, status: "ready", name: body.name });
        return route.fulfill({ json: { ok: true, id } });
      }
      if (body.action === "update") Object.assign(app.accounts.find(a => a.id === body.id), body);
      if (body.action === "prefer_desktop") app.preferred_desktop = body.id;
      return route.fulfill({ json: { ok: true } });
    });
  },
});
page.setDefaultTimeout(8000);
const button = (name, root = page) => root.getByRole("button", { name, exact: true });
try {
  await button("Example 账号管理").click();
  const cards = page.locator(".app-accounts article");
  const original = cards.last();
  await button("设置", original).click();
  await original.getByText("账号出口", {exact:true}).waitFor();
  assert.equal(changes.length, 0);
  await original.getByRole("textbox", {name:"账号命令名"}).fill("personal");
  await button("保存名称", original).click();
  await original.getByText("cage studio personal", {exact:true}).waitFor();
  assert.deepEqual(changes[0], {app:"example", action:"configure_default", identity:login.email, name:"personal"});
  assert.equal(await original.getByRole("checkbox").isChecked(), false);
  await original.getByRole("textbox", {name:"账号备注"}).fill("Home");
  await button("保存备注", original).click();
  await original.getByText("#02 Home", {exact:true}).waitFor();
  assert.deepEqual(changes[1], {app:"example", action:"update", id:app.accounts[1].id, label:"Home"});
  await button("设为默认", original).click();
  await cards.first().getByText("#02 Home", {exact:true}).waitFor();
  assert.equal(app.accounts[1].enabled, false);
  assert.equal(app.accounts[1].name, "personal");
  await page.locator('button[aria-label="设置"]').click();
  await button("电脑操作确认").click();
  const area = page.locator(".host-capability-programs");
  await area.locator("code").first().waitFor();
  for (const width of [1440, 940, 680, 420]) {
    await page.setViewportSize({width,height:930});
    await area.scrollIntoViewIfNeeded();
    const result = await area.evaluate(el => [...el.querySelectorAll("li")].map(row => {
      const [path, category, remove] = [...row.children].map(n => n.getBoundingClientRect());
      return { overflow: row.scrollWidth > row.clientWidth + 1 || el.scrollWidth > el.clientWidth + 1,
        vertical: category.height > 48, overlap: path.right > remove.left + 1 || category.right > remove.left + 1 };
    }));
    assert.equal(result.length, programs.length);
    for (const row of result) assert.deepEqual(row, { overflow:false, vertical:false, overlap:false }, String(width));
  }
  assert.deepEqual(errors, []);
} finally { await browser.close(); }
