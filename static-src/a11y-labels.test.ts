// Accessibility tests: verify missing labels, focus management, and keyboard nav fixes.
import { describe, it, expect, vi } from "vitest";
import indexHtml from "../static/index.html?raw";

describe("a11y: missing labels", () => {
  it("toast is announced via the shared live region and is self-describing", async () => {
    const { showToast, _resetForTest } = await import("./toast.js");
    const { mountLiveRegions } = await import("./legacy-ui/announce.js");
    const release = mountLiveRegions(document.body);
    const dismiss = showToast("File saved", "success", 5000);
    try {
      const toast = document.querySelector(".uip-toast--success")!;
      expect(toast).not.toBeNull();
      // The toast is keyboard-focusable with a visually-hidden dismiss hint, and its message is
      // announced through the shared polite live region, not an aria-label (double announce).
      expect(toast.getAttribute("tabindex")).toBe("0");
      expect(toast.querySelector(".uip-visually-hidden")?.textContent).toBe("Click to dismiss.");
      expect(toast.querySelector(".uip-toast-msg")?.textContent).toBe("File saved");
      await vi.waitFor(() => {
        expect(document.querySelector('[aria-live="polite"]')?.textContent).toBe("File saved");
      });
    } finally {
      dismiss();
      _resetForTest();
      release();
    }
  });

  it("banner stack container has aria-label and aria-live", async () => {
    vi.resetModules();
    vi.doUnmock("./dom.js");
    vi.doUnmock("./store.js");
    vi.doUnmock("./actions/index.js");
    vi.doUnmock("./api-client.js");
    vi.doUnmock("./signals.js");
    const container = document.createElement("div");
    container.id = "banner-stack";
    document.body.appendChild(container);

    const { ensureBound } = await import("./banner-stack.js");
    ensureBound();

    expect(container.getAttribute("aria-label")).toBe("Notifications");
    expect(container.getAttribute("aria-live")).toBe("polite");
    document.body.removeChild(container);
  });

  it("settings tab bar gets role=tablist and buttons get role=tab", async () => {
    vi.resetModules();
    vi.doUnmock("./dom.js");
    vi.doUnmock("./store.js");
    vi.doUnmock("./actions/index.js");
    vi.doUnmock("./api-client.js");
    vi.doUnmock("./signals.js");
    const bar = document.createElement("div");
    bar.id = "settings-tab-bar";
    const tabs = ["general", "tools", "permissions", "instructions", "integrations"];
    for (const t of tabs) {
      const btn = document.createElement("button");
      btn.setAttribute("data-settings-tab", t);
      bar.appendChild(btn);
    }
    document.body.append(bar);

    const { initSettingsTabs } = await import("./settings-tabs.js");
    initSettingsTabs();

    expect(bar.getAttribute("role")).toBe("tablist");
    expect(bar.getAttribute("aria-label")).toBe("Settings sections");
    const generalBtn = bar.querySelector('[data-settings-tab="general"]')!;
    expect(generalBtn.getAttribute("role")).toBe("tab");
    expect(generalBtn.getAttribute("aria-label")).toBe("General");
    expect(generalBtn.getAttribute("aria-controls")).toBe("settings-panel-general");
    expect(generalBtn.id).toBe("settings-tab-general");
    expect(generalBtn.getAttribute("tabindex")).toBe("0");
    const toolsBtn = bar.querySelector('[data-settings-tab="tools"]')!;
    expect(toolsBtn.getAttribute("tabindex")).toBe("-1");

    document.body.removeChild(bar);
  });
});

describe("a11y: permissions add-row labels (static markup)", () => {
  // Every Permissions-panel add-row control sits inside a <label> with a visible
  // .rf-label, and the submit affordance is a labeled button, not an icon-only pill.
  it("every add-row control has a visible label and a labeled submit button", () => {
    // Parse only the permissions-panel slice: a full-document parse would make the runner
    // fetch the <link rel=stylesheet>.
    const start = indexHtml.indexOf("<!-- Permissions:");
    const end = indexHtml.indexOf("<!-- Instructions:");
    expect(start).toBeGreaterThan(-1);
    expect(end).toBeGreaterThan(start);
    const doc = document.createElement("div");
    doc.innerHTML = indexHtml.slice(start, end);

    const forms = Array.from(doc.querySelectorAll<HTMLFormElement>("form.add-form"));
    expect(forms.map((f) => f.getAttribute("aria-label")).sort()).toEqual([
      "Add a policy rule",
      "Add an additional directory",
      "Add an agent ignore file",
      "Test a policy decision",
    ]);

    for (const form of forms) {
      for (const control of Array.from(form.querySelectorAll("select, input"))) {
        const label = control.closest("label");
        expect(label, `control #${control.id} must be wrapped in a <label>`).not.toBeNull();
        const labelText = label?.querySelector(".rf-label")?.textContent?.trim() ?? "";
        expect(labelText, `control #${control.id} needs visible label text`).not.toBe("");
      }

      const submit = form.querySelector<HTMLButtonElement>("button[type='submit']");
      expect(submit).not.toBeNull();
      expect(submit?.textContent?.trim(), "submit must carry a visible text label").not.toBe("");
    }

    // The ids the permissions-ui.ts controllers bind to.
    for (const id of [
      "native-rule-scope",
      "native-rule-capability",
      "native-rule-effect",
      "native-rule-match",
      "native-rule-exclude",
      "native-rule-add",
      "native-explain-capability",
      "native-explain-resource",
      "native-explain-run",
      "agent-ignore-input",
      "agent-ignore-add",
      "agent-dirs-input",
      "agent-dirs-add",
    ]) {
      expect(doc.querySelector(`[id="${id}"]`), `#${id} must exist`).not.toBeNull();
    }
  });
});

describe("a11y: autocomplete on every autocompletable input (static markup)", () => {
  // Chrome's autocomplete violation names one focused field at a time, so sweep the raw
  // file text (a full parse would fetch the stylesheet).
  it("no autocompletable input is missing an autocomplete attribute", () => {
    const autocompletable = ["text", "password", "url", "email", "search", "number", "tel"];
    const offenders: string[] = [];

    for (const tag of indexHtml.match(/<input\b[^>]*>/g) ?? []) {
      const type = /\stype="([^"]*)"/.exec(tag)?.[1] ?? "text";
      if (!autocompletable.includes(type)) {
        continue;
      }
      if (/\sautocomplete="/.test(tag)) {
        continue;
      }
      offenders.push(`#${/\sid="([^"]*)"/.exec(tag)?.[1] ?? "(no id)"} (type=${type})`);
    }

    expect(
      offenders,
      `these inputs need an autocomplete value: ${offenders.join(", ")}`,
    ).toStrictEqual([]);
  });

  // An OAuth client id is not a login identifier: honouring Chrome's
  // "username" suggestion would file it in the browser's credential store and
  // offer it as an autofill identity elsewhere.
  it("takes autocomplete=off, never username, for the OAuth client id", () => {
    expect(indexHtml).not.toContain('autocomplete="username"');
    const clientId = /<input\b[^>]*id="mcp-remote-oauth-client-id"[^>]*>/.exec(indexHtml)?.[0];
    expect(clientId).toContain('autocomplete="off"');
  });

  it("takes autocomplete=off on the authorization server issuer, inside its label", () => {
    const doc = new DOMParser().parseFromString(indexHtml, "text/html");
    const issuer = doc.getElementById("mcp-remote-oauth-issuer");
    expect(issuer?.getAttribute("autocomplete")).toBe("off");
    expect(issuer?.closest("label")?.textContent).toContain("Authorization server (issuer)");
  });

  // A server's client secret is not the reader's password: the browser must not offer to save it.
  it("takes autocomplete=off on the OAuth client secret, a password field inside its label", () => {
    const doc = new DOMParser().parseFromString(indexHtml, "text/html");
    const secret = doc.getElementById("mcp-remote-oauth-client-secret");
    expect(secret?.getAttribute("type")).toBe("password");
    expect(secret?.getAttribute("autocomplete")).toBe("off");
    expect(secret?.closest("label")?.textContent).toContain("OAuth client secret");
  });
});

describe("a11y: the composer's chat options button (static markup)", () => {
  it("names the button once, for the tooltip and the accessible name, and draws two sliders", () => {
    const host = document.createElement("div");
    host.innerHTML =
      /<button\b[^>]*id="chat-options-btn"[\s\S]*?<\/button>/.exec(indexHtml)?.[0] ?? "";
    const btn = host.querySelector("#chat-options-btn");
    expect(btn?.getAttribute("aria-label")).toBe("Chat options");
    expect(btn?.getAttribute("data-tooltip")).toBe("Chat options");
    expect(btn?.querySelectorAll("svg circle")).toHaveLength(2);
    expect(btn?.querySelectorAll("svg line")).toHaveLength(0);
  });
});

describe("a11y: tool-card aria-expanded on toggle", () => {
  it("tool-disclosure button starts with aria-expanded=false and aria-label", async () => {
    vi.resetModules();
    vi.doMock("./scroll.js", () =>
      import("./__test-helpers__/scroll-mock.js").then((m) => m.scrollMock),
    );
    vi.doMock("./editor-openers.js", () => ({
      openFile: () => {
        /* noop */
      },
      openFileDiff: () => {
        /* noop */
      },
      // navigate.ts imports this name and Browser Mode links ESM for real, so it must exist.
      openFileGitDiff: undefined,
    }));
    const { buildToolCard } = await import("./tool-card.js");
    const el = buildToolCard({
      id: "t1",
      // The chevron is gated on the region having something to reveal.
      output: "src/main.ts:12: foo\n",
      title: "Running: grep",
      kind: "tool_use",
      status: "completed",
      input: { pattern: "foo" },
      live: false,
    });

    const toggle = el.querySelector<HTMLElement>(".tool-disclosure")!;
    expect(toggle).not.toBeNull();
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
    expect(toggle.getAttribute("aria-label")).toBe("Toggle tool details");
  });

  it("tool-disclosure aria-expanded toggles on click", async () => {
    vi.resetModules();
    vi.doMock("./scroll.js", () =>
      import("./__test-helpers__/scroll-mock.js").then((m) => m.scrollMock),
    );
    vi.doMock("./editor-openers.js", () => ({
      openFile: () => {
        /* noop */
      },
      openFileDiff: () => {
        /* noop */
      },
      // navigate.ts imports this name and Browser Mode links ESM for real, so it must exist.
      openFileGitDiff: undefined,
    }));
    const { buildToolCard } = await import("./tool-card.js");
    const el = buildToolCard({
      id: "t2",
      // The chevron is gated on the region having something to reveal.
      output: "src/main.ts:12: foo\n",
      title: "Running: grep",
      kind: "tool_use",
      status: "completed",
      input: { pattern: "bar" },
      live: false,
    });
    document.body.appendChild(el);

    const toggle = el.querySelector<HTMLElement>(".tool-disclosure")!;
    toggle.click();
    expect(toggle.getAttribute("aria-expanded")).toBe("true");

    toggle.click();
    expect(toggle.getAttribute("aria-expanded")).toBe("false");

    document.body.removeChild(el);
  });
});

describe("a11y: confirm dialog focus management", () => {
  it("destructive variant focuses cancel button", async () => {
    const { confirm } = await import("./confirm.js");
    const p = confirm({
      title: "Delete everything?",
      confirmLabel: "Delete",
      variant: "destructive",
    });
    const dialog = document.querySelector(".uip-ask")!;
    expect(dialog).not.toBeNull();
    const cancelBtn = dialog.querySelector<HTMLElement>(".uip-ask-cancel")!;
    expect(document.activeElement).toBe(cancelBtn);
    // Close the dialog to resolve the promise
    cancelBtn.click();
    expect(await p).toBe(false);
  });

  it("normal variant focuses the confirm button", async () => {
    const { confirm } = await import("./confirm.js");
    const p = confirm({ title: "Continue?", confirmLabel: "OK" });
    const dialog = document.querySelector(".uip-ask")!;
    const okBtn = dialog.querySelector<HTMLElement>(".uip-ask-ok")!;
    // The library focuses the primary (confirm) action for non-destructive
    // prompts; destructive prompts focus Cancel instead (see the test above).
    expect(document.activeElement).toBe(okBtn);
    okBtn.click();
    expect(await p).toBe(true);
  });
});

describe("a11y: async-button screen reader announcements", () => {
  it.each([
    ["Action completed", () => Promise.resolve()],
    ["Action failed", () => Promise.reject(new Error("oops"))],
  ])("says %s through the page's polite live region", async (words, fn) => {
    const { withAsyncFeedback } = await import("./async-button.js");
    const { mountLiveRegions, _resetForTest } = await import("./legacy-ui/announce.js");
    const { regionsOf } = await import("./legacy-ui/live-regions.js");
    const release = mountLiveRegions(document.body);
    const btn = document.createElement("button");
    btn.textContent = "Go";
    document.body.append(btn);
    try {
      await withAsyncFeedback(btn, fn);
      await vi.waitFor(() => {
        expect(regionsOf(document.body)?.polite.textContent).toBe(words);
      });
    } finally {
      btn.remove();
      _resetForTest();
      release();
    }
  });

  it("says nothing when the caller's own text says the outcome", async () => {
    vi.useFakeTimers();
    const { withAsyncFeedback } = await import("./async-button.js");
    const { mountLiveRegions, ANNOUNCE_DELAY_MS, _resetForTest } =
      await import("./legacy-ui/announce.js");
    const { regionsOf } = await import("./legacy-ui/live-regions.js");
    const release = mountLiveRegions(document.body);
    const btn = document.createElement("button");
    btn.textContent = "Go";
    document.body.append(btn);
    try {
      await withAsyncFeedback(btn, () => Promise.resolve(), { announce: false });
      await vi.advanceTimersByTimeAsync(ANNOUNCE_DELAY_MS * 2);
      expect(regionsOf(document.body)?.polite.textContent).toBe("");
    } finally {
      btn.remove();
      _resetForTest();
      release();
      vi.useRealTimers();
    }
  });
});

describe("a11y: the agent engine controls", () => {
  it("labels the memory limit and describes both controls by text that exists (static markup)", () => {
    const doc = new DOMParser().parseFromString(indexHtml, "text/html");
    const heap = doc.getElementById("engine-heap-mib");
    expect(heap, "the memory limit row is in the markup").not.toBeNull();
    expect(doc.querySelector('label[for="engine-heap-mib"]')?.textContent).toBe(
      "Agent engine memory limit",
    );
    const agentMemory = doc.getElementById("agent-command-memory-mib");
    expect(doc.querySelector('label[for="agent-command-memory-mib"]')?.textContent).toBe(
      "Agent command memory limit",
    );
    const restart = doc.getElementById("engine-restart");
    expect(restart?.textContent).toBe("Restart now");
    for (const el of [heap, agentMemory, restart]) {
      const ids = el?.getAttribute("aria-describedby")?.split(" ") ?? [];
      expect(ids.length).toBeGreaterThan(0);
      for (const id of ids) {
        expect(doc.getElementById(id), `#${id} describes a control`).not.toBeNull();
      }
    }
  });

  it("describes every engine-wide control by its restart hint in the real markup", async () => {
    const host = document.createElement("div");
    host.innerHTML = new DOMParser().parseFromString(indexHtml, "text/html").body.innerHTML;
    document.body.appendChild(host);
    try {
      const { paintEngineRows } = await import("./engine-status.js");
      paintEngineRows(null);
      const hints = [...host.querySelectorAll(".engine-restart-hint")];
      // One per engine-wide row; a control id the markup lost would leave its row without one.
      expect(hints).toHaveLength(21);
      for (const hint of hints) {
        expect(hint.textContent).toContain("Applies after the agent engine restarts.");
        const control = host.querySelector(`[aria-describedby~="${hint.id}"]`);
        expect(control, `#${hint.id} describes its control`).not.toBeNull();
        expect(hint.closest(".section-option")).toBe(control?.closest(".section-option"));
        // A row with two boxes for one setting, the passage size and overlap, describes both.
        for (const box of hint.closest(".section-option")?.querySelectorAll("input, select") ??
          []) {
          expect(box.getAttribute("aria-describedby")?.split(" "), `#${box.id}`).toContain(hint.id);
        }
      }
    } finally {
      document.body.removeChild(host);
    }
  });
});

describe("a11y: the configuration standing badge", () => {
  it("names what happened and the layer in its own text, since a tooltip on a span is unreachable", async () => {
    const { standingBadge } = await import("./config-standing.js");
    const base = { type: "agent", key: "k", decided_by: "workspace", decided_by_name: "Workspace" };
    expect(standingBadge({ ...base, kind: "displaced", compose: "override" }).textContent).toBe(
      "Replaced by Workspace",
    );
    expect(
      standingBadge({ ...base, kind: "disabled", decided_by: "machine", decided_by_name: "" })
        .textContent,
    ).toBe("Off by machine");
    expect(
      standingBadge({ ...base, kind: "displaced", decided_by: "", decided_by_name: "" })
        .textContent,
    ).toBe("Replaced by another layer");
    expect(standingBadge({ ...base, kind: "undiscovered" }).textContent).toBe("Not in use");
    expect(standingBadge({ ...base, kind: "undiscovered" }).getAttribute("data-tooltip")).toBe(
      "kiro-cli loaded this but does not use it (undiscovered, decided by Workspace).",
    );
  });
});
