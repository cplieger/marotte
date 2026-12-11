import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { mayHaveRun } from "./__test-helpers__/may-have-run.js";

vi.mock("./api-client.js", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  apiGet: vi.fn(),
  apiGetTyped: vi.fn(() => Promise.resolve(null)),
  apiPost: vi.fn(() => Promise.resolve(null)),
  CancellableSlot: class {
    start() {
      return new AbortController().signal;
    }
    abort() {
      /* mock no-op */
    }
  },
  withTimeout: vi.fn(
    (signal: AbortSignal | undefined, _ms: number) => signal ?? AbortSignal.timeout(30000),
  ),
  API_TIMEOUT_MS: 30000,
}));

vi.mock("./toast.js", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  info: vi.fn(),
  success: vi.fn(),
  error: vi.fn(),
  showToast: vi.fn(),
}));

vi.mock("./confirm.js", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  confirm: vi.fn(() => Promise.resolve(true)),
}));

// The rows read is routed through the mocked client, so each case answers the forge list first.
vi.mock("./actions/forge-list.js", async (importOriginal) => {
  const { apiGetTyped } = await import("./api-client.js");
  return {
    ...(await importOriginal<Record<string, unknown>>()),
    listForges: {
      dispatch: () =>
        Promise.resolve(apiGetTyped("/api/forges", (v: unknown) => v)).then((v) => v ?? null),
    },
  };
});

import { resetActionFramework } from "@cplieger/reactive/actions/testing";
import { renderForgesPanel } from "./forge-auth.js";
import { abortPoll } from "./forge-auth-oauth.js";
import { apiGetTyped } from "./api-client.js";
import { _resetForTest as resetForgeStore } from "./forge-store.js";
import { useSteppableClock, waitForOnClock } from "./__test-helpers__/fake-clock.js";
import { fill } from "./__test-helpers__/add-forms.js";

afterEach(() => {
  vi.useRealTimers();
});

const mockedApiGet = vi.mocked(apiGetTyped);

function setupDOM(): void {
  document.body.innerHTML = `<div id="forges-panel"></div>`;
}

function panel(): HTMLElement {
  return document.getElementById("forges-panel")!;
}

describe("forge-auth: the connect dialog", () => {
  const KINDS = ["github", "gitlab", "codeberg", "gitea"];

  beforeEach(() => {
    resetForgeStore();
    setupDOM();
    vi.clearAllMocks();
    resetActionFramework();
  });

  afterEach(() => {
    abortPoll();
    vi.unstubAllGlobals();
  });

  async function openPane(kind: string, oauth: Record<string, boolean> = {}): Promise<HTMLElement> {
    mockedApiGet.mockResolvedValueOnce({ forges: [], kinds: KINDS, oauth });
    await renderForgesPanel();
    panel()
      .querySelector<HTMLButtonElement>(
        `.forge-kind-section[data-kind='${kind}'] [data-forge-add]`,
      )!
      .click();
    return panel().querySelector<HTMLElement>(
      `.forge-kind-section[data-kind='${kind}'] [data-forge-slot]`,
    )!;
  }

  function deferredFetch(): {
    spy: ReturnType<typeof vi.fn<typeof fetch>>;
    answer: (r: Response) => void;
  } {
    // apiAction calls fetch only after an await, so a case may answer a call before it is made.
    const answers: PromiseWithResolvers<Response>[] = [];
    const nth = (call: number) => (answers[call] ??= Promise.withResolvers<Response>());
    let answered = 0;
    let made = 0;
    const spy = vi.fn<typeof fetch>(() => nth(made++).promise);
    vi.stubGlobal("fetch", spy);
    return { spy, answer: (r) => nth(answered++).resolve(r) };
  }

  function json(body: unknown, status = 200): Response {
    return new Response(JSON.stringify(body), { status });
  }

  /** A refusal keeps the pane open: a success repaints the whole panel after
   *  the test has ended, and that repaint lands in a later test's panel. */
  const refused = (): Response => json({ error: "refused" }, 400);

  function sentBody(spy: ReturnType<typeof vi.fn<typeof fetch>>): unknown {
    return JSON.parse(spy.mock.calls[0]![1]!.body as string);
  }

  function connectButton(slot: HTMLElement): HTMLButtonElement {
    return slot.querySelector<HTMLButtonElement>("form[data-forge-token] button[type='submit']")!;
  }

  function typeToken(slot: HTMLElement, token: string): void {
    fill(
      slot.querySelector<HTMLInputElement>("form[data-forge-token] input[type='password']")!,
      token,
    );
  }

  function setHost(slot: HTMLElement, host: string): void {
    const input = slot.querySelector<HTMLInputElement>("[data-forge-host]")!;
    input.value = host;
    input.dispatchEvent(new Event("input", { bubbles: true }));
  }

  it("offers GitLab device sign-in beside the token form", async () => {
    const slot = await openPane("gitlab", { github: true, gitlab: true });
    const start = slot.querySelector<HTMLButtonElement>("[data-forge-device-start]");
    expect(start?.textContent).toBe("Sign in with GitLab");
    expect(slot.querySelector("form[data-forge-token]")).not.toBeNull();
  });

  it("notes on GitLab's device path that a two-hour token is renewed by its refresh token", async () => {
    const slot = await openPane("gitlab", { github: true, gitlab: true });
    expect(slot.textContent).toContain("two hours on gitlab.com");
    expect(slot.textContent).toContain("renews it with the refresh token");
    expect(slot.textContent).not.toContain("connect with a token instead");
  });

  it("names the organization-restriction remedy on GitHub's device path", async () => {
    const slot = await openPane("github", { github: true });
    expect(slot.textContent).toContain("restricts OAuth apps");
    expect(slot.textContent).toContain("connect with a token instead");
  });

  it.each([
    ["with a device sign-in", "github", { github: true }],
    ["with the token path only", "gitea", {}],
    ["for another server", "other", {}],
  ])("states in the pane %s that SSH remotes are not covered", async (_, kind, oauth) => {
    const slot = await openPane(kind, oauth);
    expect(slot.querySelector(".forge-add-pane-intro")?.textContent).toContain(
      "SSH remotes are not covered",
    );
  });

  it("hides the client id field on the public host", async () => {
    const slot = await openPane("github", { github: true });
    expect(slot.querySelector<HTMLElement>("[data-forge-client-id]")!.hidden).toBe(true);
  });

  it("shows the client id field for another host and sends its value on the start body", async () => {
    const slot = await openPane("github", { github: true });
    setHost(slot, "ghe.example.com");
    const field = slot.querySelector<HTMLElement>("[data-forge-client-id]")!;
    expect(field.hidden).toBe(false);
    field.querySelector<HTMLInputElement>("input")!.value = "Iv1.abc123";
    const { spy, answer } = deferredFetch();

    slot.querySelector<HTMLButtonElement>("[data-forge-device-start]")!.click();
    answer(json({ error: "no such application", code: "client_id_invalid" }, 400));

    await vi.waitFor(() => expect(spy).toHaveBeenCalledOnce());
    expect(spy.mock.calls[0]![0]).toBe(`${location.origin}/api/forges/oauth/github/start`);
    expect(sentBody(spy)).toEqual({ host: "ghe.example.com", client_id: "Iv1.abc123" });
  });

  it("starts a public-host sign-in with no client id", async () => {
    const slot = await openPane("github", { github: true });
    const { spy, answer } = deferredFetch();

    slot.querySelector<HTMLButtonElement>("[data-forge-device-start]")!.click();
    answer(json({ error: "rate limited", code: "rate_limited" }, 429));

    await vi.waitFor(() => expect(spy).toHaveBeenCalledOnce());
    expect(sentBody(spy)).toEqual({ host: "github.com" });
  });

  it("shows Sign in busy from the press and lands a refused start's reason in place", async () => {
    useSteppableClock();
    const slot = await openPane("github", { github: true });
    const { answer } = deferredFetch();
    const start = slot.querySelector<HTMLButtonElement>("[data-forge-device-start]")!;

    start.click();
    expect(start.disabled).toBe(true);
    expect(start.getAttribute("aria-busy")).toBe("true");

    answer(json({ error: "the store cannot be written", code: "connection_unusable" }, 503));
    await vi.waitFor(() => {
      expect(start.dataset["asyncStatus"]).toBe("error");
    });
    await waitForOnClock(() => {
      expect(start.disabled).toBe(false);
    }, 3000);
    expect(start.hasAttribute("aria-busy")).toBe(false);
    expect(slot.querySelector(".forge-device-start .forge-card-status")?.textContent).toBe(
      "the store cannot be written",
    );
  });

  it("sends a token connect with no connection field the user did not set", async () => {
    const slot = await openPane("gitlab");
    const { spy, answer } = deferredFetch();
    typeToken(slot, "glpat-x");

    connectButton(slot).click();
    answer(refused());

    await vi.waitFor(() => expect(spy).toHaveBeenCalledOnce());
    expect(spy.mock.calls[0]![0]).toBe(`${location.origin}/api/forges/login`);
    expect(sentBody(spy)).toEqual({ kind: "gitlab", host: "gitlab.com", token: "glpat-x" });
  });

  it("sends each connection field the user set on the token connect", async () => {
    const slot = await openPane("gitlab");
    setHost(slot, "gitlab.internal:8080");
    const options = slot.querySelector<HTMLDetailsElement>("details.forge-options")!;
    options.open = true;
    options.querySelector<HTMLInputElement>("[name='proxy']")!.value =
      "http://proxy.example.com:3128";
    options.querySelector<HTMLInputElement>("[name='private_addresses']")!.checked = true;
    options.querySelector<HTMLInputElement>("[name='plaintext_http']")!.checked = true;
    options.querySelector<HTMLTextAreaElement>("[name='ca_pem']")!.value =
      "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n";
    options.querySelector<HTMLTextAreaElement>("[name='client_cert_pem']")!.value = "CERT";
    options.querySelector<HTMLTextAreaElement>("[name='client_key_pem']")!.value = "KEY";
    const { spy, answer } = deferredFetch();
    typeToken(slot, "glpat-x");

    connectButton(slot).click();
    answer(refused());

    await vi.waitFor(() => expect(spy).toHaveBeenCalledOnce());
    expect(spy.mock.calls[0]![0]).toBe(`${location.origin}/api/forges/login`);
    expect(sentBody(spy)).toEqual({
      kind: "gitlab",
      host: "gitlab.internal:8080",
      token: "glpat-x",
      web_base_url: "http://gitlab.internal:8080",
      proxy: "http://proxy.example.com:3128",
      private_addresses: true,
      plaintext_http: true,
      ca_pem: "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----",
      client_cert_pem: "CERT",
      client_key_pem: "KEY",
    });
  });

  it("states beside each opt-in what it lets through", async () => {
    const slot = await openPane("gitea");
    const hintFor = (name: string): string =>
      slot
        .querySelector(`details.forge-options [name='${name}']`)!
        .closest(".forge-option")!
        .querySelector(".tool-form-hint")!.textContent;

    expect(hintFor("private_addresses")).toContain("private or loopback address");
    expect(hintFor("plaintext_http")).toContain("the token travels unencrypted");
    expect(hintFor("proxy")).toContain("applies to the proxy, not to the forge");
  });

  it.each([
    ["github", "repo, read:org, workflow"],
    ["gitlab", "api"],
    ["codeberg", "write:repository, write:issue, read:user"],
    ["gitea", "write:repository, write:issue, read:user"],
  ])("names %s's minimum token scopes beside the token field", async (kind, scopes) => {
    const slot = await openPane(kind);
    expect(slot.querySelector(".forge-scopes")?.textContent).toContain(scopes);
  });

  function statusLine(slot: HTMLElement): string | null | undefined {
    return slot.querySelector("form[data-forge-token] output.rf-error")?.textContent;
  }

  it.each([
    ["a missing token's 400", 400, { error: "a token is required", code: "token_required" }],
    [
      "a rejected token's 401",
      401,
      { error: "the forge rejected the token", kind: "unauthorized" },
    ],
  ] as const)("puts %s sentence on the form and expands no row", async (_, status, body) => {
    const slot = await openPane("gitlab");
    const { spy, answer } = deferredFetch();
    typeToken(slot, "glpat-x");

    connectButton(slot).click();
    answer(json(body, status));

    await vi.waitFor(() => expect(statusLine(slot)).toBe(body.error));
    expect(spy).toHaveBeenCalledOnce();
    expect(slot.querySelector("form[data-forge-token]")).not.toBeNull();
    expect(panel().querySelector(".forge-account-row")).toBeNull();
  });

  it("refuses a saved sign-in that names no connection", async () => {
    const slot = await openPane("gitlab");
    const { answer } = deferredFetch();
    typeToken(slot, "glpat-x");

    connectButton(slot).click();
    answer(json({ forge_id: "" }));

    await vi.waitFor(() => expect(statusLine(slot)).toBe("the server answered no connection id"));
    expect(slot.querySelector("form[data-forge-token]")).not.toBeNull();
  });

  it("sends a sign-in that ran out of time once, and says so", async () => {
    useSteppableClock();
    const slot = await openPane("gitlab");
    const sentence = "the sign-in ran out of time before it was saved; nothing changed. Try again";
    const spy = vi.fn<typeof fetch>(() =>
      Promise.resolve(json({ error: sentence, code: "sign_in_timed_out" }, 504)),
    );
    vi.stubGlobal("fetch", spy);
    typeToken(slot, "glpat-x");

    connectButton(slot).click();

    await vi.waitFor(() => expect(statusLine(slot)).toBe(sentence));
    await vi.runAllTimersAsync();
    expect(spy).toHaveBeenCalledOnce();
  });

  it("sends a sign-in that met an outage once, and says it may have run", async () => {
    useSteppableClock();
    const slot = await openPane("gitlab");
    const spy = vi.fn<typeof fetch>(() =>
      Promise.resolve(json({ error: "the forge did not answer", kind: "transient" }, 503)),
    );
    vi.stubGlobal("fetch", spy);
    typeToken(slot, "glpat-x");

    connectButton(slot).click();

    await waitForOnClock(
      () => expect(statusLine(slot)).toBe(mayHaveRun("the forge did not answer")),
      3000,
    );
    await vi.runAllTimersAsync();
    expect(spy).toHaveBeenCalledOnce();
  });

  it("shows Connect busy from the press and re-enables it with the refusal's sentence", async () => {
    useSteppableClock();
    const slot = await openPane("gitlab");
    const { answer } = deferredFetch();
    typeToken(slot, "glpat-bad");
    const connect = connectButton(slot);

    connect.click();
    expect(connect.disabled).toBe(true);
    expect(connect.getAttribute("aria-busy")).toBe("true");

    answer(json({ error: "the token was refused", kind: "unauthorized" }, 401));
    await vi.waitFor(() => {
      expect(statusLine(slot)).toBe("the token was refused");
    });
    await waitForOnClock(() => {
      expect(connect.disabled).toBe(false);
    }, 3000);
    expect(connect.hasAttribute("aria-busy")).toBe(false);
  });

  it("keeps Connect busy through a background repaint of the panel", async () => {
    const slot = await openPane("gitlab");
    const { answer } = deferredFetch();
    typeToken(slot, "glpat-x");
    const connect = connectButton(slot);

    connect.click();
    mockedApiGet.mockResolvedValueOnce({ forges: [], kinds: KINDS, oauth: {} });
    await renderForgesPanel();

    expect(connect.isConnected).toBe(true);
    expect(connect.disabled).toBe(true);
    answer(refused());
  });

  function connectedPanel(
    id: string,
    kind: string,
    host: string,
  ): { land: (repos: unknown) => void } {
    let land!: (v: unknown) => void;
    const held = new Promise((r) => {
      land = r;
    });
    mockedApiGet.mockImplementation(((url: string, decode: (v: unknown) => unknown) => {
      if (url === "/api/forges") {
        return Promise.resolve({
          forges: [{ id, kind, host, username: "bot", account: "acct-1", status: "connected" }],
          kinds: KINDS,
          oauth: { github: true },
        });
      }
      if (url === "/api/git/repos") {
        return Promise.resolve({ repos: [] });
      }
      if (url === `/api/forges/${encodeURIComponent(id)}/repos`) {
        return held.then(decode);
      }
      return Promise.resolve(null);
    }) as typeof apiGetTyped);
    return { land };
  }

  function repoPage(owner: string, name: string): unknown {
    const none = { support: "unknown", source: "unknown", detail: "" };
    return {
      account: "acct-1",
      repos: [
        {
          repo_id: `id:${owner}/${name}`,
          owner,
          name,
          full_name: `${owner}/${name}`,
          clone_url: `https://example.com/${owner}/${name}.git`,
          affordances: {
            has_issues: none,
            can_push: none,
            merge_train: none,
            default_branch: "",
            merge_strategies: [],
          },
        },
      ],
    };
  }

  function accountRow(id: string): HTMLElement | null {
    return panel().querySelector<HTMLElement>(`.forge-account-row[data-id='${id}']`);
  }

  it("closes the pane on a token connect and shows the account's repositories loading until they land", async () => {
    const slot = await openPane("gitlab");
    const add = panel().querySelector<HTMLButtonElement>(
      ".forge-kind-section[data-kind='gitlab'] [data-forge-add]",
    )!;
    const { answer } = deferredFetch();
    typeToken(slot, "glpat-x");
    connectButton(slot).click();
    // The id is the server's, unlike any kind:host the client could build.
    const { land } = connectedPanel("minted-gitlab", "gitlab", "gitlab.com");
    answer(json({ forge_id: "minted-gitlab" }));

    const pending = await vi.waitFor(() => {
      const p = accountRow("minted-gitlab")?.querySelector<HTMLElement>(
        ".forge-account-repos[data-pending] .forge-account-repos-pending",
      );
      expect(p).toBeTruthy();
      return p!;
    });
    expect(slot.childElementCount).toBe(0);
    expect(add.getAttribute("aria-expanded")).toBe("false");
    expect(pending.getAttribute("role")).toBe("status");
    expect(pending.textContent).toBe("Loading repositories…");

    land(repoPage("bot", "tool"));
    await vi.waitFor(() =>
      expect(
        accountRow("minted-gitlab")?.querySelector(".forge-account-repo-name")?.textContent,
      ).toBe("bot/tool"),
    );
    const row = accountRow("minted-gitlab")!;
    expect(row.querySelector("[data-pending]")).toBeNull();
    expect(row.querySelector(".forge-account-repos-summary")?.getAttribute("aria-expanded")).toBe(
      "true",
    );
    await new Promise((r) => setTimeout(r, 0));
  });

  it("closes the pane once a device sign-in connects", async () => {
    vi.useFakeTimers();
    try {
      const slot = await openPane("github", { github: true });
      const add = panel().querySelector<HTMLButtonElement>(
        ".forge-kind-section[data-kind='github'] [data-forge-add]",
      )!;
      vi.stubGlobal(
        "fetch",
        vi.fn<typeof fetch>((url) =>
          Promise.resolve(
            String(url).endsWith("/start")
              ? json({
                  user_code: "WXYZ-1234",
                  verification_uri: "https://github.com/login/device",
                  grant_id: "0123456789abcdef0123456789abcdef",
                  interval: 5,
                  expires_in: 900,
                })
              : json({ status: "complete", forge_id: "minted-github" }),
          ),
        ),
      );
      const { land } = connectedPanel("minted-github", "github", "github.com");

      slot.querySelector<HTMLButtonElement>("[data-forge-device-start]")!.click();
      await vi.advanceTimersByTimeAsync(0);
      expect(slot.querySelector(".forge-device-code")?.textContent).toBe("WXYZ-1234");
      await vi.advanceTimersByTimeAsync(5000);

      expect(slot.childElementCount).toBe(0);
      expect(add.getAttribute("aria-expanded")).toBe("false");
      expect(
        accountRow("minted-github")?.querySelector(".forge-account-repos[data-pending]"),
      ).not.toBeNull();
      land(repoPage("bot", "tool"));
      await vi.advanceTimersByTimeAsync(0);
    } finally {
      vi.useRealTimers();
    }
  });

  describe("Another server", () => {
    function queuedFetch(): {
      spy: ReturnType<typeof vi.fn<typeof fetch>>;
      answer: (call: number, r: Response) => void;
    } {
      // apiAction calls fetch only after an await, so a case may answer a call before it is made.
      const answers: PromiseWithResolvers<Response>[] = [];
      const nth = (call: number) => (answers[call] ??= Promise.withResolvers<Response>());
      let made = 0;
      const spy = vi.fn<typeof fetch>(() => nth(made++).promise);
      vi.stubGlobal("fetch", spy);
      return { spy, answer: (call, r) => nth(call).resolve(r) };
    }

    function bodyOf(spy: ReturnType<typeof vi.fn<typeof fetch>>, call: number): unknown {
      return JSON.parse(spy.mock.calls[call]![1]!.body as string);
    }

    function setOptions(slot: HTMLElement, set: { proxy?: string; plaintext?: boolean }): void {
      const options = slot.querySelector<HTMLDetailsElement>("details.forge-options")!;
      options.open = true;
      options.querySelector<HTMLInputElement>("[name='private_addresses']")!.checked = true;
      if (set.proxy !== undefined) {
        options.querySelector<HTMLInputElement>("[name='proxy']")!.value = set.proxy;
      }
      if (set.plaintext === true) {
        options.querySelector<HTMLInputElement>("[name='plaintext_http']")!.checked = true;
      }
    }

    function statusText(slot: HTMLElement): string {
      return slot.querySelector("form[data-forge-token] output.rf-error")?.textContent ?? "";
    }

    function noteText(slot: HTMLElement): string {
      return slot.querySelector("form[data-forge-token] + .forge-card-status")?.textContent ?? "";
    }

    it("continues a detect answering gitea as that kind's token connect with the same token and options", async () => {
      const slot = await openPane("other");
      setHost(slot, "git.example.com:3000");
      setOptions(slot, { proxy: "http://proxy.example.com:3128" });
      typeToken(slot, "tok-1");
      const { spy, answer } = queuedFetch();

      connectButton(slot).click();
      answer(0, json({ kind: "gitea" }));
      await vi.waitFor(() => expect(spy).toHaveBeenCalledTimes(2));
      answer(1, refused());

      expect(spy.mock.calls[0]![0]).toBe(`${location.origin}/api/forges/detect`);
      expect(bodyOf(spy, 0)).toEqual({
        token: "tok-1",
        web_base_url: "https://git.example.com:3000",
        proxy: "http://proxy.example.com:3128",
        private_addresses: true,
      });
      expect(spy.mock.calls[1]![0]).toBe(`${location.origin}/api/forges/login`);
      expect(bodyOf(spy, 1)).toEqual({
        kind: "gitea",
        host: "git.example.com:3000",
        token: "tok-1",
        proxy: "http://proxy.example.com:3128",
        private_addresses: true,
      });
    });

    it("detects over plain HTTP when the plaintext opt-in is set", async () => {
      const slot = await openPane("other");
      setHost(slot, "127.0.0.1:3000");
      setOptions(slot, { plaintext: true });
      typeToken(slot, "tok-1");
      const { spy, answer } = queuedFetch();

      connectButton(slot).click();
      answer(0, json({ error: "refused", code: "reconnect_required" }, 401));

      await vi.waitFor(() => expect(spy).toHaveBeenCalledOnce());
      expect(bodyOf(spy, 0)).toEqual({
        token: "tok-1",
        web_base_url: "http://127.0.0.1:3000",
        plaintext_http: true,
        private_addresses: true,
      });
    });

    it("says no supported forge answered on a family_undetected 422, sends no token connect and keeps the form filled", async () => {
      useSteppableClock();
      const slot = await openPane("other");
      setHost(slot, "git.example.com");
      typeToken(slot, "tok-1");
      const { spy, answer } = queuedFetch();
      const connect = connectButton(slot);

      connect.click();
      answer(
        0,
        json(
          {
            error: "forgeapi: no supported family answered",
            code: "family_undetected",
            kind: "not_found",
          },
          422,
        ),
      );

      await vi.waitFor(() =>
        expect(statusText(slot)).toContain("git.example.com did not answer as a supported forge"),
      );
      const serverField = slot.querySelector<HTMLInputElement>("[data-forge-host]")!;
      const tokenField = slot.querySelector<HTMLInputElement>(
        "form[data-forge-token] input[type='password']",
      )!;
      const errorId = slot.querySelector("form[data-forge-token] output.rf-error")!.id;
      expect(serverField.getAttribute("aria-invalid"), "an address refusal marks Server").toBe(
        "true",
      );
      expect(serverField.getAttribute("aria-describedby")?.split(" ")).toContain(errorId);
      expect(tokenField.hasAttribute("aria-invalid"), "and not Token").toBe(false);
      await waitForOnClock(() => expect(connect.disabled).toBe(false), 3000);
      await vi.runAllTimersAsync();
      expect(spy).toHaveBeenCalledOnce();
      expect(slot.querySelector<HTMLInputElement>("[data-forge-host]")!.value).toBe(
        "git.example.com",
      );
      expect(
        slot.querySelector<HTMLInputElement>("form[data-forge-token] input[type='password']")!
          .value,
      ).toBe("tok-1");
    });

    it("shows another detect refusal in the server's own words", async () => {
      const slot = await openPane("other");
      setHost(slot, "git.example.com");
      typeToken(slot, "tok-1");
      const { spy, answer } = queuedFetch();

      connectButton(slot).click();
      answer(0, json({ error: "the token was refused", code: "reconnect_required" }, 401));

      await vi.waitFor(() => expect(statusText(slot)).toBe("the token was refused"));
      expect(spy).toHaveBeenCalledOnce();
      expect(
        slot
          .querySelector("form[data-forge-token] input[type='password']")!
          .getAttribute("aria-invalid"),
        "a token refusal marks Token",
      ).toBe("true");
      expect(slot.querySelector("[data-forge-host]")!.hasAttribute("aria-invalid")).toBe(false);
    });

    it("keeps Connect busy from the press until the token connect lands, across both calls", async () => {
      useSteppableClock();
      const slot = await openPane("other");
      setHost(slot, "git.example.com");
      typeToken(slot, "tok-1");
      const { spy, answer } = queuedFetch();
      const connect = connectButton(slot);

      connect.click();
      expect(connect.disabled).toBe(true);
      expect(connect.getAttribute("aria-busy")).toBe("true");

      answer(0, json({ kind: "github" }));
      await vi.waitFor(() => expect(spy).toHaveBeenCalledTimes(2));
      expect(connect.disabled).toBe(true);
      expect(connect.getAttribute("aria-busy")).toBe("true");
      expect(noteText(slot)).toBe("GitHub found. Connecting…");

      answer(1, json({ error: "the token was refused", kind: "unauthorized" }, 401));
      await vi.waitFor(() => expect(statusText(slot)).toBe("the token was refused"));
      await waitForOnClock(() => expect(connect.disabled).toBe(false), 3000);
      expect(connect.hasAttribute("aria-busy")).toBe(false);
      expect(noteText(slot), "the refusal replaces the progress note").toBe("");
    });

    it("holds Connect disabled for an empty address, names it on the row, and sends nothing", async () => {
      const slot = await openPane("other");
      typeToken(slot, "tok-1");
      const { spy } = queuedFetch();
      const host = slot.querySelector<HTMLInputElement>("[data-forge-host]")!;

      connectButton(slot).click();

      expect(connectButton(slot).disabled).toBe(true);
      expect(statusText(slot)).toBe("Enter the server's host.");
      expect(host.getAttribute("aria-invalid")).toBe("true");
      expect(spy).not.toHaveBeenCalled();

      setHost(slot, "git.example.com");
      expect(connectButton(slot).disabled).toBe(false);
      expect(statusText(slot)).toBe("");
      expect(host.hasAttribute("aria-invalid")).toBe(false);
    });

    it("holds Connect disabled while the token is empty", async () => {
      const slot = await openPane("other");
      setHost(slot, "git.example.com");
      expect(connectButton(slot).disabled).toBe(true);
    });

    it("names each family's minimum token scopes", async () => {
      const slot = await openPane("other");
      const scopes = slot.querySelector(".forge-scopes")?.textContent ?? "";
      expect(scopes).toContain("repo, read:org, workflow");
      expect(scopes).toContain("api");
      expect(scopes).toContain("write:repository, write:issue, read:user");
    });

    it("closes the pane on a connect and lands the account, expanded, in its kind's section", async () => {
      const slot = await openPane("other");
      setHost(slot, "git.example.com");
      typeToken(slot, "tok-1");
      const { spy, answer } = queuedFetch();

      connectButton(slot).click();
      answer(0, json({ kind: "gitlab" }));
      await vi.waitFor(() => expect(spy).toHaveBeenCalledTimes(2));
      mockedApiGet.mockResolvedValueOnce({
        forges: [
          {
            id: "minted-gitlab",
            kind: "gitlab",
            host: "git.example.com",
            username: "bot",
            account: "acct-1",
            status: "connected",
          },
        ],
        kinds: KINDS,
        oauth: {},
      });
      answer(1, json({ forge_id: "minted-gitlab" }));

      const row = await vi.waitFor(() => {
        const r = panel().querySelector<HTMLElement>(
          ".forge-kind-section[data-kind='gitlab'] .forge-account-row[data-id='minted-gitlab']",
        );
        expect(r).not.toBeNull();
        return r!;
      });
      expect(spy.mock.calls[1]![0]).toBe(`${location.origin}/api/forges/login`);
      expect(row.querySelector(".forge-account-repos-summary")?.getAttribute("aria-expanded")).toBe(
        "true",
      );
      expect(slot.childElementCount).toBe(0);
      // Lets the repaint's repository read settle inside this case.
      await new Promise((r) => setTimeout(r, 0));
    });
  });
});
