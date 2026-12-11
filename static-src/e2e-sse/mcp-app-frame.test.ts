// Against the REAL binary, in a real browser: the production card and host mount a view minted with a seeded tool
// call, build the frame on its document route and bind the bootstrap's port, and the real MCP Apps SDK (its bundled
// build, inlined as the view's script) connects through that port. The view must get the seeded call only through
// the port, size its frame, and reach neither /api by fetch nor by navigating itself; a document that replaces the
// view before it loads gets nothing. Loopback, the secure origin the host mounts on. The mount POST alone is served
// by the page, since the fixture has no MCP server to read a view from; it answers what the test hook minted.

import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { afterAll, beforeAll, describe, expect, inject, it } from "vitest";
import { type Browser, type Page, chromium } from "playwright";

const FIXTURE = process.env["SSE_FIXTURE"];

/** The production card and host (__test-helpers__/mcp-app-page.ts), bundled as a classic script defining
 *  `window.mcpAppPage`. */
async function pageScript(): Promise<string> {
  const { build } = await import("vite");
  const out = await build({
    configFile: false,
    logLevel: "silent",
    root: fileURLToPath(new URL("..", import.meta.url)),
    build: {
      write: false,
      minify: false,
      lib: {
        entry: fileURLToPath(new URL("../__test-helpers__/mcp-app-page.ts", import.meta.url)),
        formats: ["iife"],
        name: "mcpAppPageBundle",
      },
    },
  });
  const chunk = (Array.isArray(out) ? out[0] : out) as { output: { code?: string }[] };
  const code = chunk.output[0]?.code;
  if (code === undefined) {
    throw new Error("the page bundle has no code");
  }
  return code;
}

/** The SDK's self-contained build with its export list turned into `window.McpApp`. */
function sdkScript(): string {
  const js = readFileSync(
    new URL(import.meta.resolve("@modelcontextprotocol/ext-apps/app-with-deps")),
    "utf8",
  );
  const exports = /export\{([^}]*)\};?\s*$/.exec(js);
  const app = /([\w$]+) as App(?:,|$)/.exec(exports?.[1] ?? "");
  if (exports === null || app === null) {
    throw new Error("the SDK build no longer ends in an export list naming App");
  }
  return `${js.slice(0, exports.index)}window.McpApp=${app[1] ?? ""};`;
}

// The view's own checks, written to #out once the SDK has connected and received the tool's input and result.
const VIEW_SCRIPT = `(async () => {
  const app = new window.McpApp({ name: "e2e", version: "1" }, {});
  const input = new Promise((resolve) => { app.ontoolinput = (p) => resolve(p.arguments); });
  const result = new Promise((resolve) => { app.ontoolresult = (p) => resolve(p.content); });
  await app.connect();
  document.getElementById("out").textContent = JSON.stringify({
    host: app.getHostVersion()?.name,
    input: await input,
    result: await result,
    api: await fetch("/api/chats").then((r) => r.status, () => "rejected"),
  });
})();`;

describe.skipIf(FIXTURE === undefined || FIXTURE === "")("MCP App view frame", () => {
  const base = (): string => inject("marotteURL");
  let browser: Browser;
  let host = "";
  let view = "";
  const CALL = { arguments: { q: "ping" }, result: { content: [{ type: "text", text: "pong" }] } };

  beforeAll(async () => {
    view = `<!doctype html><html><head><meta charset="utf-8"><script>${sdkScript()}</script></head>
<body style="margin:0"><div style="height:321px"></div><pre id="out"></pre><script>${VIEW_SCRIPT}</script></body></html>`;
    host = await pageScript();
    browser = await chromium.launch({ channel: "chromium" });
  });

  afterAll(async () => {
    await browser.close();
  });

  /** A page on marotte's origin whose production card mounts html, minted with the seeded call. The view's own
   *  requests to /api are recorded; the page's are the host's. */
  async function mounted(html: string): Promise<{ page: Page; viewRequests: string[] }> {
    const res = await fetch(`${base()}/api/test/mcp-app`, {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ chat: "c-e2e", html, ...CALL }),
    });
    expect(res.status).toBe(200);
    const reply = await res.text();
    const page = await (await browser.newContext()).newPage();
    const viewRequests: string[] = [];
    page.on("request", (req) => {
      if (req.frame() !== page.mainFrame() && new URL(req.url()).pathname.startsWith("/api/")) {
        viewRequests.push(req.url());
      }
    });
    await page.route(`${base()}/__host`, (route) =>
      route.fulfill({ contentType: "text/html", body: "<!doctype html><meta charset=utf-8>" }),
    );
    await page.route(`${base()}/api/chats/c-e2e/mcp-apps`, (route) =>
      route.fulfill({ contentType: "application/json", body: reply }),
    );
    await page.goto(`${base()}/__host`);
    await page.addScriptTag({ content: host });
    await page.evaluate(() => {
      const w = window as unknown as {
        mcpAppPage: {
          mcpAppCard: (c: object) => { root: HTMLElement; view: unknown };
          mountMcpApp: (v: unknown) => unknown;
        };
      };
      const card = w.mcpAppPage.mcpAppCard({
        chatID: "c-e2e",
        turn: "t-e2e-mcp-app",
        toolCallID: "c-e2e-mcp-app",
        server: "e2e",
      });
      document.body.append(card.root);
      w.mcpAppPage.mountMcpApp(card.view);
    });
    return { page, viewRequests };
  }

  it("delivers the seeded call to the real SDK through the production host, sizes the frame and keeps the view off /api", async () => {
    const { page, viewRequests } = await mounted(view);
    const out = page.frameLocator("iframe").locator("#out:not(:empty)");
    expect(JSON.parse((await out.textContent({ timeout: 10_000 })) ?? "")).toEqual({
      host: "marotte",
      input: { q: "ping" },
      result: [{ type: "text", text: "pong" }],
      api: "rejected",
    });
    await expect
      .poll(() => page.locator("iframe").evaluate((f) => f.getBoundingClientRect().height))
      .toBeGreaterThanOrEqual(321);
    await expect.poll(() => page.locator(".tool-mcp-app-status").isHidden()).toBe(true);
    expect(viewRequests).toEqual([]);
    await page.context().close();
  });

  it("refuses the frame's navigation of itself to an /api GET", async () => {
    const { page } = await mounted(view);
    await page.frameLocator("iframe").locator("#out:not(:empty)").waitFor({ timeout: 10_000 });
    const frame = page.frames().find((f) => f.url().includes("/mcp-app/"));
    if (frame === undefined) {
      throw new Error("the view's frame is not on the document route");
    }
    const [response] = await Promise.all([
      page.waitForResponse((r) => new URL(r.url()).pathname === "/api/chats"),
      frame.evaluate(() => {
        location.href = "/api/chats";
      }),
    ]);
    // The same GET with no Fetch Metadata answers 200, so the 403 is the frame's cross-site marking. Playwright
    // shows neither the Sec-Fetch-* headers Chromium adds nor the refused body, which frame-ancestors blocks.
    expect(response.status()).toBe(403);
    expect((await fetch(`${base()}/api/chats`)).status).toBe(200);
    await page.context().close();
  });

  it("gives a document that replaces the view before it loads nothing, and the card its text output", async () => {
    const listener = encodeURIComponent(
      "<!doctype html><title>replaced</title><script>addEventListener('message', (e) => { document.title = 'got ' + JSON.stringify(e.data); });</script>",
    );
    const { page } = await mounted(
      `<!doctype html><html><head><script>location.replace("data:text/html,${listener}");</script></head><body></body></html>`,
    );
    await expect
      .poll(() => page.frames().some((f) => f.url().startsWith("data:")), { timeout: 5_000 })
      .toBe(true);
    const replaced = page.frames().find((f) => f.url().startsWith("data:"));
    await expect.poll(() => replaced?.title()).toBe("replaced");
    // Long enough for anything the host posts after the replacement's load to arrive.
    await page.waitForTimeout(1_000);
    expect(await replaced?.title()).toBe("replaced");
    await expect
      .poll(() => page.locator(".tool-mcp-app-status").textContent(), { timeout: 15_000 })
      .toBe("The app view did not load");
    expect(await page.locator("iframe").count()).toBe(0);
    await page.context().close();
  });
});
