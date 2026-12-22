import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";
import { startDisplay } from "./rfb-wire-fixture.mjs";

const display = await startDisplay(process.env.CAGE_UI_URL || "http://127.0.0.1:5198");
const id = "1234567890abcdef12345678", actions = [];
let installed = false, credentials = 200, reported = "", engineCalls = 0;
const { page, browser, errors, state } = await createWorkbench({
  mockWebSockets: false, url: display.url,
  beforeNavigate: async (page, state) => {
    state.status.vm_running = state.status.ready = state.status.account_desktops_supported = true;
    state.tabs = [{ id: "old", kind: "web", title: "原有标签", url: "https://example.test" }];
    state.active = "old";
    state.settings.browser_home_url = "https://example.test/home";
    await page.route("**/api/app-accounts", route => route.fulfill({ json: { apps: [
      { app: "example", plugin: "example-agent", title: "Example", accounts: [{ id, number: 1, label: "测试账号", status: "ready" }] },
    ] } }));
    await page.route("**/api/environment/versions", route => route.fulfill({
      json: { vm_running: true, tools: { firefox: { current: reported } } },
    }));
    await page.route("**/api/browser/engine", route => {
      engineCalls++;
      const { engine } = route.request().postDataJSON();
      if (engine === "firefox" && !installed) return route.fulfill({ status: 409, contentType: "text/plain; charset=utf-8", body: "此环境尚未安装 Firefox ESR，请更新环境工具。" });
      state.settings.browser_engine = engine;
      return route.fulfill({ json: { engine } });
    });
    await page.route("**/api/agent-browsers/**", route => {
      const [app, account_id, action] = new URL(route.request().url()).pathname.split("/").slice(-3);
      if (action === "vnc-credentials") return route.fulfill(credentials === 200
        ? { json: { password: "fixture" } } : { status: credentials, body: "fixture" });
      if (action === "resize") return route.fulfill({ json: {} });
      const input = route.request().postDataJSON();
      actions.push({ app, account_id, action, ...input });
      return route.fulfill({ json: { app, account_id, id: app === "shared" ? "shared-firefox" : "example-display",
        running: action === "open", engine: input.engine, standalone: true } });
    });
  },
});
const button = name => page.getByRole("button", { name, exact: true });
const choose = button("选择浏览器内核和账号");
const dialog = page.getByRole("dialog", { name: "浏览器内核和账号" });
const pane = page.locator(".agent-browser-window");
page.setDefaultTimeout(9000);
try {
  await choose.click();
  assert.equal(await button("Chromium").getAttribute("aria-pressed"), "true");
  await dialog.getByText("未安装", { exact: true }).waitFor();
  assert.equal(await button("Firefox").isDisabled(), true);
  assert.equal(await button("Chrome").isDisabled(), true);
  assert.equal(await button("打开共享浏览器 · Chromium").isEnabled(), true);
  assert.equal(engineCalls, 0);
  await button("关闭面板").click();
  reported = "Mozilla Firefox 140 ESR";
  await choose.click();
  // An engine can disappear after probing. Keep the backend check.
  await button("Firefox").click();
  await button("打开共享浏览器 · Firefox").click();
  await dialog.getByRole("alert").filter({ hasText: "尚未安装 Firefox ESR" }).waitFor();
  assert.equal(actions.length, 0);
  installed = true;
  await button("打开共享浏览器 · Firefox").click();
  await pane.getByText("共享浏览器", { exact: true }).waitFor();
  await pane.getByText("正在连接…").waitFor({ state: "hidden" });
  await pane.locator("canvas").click();
  await page.keyboard.press("x");
  await page.waitForTimeout(200);
  assert.ok(display.stats.keys.length > 0 && display.stats.frames > 0);
  await button("新标签页").click();
  await page.reload();
  await button("打开浏览器").click();
  await pane.waitFor();
  assert.equal(actions.at(-1).engine, "firefox");
  await button("切换浏览器").click();
  await dialog.getByText("测试账号", { exact: true }).click();
  await pane.getByText("Example · 测试账号").waitFor();
  assert.deepEqual(actions.at(-1), { app: "example", account_id: id, action: "open", engine: "firefox" });
  assert.equal(actions[1].url, state.settings.browser_home_url);
  await button("切换浏览器").click();
  await button("Chromium").click();
  await button("仅保存默认内核").click();
  await dialog.waitFor({ state: "hidden" });
  assert.equal(state.settings.browser_engine, "chromium");
  const newTab = page.waitForResponse(response => response.url().endsWith("/api/agent-browsers/example/" + id + "/open"));
  await button("新标签页").click();
  await newTab;
  assert.equal(actions.at(-1).engine, "firefox");
  assert.equal(state.settings.browser_engine, "chromium", "a new tab must not change the saved engine");
  await button("关闭浏览器").click();
  await page.getByRole("dialog").getByRole("button", { name: "关闭浏览器", exact: true }).click();
  await pane.waitFor({ state: "hidden" });
  assert.deepEqual(actions.at(-1), { app: "example", account_id: id, action: "stop" });
  await choose.click();
  await button("Chromium").click();
  await button("打开共享浏览器 · Chromium").click();
  await page.locator(".browser-chrome").waitFor();
  assert.equal(state.settings.browser_engine, "chromium");
  // A reconnectable interruption must not close the window. A confirmed
  // last-tab exit retires it without a second stop request.
  await choose.click();
  await button("Firefox").click();
  await button("打开共享浏览器 · Firefox").click();
  await pane.locator("canvas").waitFor();
  const probe = status => page.waitForResponse(response =>
    response.url().endsWith("/vnc-credentials") && response.status() === status);
  credentials = 409;
  const transient = probe(409);
  display.disconnect();
  await transient;
  assert.ok(await pane.isVisible());
  credentials = 200;
  await probe(200);
  await pane.locator("canvas").waitFor();
  credentials = 410;
  const exited = probe(410);
  display.disconnect();
  await exited;
  await pane.waitFor({ state: "hidden" });
  assert.equal(actions.filter(item => item.action === "stop").length, 1);
  assert.deepEqual(errors, []);
  console.log("PASS engine selection, unavailable Firefox, persistent selection, RFB display and input, account switching, close and Chromium return");
} catch (err) {
  console.error(errors, actions, (await page.locator("body").innerText()).slice(-700));
  throw err;
} finally {
  await browser.close();
  await display.close();
}
