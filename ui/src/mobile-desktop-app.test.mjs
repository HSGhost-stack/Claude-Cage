import test from "node:test";
import assert from "node:assert/strict";

globalThis.location = { pathname: "/" };
globalThis.window = { devicePixelRatio: 2 };
globalThis.ResizeObserver = class {
  observe() {}
  disconnect() {}
};
globalThis.Image = class {
  set src(value) { this._src = value; }
  async decode() {}
};

const { connectDisplay } = await import("./mobile-cli/browser-session.mjs");

const json = (value, status = 200) => new Response(JSON.stringify(value), { status, headers: { "Content-Type": "application/json" } });

async function openWith(options, reply) {
  const originalFetch = globalThis.fetch;
  const requests = [];
  globalThis.fetch = async (url, init = {}) => {
    const body = init.body ? JSON.parse(init.body) : null;
    requests.push({ url, body });
    if (url.endsWith("/open")) return reply(body);
    if (url.includes("/frame")) {
      return json({ id: "desktop-app", document: "doc", width: 390, height: 640, image: "Y29kZXg=", window: "desktop", shared: true, title: "Codex" });
    }
    if (url.endsWith("/close")) return json({ id: "desktop-app" });
    throw new Error("unexpected URL " + url);
  };
  let settle;
  const settled = new Promise(resolve => { settle = resolve; });
  const session = connectDisplay({ clientWidth: 390, clientHeight: 640 }, next => {
    if (next.frame || next.error) settle(next);
  }, "desktop-app", true, "desktop", "", options);
  try {
    const state = await settled;
    return { state, open: requests.find(r => r.url.endsWith("/open")) };
  } finally {
    session.close();
    globalThis.fetch = originalFetch;
  }
}

test("a desktop open names the agent's application and account", async () => {
  const { state, open } = await openWith({ app: "codex", account: "0123456789abcdef01234567", title: "Codex" },
    body => json({ id: body.id, app: "0123456789abcdef01234567" }));
  assert.match(open.url, /\/api\/mobile\/desktop\/open$/);
  assert.equal(open.body.app, "codex");
  assert.equal(open.body.account, "0123456789abcdef01234567");
  assert.equal(state.frame?.title, "Codex");
});

test("without app the open request is unchanged (Claude Desktop)", async () => {
  const { open } = await openWith(undefined, body => json({ id: body.id }));
  assert.deepEqual(Object.keys(open.body).sort(), ["height", "id", "width"]);
  const withAccountOnly = await openWith({ account: "0123456789abcdef01234567" }, body => json({ id: body.id }));
  assert.equal("account" in withAccountOnly.open.body, false, "an account alone names no application");
});

test("an application that is not running shows the computer's message", async () => {
  const { state } = await openWith({ app: "codex", title: "Codex" },
    () => new Response("Codex 没有在运行，请先在电脑上打开它", { status: 409 }));
  assert.match(state.error, /Codex 没有在运行/);
  assert.equal(state.reopen, true);
});

test("RemoteDisplay exposes app, account and appTitle props", async () => {
  const { readFileSync } = await import("node:fs");
  const source = readFileSync(new URL("./mobile-cli/remote-browser.jsx", import.meta.url), "utf8");
  assert.match(source, /export function RemoteDisplay\(\{[^}]*app = "", account = "", appTitle = ""\}\)/);
  assert.match(source, /quality: desktopQualityRef\.current, app, account, title: name/);
});
