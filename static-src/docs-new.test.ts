import { describe, it, expect, vi, beforeAll, beforeEach, afterEach, afterAll } from "vitest";
import { http, HttpResponse } from "msw";
import { setupWorker } from "msw/browser";

import { mountNewDocButton } from "./docs-new.js";
import { resetActionFramework } from "./actions/__test-helpers__/action-test-setup.js";
import { _resetForTest } from "./build-check.js";
import { _resetForTest as resetPageReload, _setReloadForTest } from "./page-reload.js";
import { connectTo, nextTask } from "./__test-helpers__/build-skew.js";

const CREATE = "/api/workspace/kiro-docs/new";

interface Sent {
  readonly path: string;
  readonly method: string;
  readonly key: string | null;
  readonly body: unknown;
}

const worker = setupWorker();
let sent: Sent[] = [];

async function record(request: Request): Promise<void> {
  sent.push({
    path: new URL(request.url).pathname,
    method: request.method,
    key: request.headers.get("Idempotency-Key"),
    body: await request.json(),
  });
}

beforeAll(async () => {
  await worker.start({ quiet: true });
});

afterAll(async () => {
  const kept: unknown[] = [];
  kept.push(worker.stop());
  await Promise.all(kept);
});

let header: HTMLElement;
let onCreated: ReturnType<typeof vi.fn<(path: string) => void>>;
let startSpec: ReturnType<typeof vi.fn<(prompt: string, shown: string) => void>>;
let sync: ReturnType<typeof mountNewDocButton>;

beforeEach(() => {
  resetActionFramework();
  sent = [];
  // Any other API request is recorded too, so a drifted URL or method fails an assertion.
  worker.use(
    http.all("/api/*", async ({ request }) => {
      await record(request);
      return HttpResponse.json({ error: "unexpected request" }, { status: 500 });
    }),
  );
  header = document.createElement("header");
  document.body.append(header);
  onCreated = vi.fn<(path: string) => void>();
  startSpec = vi.fn<(prompt: string, shown: string) => void>();
  sync = mountNewDocButton(header, onCreated, startSpec);
});

afterEach(() => {
  worker.resetHandlers();
  sync("memories");
  header.remove();
  for (const p of document.querySelectorAll(".docs-new-popover")) {
    p.remove();
  }
});

function button(): HTMLButtonElement | null {
  return header.querySelector<HTMLButtonElement>(".docs-new-btn");
}

function openForm(tab: Parameters<typeof sync>[0]): HTMLFormElement {
  sync(tab);
  button()?.click();
  const form = document.querySelector<HTMLFormElement>(".docs-new-popover form");
  if (form === null) {
    throw new Error(`no form opened on ${tab}`);
  }
  return form;
}

function labelled(
  form: HTMLFormElement,
  label: string,
): HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement {
  for (const l of form.querySelectorAll("label")) {
    if (l.firstChild?.textContent === label) {
      const c = l.querySelector<HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement>(
        "input, select, textarea",
      );
      if (c !== null) {
        return c;
      }
    }
  }
  throw new Error(`no field labelled ${label}`);
}

function labels(form: HTMLFormElement): string[] {
  return [...form.querySelectorAll("label")].map((l) => l.firstChild?.textContent ?? "");
}

function actionLabel(form: HTMLFormElement): HTMLLabelElement | undefined {
  return [...form.querySelectorAll("label")].find((l) => l.firstChild?.textContent === "Action");
}

function setValue(c: HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement, v: string): void {
  c.value = v;
  c.dispatchEvent(
    new Event(c instanceof HTMLSelectElement ? "change" : "input", { bubbles: true }),
  );
}

function submit(form: HTMLFormElement): void {
  form.requestSubmit(form.querySelector<HTMLButtonElement>("button[type=submit]"));
}

function settled(): Promise<void> {
  return new Promise((r) => setTimeout(r, 0));
}

function answer(status: number, body: Readonly<Record<string, string>>): void {
  worker.use(
    http.post(CREATE, async ({ request }) => {
      await record(request);
      return HttpResponse.json(body, { status });
    }),
  );
}

function posted(): Sent {
  expect(sent).toHaveLength(1);
  const [one] = sent;
  if (one === undefined) {
    throw new Error("no request was sent");
  }
  return one;
}

describe("the New button", () => {
  it("is present on each tab with a create flow and named for it", () => {
    for (const [tab, name] of [
      ["steering", "New steering doc"],
      ["skills", "New skill"],
      ["prompts", "New prompt"],
      ["agents", "New agent"],
      ["specs", "New spec"],
      ["hooks", "New hook"],
    ] as const) {
      sync(tab);
      expect(button()?.getAttribute("aria-label"), tab).toBe(name);
    }
  });

  it("is a filled pill like every other page-toolbar action, and leaves the header empty when absent", () => {
    sync("steering");
    expect(button()?.classList.contains("action-pill")).toBe(true);
    expect(button()?.classList.contains("icon-btn")).toBe(false);
    sync("memories");
    expect(header.childElementCount).toBe(0);
  });

  it("is absent on Workflows, Memories and Powers", () => {
    for (const tab of ["workflows", "memories", "powers"] as const) {
      sync("steering");
      sync(tab);
      expect(button(), tab).toBeNull();
    }
  });

  it("says how to use a saved prompt on the line under the header on Prompts, and nowhere else", () => {
    sync("prompts");
    const hint = document.querySelector(".docs-new-hint");
    expect(hint?.textContent).toContain("Type / in a chat and pick the prompt");
    expect(hint?.textContent).toContain("$ARGUMENTS");
    expect(header.nextElementSibling).toBe(hint);
    expect(header.lastElementChild).toBe(button());
    sync("skills");
    expect(document.querySelector(".docs-new-hint")).toBeNull();
    expect(button()).not.toBeNull();
    sync("prompts");
    sync("memories");
    expect(header.childElementCount).toBe(0);
    expect(document.querySelector(".docs-new-hint")).toBeNull();
  });

  it("closes an open form when the tab changes", () => {
    openForm("steering");
    sync("skills");
    expect(document.querySelector(".docs-new-popover")).toBeNull();
  });

  it("keeps announcing itself as a dialog trigger after the form closes", () => {
    openForm("steering");
    sync("skills");
    expect(button()?.getAttribute("aria-haspopup")).toBe("dialog");
    expect(button()?.getAttribute("aria-expanded")).toBe("false");
  });
});

describe("a file kind's form", () => {
  it("posts the steering name and type, then hands on the created path", async () => {
    answer(201, { path: "workspace/.kiro/steering/a.md" });
    const form = openForm("steering");
    setValue(labelled(form, "Type"), "manual");
    setValue(labelled(form, "Name"), "a");
    submit(form);
    await vi.waitFor(() => {
      expect(onCreated).toHaveBeenCalled();
    });
    const req = posted();
    expect(req.path).toBe(CREATE);
    expect(req.method).toBe("POST");
    expect(req.key).toMatch(/.+/);
    expect(req.body).toEqual({ category: "steering", name: "a", inclusion: "manual" });
    expect(onCreated).toHaveBeenCalledWith("workspace/.kiro/steering/a.md");
    expect(document.querySelector(".docs-new-popover")).toBeNull();
  });

  it("shows the server's refusal in the form and keeps it open", async () => {
    answer(409, { error: "Prompt 'p' already exists." });
    const form = openForm("prompts");
    setValue(labelled(form, "Name"), "p");
    submit(form);
    await vi.waitFor(() => {
      expect(form.querySelector(".docs-new-error")?.textContent).toBe("Prompt 'p' already exists.");
    });
    expect(onCreated).not.toHaveBeenCalled();
    expect(form.isConnected).toBe(true);
  });

  it("disables its submit while a create is in flight", async () => {
    let finish: () => void = () => undefined;
    const held = new Promise<void>((r) => (finish = r));
    worker.use(
      http.post(CREATE, async ({ request }) => {
        await record(request);
        await held;
        return HttpResponse.json({ error: "no" }, { status: 400 });
      }),
    );
    const form = openForm("agents");
    setValue(labelled(form, "Name"), "x");
    submit(form);
    await vi.waitFor(() => {
      expect(sent).toHaveLength(1);
    });
    submit(form);
    await settled();
    expect(sent).toHaveLength(1);
    finish();
    await vi.waitFor(() => {
      expect(form.querySelector<HTMLButtonElement>("button[type=submit]")?.disabled).toBe(false);
    });
  });

  it("leaves file-name length to the server, which counts the bytes of the name it writes", async () => {
    answer(400, { error: "That name makes a 256-byte file name; the limit is 255 bytes." });
    const form = openForm("steering");
    const name = labelled(form, "Name") as HTMLInputElement;
    expect(name.maxLength).toBe(-1);
    expect((labelled(openForm("agents"), "Name") as HTMLInputElement).maxLength).toBe(-1);
    expect((labelled(openForm("hooks"), "Title") as HTMLInputElement).maxLength).toBe(-1);
    const again = openForm("steering");
    setValue(labelled(again, "Name"), "s".repeat(253));
    submit(again);
    await vi.waitFor(() => {
      expect(again.querySelector(".docs-new-error")?.textContent).toBe(
        "That name makes a 256-byte file name; the limit is 255 bytes.",
      );
    });
    expect(posted().body).toMatchObject({ name: "s".repeat(253) });
  });

  it("asks a skill for the name and description Kiro requires", async () => {
    answer(201, { path: "p" });
    const form = openForm("skills");
    setValue(labelled(form, "Name"), "pr-review");
    setValue(labelled(form, "Description"), "Review PRs.");
    submit(form);
    await vi.waitFor(() => {
      expect(onCreated).toHaveBeenCalledWith("p");
    });
    expect(posted().body).toEqual({
      category: "skill",
      name: "pr-review",
      description: "Review PRs.",
    });
  });
});

describe("the hook form", () => {
  it("shows the matcher only for tool and file triggers, with its own wording", () => {
    const form = openForm("hooks");
    expect(labels(form)).toContain("File path pattern");
    setValue(labelled(form, "Trigger"), "PreToolUse");
    expect(labels(form)).toContain("Tool name pattern");
    setValue(labelled(form, "Trigger"), "Stop");
    expect(labels(form).some((l) => l.endsWith("pattern"))).toBe(false);
  });

  it("shows the timeout only for Run Command", () => {
    const form = openForm("hooks");
    expect(labels(form)).toContain("Timeout (seconds)");
    expect(labels(form)).toContain("Command to execute");
    setValue(labelled(form, "Action"), "agent");
    expect(labels(form)).not.toContain("Timeout (seconds)");
    expect(labels(form)).toContain("Instructions for Kiro agent");
  });

  it("keeps Create Hook disabled until the hook has a title", () => {
    const form = openForm("hooks");
    const create = form.querySelector<HTMLButtonElement>("button[type=submit]");
    expect(create?.disabled).toBe(true);
    setValue(labelled(form, "Title"), "Lint");
    expect(create?.disabled).toBe(false);
  });

  it("leaves the matcher to the server and shows its refusal", async () => {
    answer(400, { error: "Matcher must be a valid regular expression." });
    const form = openForm("hooks");
    setValue(labelled(form, "Title"), "Lint");
    setValue(labelled(form, "File path pattern"), "(");
    setValue(labelled(form, "Command to execute"), "npm run lint");
    submit(form);
    await vi.waitFor(() => {
      expect(form.querySelector(".docs-new-error")?.textContent).toBe(
        "Matcher must be a valid regular expression.",
      );
    });
    expect(posted().body).toMatchObject({ matcher: "(" });
  });

  it("posts the IDE's fields, dropping a matcher and timeout the choice does not use", async () => {
    answer(201, { path: "p" });
    const form = openForm("hooks");
    setValue(labelled(form, "Title"), "Greet");
    setValue(labelled(form, "Timeout (seconds)"), "9");
    setValue(labelled(form, "Trigger"), "SessionStart");
    setValue(labelled(form, "Action"), "agent");
    setValue(labelled(form, "Instructions for Kiro agent"), "Say hello");
    submit(form);
    await vi.waitFor(() => {
      expect(onCreated).toHaveBeenCalled();
    });
    expect(posted().body).toEqual({
      category: "hook",
      name: "Greet",
      description: "",
      trigger: "SessionStart",
      action: "agent",
      content: "Say hello",
    });
  });

  it("posts a command hook's matcher and timeout", async () => {
    answer(201, { path: "p" });
    const form = openForm("hooks");
    setValue(labelled(form, "Title"), "Lint");
    setValue(labelled(form, "File path pattern"), "\\.ts$");
    setValue(labelled(form, "Command to execute"), "npm run lint");
    setValue(labelled(form, "Timeout (seconds)"), "30");
    submit(form);
    await vi.waitFor(() => {
      expect(onCreated).toHaveBeenCalled();
    });
    expect(posted().body).toEqual(
      expect.objectContaining({
        trigger: "PostFileSave",
        matcher: "\\.ts$",
        action: "command",
        timeout: 30,
      }),
    );
  });
});

describe("the Permission Request trigger", () => {
  it("sits between Pre and Post Tool Use, matches tool names and runs only a command, shown as text", () => {
    const form = openForm("hooks");
    const tools = [
      ...labelled(form, "Trigger").querySelectorAll('optgroup[label="Tool Hooks"] option'),
    ];
    expect(tools.map((o) => o.textContent)).toEqual([
      "Pre Tool Use",
      "Permission Request",
      "Post Tool Use",
    ]);

    setValue(labelled(form, "Action"), "agent");
    setValue(labelled(form, "Trigger"), "PermissionRequest");
    expect(labels(form)).toContain("Tool name pattern");
    const action = actionLabel(form);
    expect(action?.querySelector("select")?.hidden).toBe(true);
    const text = action?.querySelector<HTMLElement>("span.tool-form-input");
    expect(text?.hidden).toBe(false);
    expect(text?.textContent).toBe("Run Command");
    expect(labels(form)).toContain("Command to execute");
    expect(action?.querySelector(".tool-form-hint")?.textContent).toContain(
      '"behavior":"allow"|"deny"',
    );

    setValue(labelled(form, "Trigger"), "Stop");
    expect(action?.querySelector("select")?.hidden).toBe(false);
    expect(text?.hidden).toBe(true);
  });

  it("names each tool trigger's answers in its command hint", () => {
    const form = openForm("hooks");
    const hint = (): string =>
      actionLabel(form)?.querySelector(".tool-form-hint")?.textContent ?? "";
    setValue(labelled(form, "Trigger"), "PreToolUse");
    expect(hint()).toContain('"permissionDecision":"allow"|"ask"|"deny"');
    setValue(labelled(form, "Trigger"), "PostToolUse");
    expect(hint()).toContain('{"decision":"block","reason":"…"}');
    expect(hint()).toContain('"additionalContext":"…"');
    expect(hint()).toContain("exit 2 to send stderr");
    expect(hint()).toContain('"systemMessage"');
    setValue(labelled(form, "Trigger"), "Stop");
    expect(hint()).toBe(
      "Executes a shell command. The hook event payload is provided as JSON on stdin.",
    );
  });

  it("posts a command hook whatever the hidden select last held", async () => {
    answer(201, { path: "p" });
    const form = openForm("hooks");
    setValue(labelled(form, "Title"), "Gate");
    setValue(labelled(form, "Action"), "agent");
    setValue(labelled(form, "Trigger"), "PermissionRequest");
    setValue(labelled(form, "Tool name pattern"), "execute_bash");
    setValue(labelled(form, "Command to execute"), "./gate.sh");
    submit(form);
    await vi.waitFor(() => {
      expect(onCreated).toHaveBeenCalled();
    });
    expect(posted().body).toEqual(
      expect.objectContaining({
        trigger: "PermissionRequest",
        matcher: "execute_bash",
        action: "command",
      }),
    );
  });
});

describe("the Run in the background option", () => {
  const background = (form: HTMLFormElement): HTMLInputElement | null =>
    form.querySelector<HTMLInputElement>(".docs-new-check input[type=checkbox]");
  const timeoutHint = (form: HTMLFormElement): string =>
    labelled(form, "Timeout (seconds)").parentElement?.querySelector(".tool-form-hint")
      ?.textContent ?? "";

  it("shows only on a Post Tool Use hook that runs a command", () => {
    const form = openForm("hooks");
    expect(background(form)).toBeNull();
    setValue(labelled(form, "Trigger"), "PreToolUse");
    expect(background(form)).toBeNull();
    setValue(labelled(form, "Trigger"), "PostToolUse");
    expect(background(form)?.closest("label")?.textContent).toBe("Run in the background");
    setValue(labelled(form, "Action"), "agent");
    expect(background(form)).toBeNull();
  });

  it("says a background command has no time limit by default, and posts async", async () => {
    answer(201, { path: "p" });
    const form = openForm("hooks");
    setValue(labelled(form, "Title"), "Notes");
    setValue(labelled(form, "Trigger"), "PostToolUse");
    setValue(labelled(form, "Command to execute"), "./notes.sh");
    expect(timeoutHint(form)).toContain("Default is 60s.");
    const box = background(form);
    box?.click();
    expect(timeoutHint(form)).toContain("no time limit unless you set one");
    expect(timeoutHint(form)).not.toContain("60s");
    submit(form);
    await vi.waitFor(() => {
      expect(onCreated).toHaveBeenCalled();
    });
    expect(posted().body).toEqual(
      expect.objectContaining({ trigger: "PostToolUse", action: "command", async: true }),
    );
  });

  it("sends no async once the hook can no longer run in the background", async () => {
    answer(201, { path: "p" });
    const form = openForm("hooks");
    setValue(labelled(form, "Title"), "Notes");
    setValue(labelled(form, "Trigger"), "PostToolUse");
    background(form)?.click();
    setValue(labelled(form, "Trigger"), "PreToolUse");
    setValue(labelled(form, "Command to execute"), "./gate.sh");
    submit(form);
    await vi.waitFor(() => {
      expect(onCreated).toHaveBeenCalled();
    });
    expect(posted().body).not.toHaveProperty("async");
  });

  it("names only the answers a background command can give", () => {
    const form = openForm("hooks");
    const hint = (): string =>
      actionLabel(form)?.querySelector(".tool-form-hint")?.textContent ?? "";
    setValue(labelled(form, "Trigger"), "PostToolUse");
    background(form)?.click();
    expect(hint()).toContain('"additionalContext":"…"');
    expect(hint()).toContain('"systemMessage"');
    expect(hint()).not.toContain('"decision":"block"');
    expect(hint()).not.toContain("shows on the hook card");
    background(form)?.click();
    expect(hint()).toContain('{"decision":"block","reason":"…"}');
    expect(hint()).toContain("shows on the hook card");
  });
});

describe("the Subagent Stop trigger", () => {
  it("follows Agent Stop, matches agent names and runs only a command", async () => {
    answer(201, { path: "p" });
    const form = openForm("hooks");
    const lifecycle = [
      ...labelled(form, "Trigger").querySelectorAll(
        'optgroup[label="Prompt & Lifecycle Hooks"] option',
      ),
    ];
    expect(lifecycle.map((o) => o.textContent)).toEqual([
      "Prompt Submit",
      "Session Start",
      "Agent Stop",
      "Subagent Stop",
    ]);
    setValue(labelled(form, "Title"), "Review helper");
    setValue(labelled(form, "Action"), "agent");
    setValue(labelled(form, "Trigger"), "SubagentStop");
    expect(labels(form)).toContain("Agent name pattern");
    setValue(labelled(form, "Agent name pattern"), "*");
    setValue(labelled(form, "Command to execute"), "./check.sh");
    submit(form);
    await vi.waitFor(() => {
      expect(onCreated).toHaveBeenCalled();
    });
    expect(posted().body).toEqual(
      expect.objectContaining({ trigger: "SubagentStop", matcher: "*", action: "command" }),
    );
  });
});

describe("the spec form", () => {
  it("starts kiro-cli's spec chat with the description as the shown message", () => {
    const form = openForm("specs");
    setValue(labelled(form, "Name"), "user-auth");
    setValue(labelled(form, "Description"), "Sign in with passkeys");
    submit(form);
    expect(startSpec).toHaveBeenCalledWith(
      'Start a new spec called "user-auth". Create the .kiro/specs/user-auth/ directory and draft the initial requirements document.\n\n' +
        "The user described what this spec should cover \u2014 treat this as the ground truth for the requirements:\nSign in with passkeys",
      "Sign in with passkeys",
    );
    expect(sent).toHaveLength(0);
    expect(document.querySelector(".docs-new-popover")).toBeNull();
  });

  it("refuses a name outside Kiro's spec-name rule", async () => {
    const form = openForm("specs");
    setValue(labelled(form, "Name"), "user auth");
    setValue(labelled(form, "Description"), "x");
    submit(form);
    await settled();
    expect(form.querySelector(".docs-new-error")?.textContent).toBe(
      "Name can only contain letters, numbers, hyphens, and underscores.",
    );
    expect(startSpec).not.toHaveBeenCalled();
  });

  it("refuses a blank description as kiro-cli does", async () => {
    const form = openForm("specs");
    setValue(labelled(form, "Name"), "ok");
    setValue(labelled(form, "Description"), "   ");
    form.querySelector<HTMLTextAreaElement>("textarea")?.removeAttribute("required");
    submit(form);
    await settled();
    expect(form.querySelector(".docs-new-error")?.textContent).toBe(
      "Describe the spec in words first.",
    );
  });
});

describe("an open form on a page of another build", () => {
  let reloads = 0;
  let visibility: DocumentVisibilityState = "visible";
  let stack: HTMLElement;

  beforeEach(() => {
    reloads = 0;
    visibility = "visible";
    vi.spyOn(document, "visibilityState", "get").mockImplementation(() => visibility);
    stack =
      document.getElementById("banner-stack") ??
      document.body.appendChild(
        Object.assign(document.createElement("div"), { id: "banner-stack" }),
      );
    _setReloadForTest(() => {
      reloads++;
    });
  });

  afterEach(() => {
    _resetForTest();
    resetPageReload();
    vi.restoreAllMocks();
  });

  function hide(): void {
    visibility = "hidden";
    document.dispatchEvent(new Event("visibilitychange"));
  }

  it("holds the hidden reload while it holds typed text, and reloads once it closes", async () => {
    const form = openForm("prompts");
    setValue(labelled(form, "Name"), "review");
    hide();
    connectTo("ffffffffffffffff");
    await nextTask();
    expect(reloads).toBe(0);
    expect(stack.querySelector(".banner-msg")?.textContent).toBe(
      "marotte was updated. Save your changes, then reload.",
    );

    button()?.click();
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });

  it("holds nothing while it is open but empty", async () => {
    openForm("prompts");
    hide();
    connectTo("ffffffffffffffff");
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });
});
