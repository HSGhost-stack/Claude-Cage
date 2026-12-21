import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

// Exercise the assembled workbench with only fixture accounts and windows.
const profile = { id: "opaque", number: 4, email: "private@example.test", name: "private-name", enabled: true, status: "ready" };
const agent = { id: "codex", title: "Codex", accounts: true, desktop_plugin: "editor", desktop_app_id: "desk",
  capabilities: ["desktop", "accounts", "terminal"], terminal: { kind: "agent" } };
const app = { ...agent, app: agent.id, desktop: true, cli: true, login: ["desktop"], accounts: [profile], preferred_desktop: profile.id };
const starts = [], reloads = [];
let failAccounts = false;
let releaseAccounts;
const gate = new Promise(resolve => { releaseAccounts = resolve; });
const { page, state, browser, errors } = await createWorkbench({
  waitForReady: false,
  beforeNavigate: async (page, state) => {
    page.setDefaultTimeout(6000);
    const { workspace } = state.settings;
    Object.assign(state.status, { workspace, vm_running: true, ready: true, local_vm_storage: true, account_desktops_supported: true,
      safety: { gate: { mode: "open", until: "2099-01-01T00:00:00Z" } } });
    state.active = "startup";
    state.tabs = [{ id: state.active, startupHome: true, kind: "web", title: "Blank", url: "about:blank" }];
    const reader = { id: agent.id, title: agent.title, accounts: [{ id: profile.id, title: profile.email }],
      sources: [{ id: "shell", kind: "cli", title: "CLI", send: true }] };
    const chat = { agent: agent.id, id: "chat", account: profile.id, account_title: profile.email,
      workspace, kind: "cli", source: "shell", title: "Example chat" };
    const plugin = { name: "editor", enabled: true, supported: true, contributes: {
      desktop_apps: [{ id: "desk", title: "Codex" }, { id: "other", title: "Standalone" }],
      views: [{ id: "docs", title: "Docs", url: "/docs" }],
    } };
    await page.route("**/api/**", async route => {
      const request = route.request();
      const path = new URL(request.url()).pathname.slice(4);
      const reply = json => route.fulfill({ json });
      if (path === "/host-tools") return reply({ plugins: [plugin], catalog: [] });
      if (path === "/agents") return reply({ agents: [agent], cli: { default: agent.id, disabled: [] } });
      if (path === "/app-accounts") {
        await gate;
        if (failAccounts) return route.fulfill({ status: 503, body: "Unavailable" });
        return reply({ apps: [app] });
      }
      if (path === "/claude-accounts") return reply({ accounts: [{ ...profile, number: 5 }] });
      if (path === "/cli/sessions") return reply({ sessions: [{ workspace, source: "cli", id: "native", title: "Native chat",
        account_id: profile.id, account_label: profile.email }] });
      if (path === "/conversation-agents") return reply({ agents: [reader] });
      if (path === "/conversations") return reply({ conversations: [chat] });
      if (path === "/browser/reload") {
        reloads.push(request.postDataJSON());
        if (reloads.length === 1) return route.fulfill({ status: 503, body: "Not ready" });
        state.tabs[0].startupHome = false;
        return reply({ ok: true });
      }
      if (path.endsWith("/desktop/status") || path.startsWith("/desktop-apps/") && path.endsWith("/status"))
        return reply({ installed: true, running: false });
      if (path.endsWith("/start")) {
        starts.push(path);
        return reply({ local: true });
      }
      return route.fallback();
    });
  },
});

try {
  const button = name => page.getByRole("button", { name, exact: true });
  const waitForStart = async (locator, path) => {
    const request = page.waitForResponse("**/api" + path);
    await locator.click();
    await request;
  };
  const early = button("打开 Codex");
  await early.waitFor();
  assert.ok(await early.isDisabled());
  await early.evaluate(node => node.click());
  assert.ok(await button("打开 Docs").isEnabled());
  const chat = page.locator(".project-chat-link");
  await chat.waitFor();
  const projectDesktop = async (suffix = "") => {
    await page.locator(".project-choose").first().click();
    const item = page.getByRole("menuitem", { name: "打开 Codex · 桌面版" + suffix, exact: true });
    await item.waitFor();
    return item;
  };
  assert.ok(await (await projectDesktop()).isDisabled());
  await page.keyboard.press("Escape");
  assert.deepEqual(starts, []);
  releaseAccounts();
  await button("Codex 账号管理").click();
  const privacy = button("隐藏账号名和邮箱");
  await privacy.click();
  await page.locator('.project-chat-link[title="Example chat · #04"]').waitFor();
  await page.locator('.sidebar-session[aria-label="Native chat · #05"]').waitFor();
  const assertPrivate = async () => {
    const text = await page.evaluate(() => [document.body.innerText, ...[...document.querySelectorAll("[title], [aria-label]")]
      .flatMap(node => [node.title, node.ariaLabel])].join("\n"));
    assert.doesNotMatch(text, /private@example\.test|private-name/);
  };
  await assertPrivate();
  await privacy.click();
  await page.locator('.project-chat-link[title="Example chat · private@example.test"]').waitFor();
  await privacy.click();
  await page.locator(".project-choose").first().click();
  await page.locator('.terminal-create-menu [title="Codex · CLI · #04"]').waitFor();
  await assertPrivate();
  await page.getByRole("menuitem", { name: "Codex 终端" }).click();
  await page.getByRole("combobox", { name: "启动账号" }).click();
  const choice = page.locator('[role="option"][data-value="opaque"]');
  assert.equal(await choice.innerText(), "#04");
  await choice.click();
  await assertPrivate();
  await page.keyboard.press("Escape");
  const opened = page.waitForRequest("**/api/conversations/codex/opaque/chat");
  await chat.click();
  await opened;
  await assertPrivate();
  await button("设置").click();
  await button("会话管理").click();
  await page.locator(".session-matrix button").filter({ hasText: "Codex" }).click();
  await page.locator('.session-account-row [title="#04"]').waitFor();
  await assertPrivate();
  await button("返回工作台").click();
  const accountPath = "/app-accounts/codex/opaque/desktop/start";
  const defaultPath = "/desktop-apps/editor/desk/start";
  await waitForStart(button("Codex"), accountPath);
  assert.deepEqual(starts, [accountPath]);
  await waitForStart(page.locator('.app-desktop-nav button[title="应用默认窗口，用它自己的登录"]'), defaultPath);
  await waitForStart(button("打开 Standalone"), "/desktop-apps/editor/other/start");
  await waitForStart(await projectDesktop(), accountPath);
  await waitForStart(await projectDesktop(" · 应用默认窗口"), defaultPath);
  await waitForStart(await projectDesktop(" · #04"), accountPath);
  if (reloads.length < 2) await page.waitForResponse("**/api/browser/reload");
  assert.deepEqual(reloads, Array(2).fill({ id: "startup", mode: "startup" }));

  failAccounts = true;
  await page.reload();
  await early.waitFor();
  await page.locator('.sidebar-link:not(:disabled)[aria-label="打开 Codex"]').waitFor();
  const projectRetry = page.waitForResponse("**/api/app-accounts");
  await (await projectDesktop()).click();
  assert.equal((await projectRetry).status(), 503);
  const retried = page.waitForResponse("**/api/app-accounts");
  await early.click();
  await retried;
  failAccounts = false;
  state.status.account_desktops_supported = false;
  await page.reload();
  await button("Codex 账号管理").click();
  assert.equal(await page.locator(".app-desktop-nav").count(), 0);
  assert.ok(await page.locator(".sidebar-link").filter({ hasText: "Standalone" }).isDisabled());
  assert.ok(await button("添加账号").isDisabled());
  assert.ok(await button("打开终端").isEnabled());
  assert.ok(await button("打开 Docs").isEnabled());
  assert.equal(await button("打开应用").count(), 0);

  state.status.account_desktops_supported = true;
  state.status.job = { running: true, kind: "stop" };
  await page.reload();
  await button("Codex 账号管理").waitFor();
  assert.ok(await button("打开 Standalone").isDisabled());
  assert.ok(await button("Codex").isDisabled());
  state.status.job = { running: false };
  state.status.vm_running = state.status.ready = false;
  await page.reload();
  await button("Codex 账号管理").waitFor();
  assert.ok(await button("打开 Standalone").isDisabled());
  assert.ok(await button("Codex").isDisabled());
  await button("Codex 账号管理").click();
  await page.getByText("默认打开", { exact: true }).waitFor();
  assert.ok(await button("恢复默认窗口").isEnabled());
  assert.ok(await button("打开应用").isDisabled());
  assert.ok(await button("添加账号").isDisabled());
  await page.locator(".app-account-profile .claude-config-toggle").click();
  await page.locator(".app-accounts .claude-scheduling-trigger[aria-expanded]").click();
  assert.equal(await page.locator(".app-account-profile .desktop-launch-args-form input:enabled").count(), 1);
  assert.equal(await page.locator(".app-accounts-launch-args .desktop-launch-args-form input:enabled").count(), 2);
  assert.deepEqual(starts, [accountPath, defaultPath, "/desktop-apps/editor/other/start", accountPath, defaultPath, accountPath]);
  assert.deepEqual(errors, []);
  console.log("PASS: account privacy, delayed application routing, startup recovery and desktop availability");
} finally {
  releaseAccounts();
  await browser.close();
}
