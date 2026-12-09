// Settings → Integrations → Remote environments against fake actions: a push never discards typed input, an older
// view never overwrites a newer one, and Open shell retries once, only for a sandbox kiro-cli is starting.

import { beforeEach, describe, expect, it, vi } from "vitest";
import { BUS_SHELL_OPEN, dispatch, onBus } from "./bus.js";
import type * as EnvActions from "./actions/environments.js";
import type * as Confirm from "./confirm.js";
import type * as Section from "./settings-environments.js";
import { _resetForTest as resetHolds, recheckUnsaved, unsavedOwners } from "./unsaved.js";
import type { EnvironmentsView } from "./wire/types.gen.js";

type Outcome =
  | { status: "success"; value: unknown }
  | { status: "error"; error: { message: string; code?: string; status?: number } };

const live = vi.hoisted(() => ({
  opens: [] as { id: string; retry: boolean }[],
  openAnswers: [] as Promise<unknown>[],
  shown: [] as { id: string; label: string; focus: boolean }[],
  getAnswer: null as unknown,
  updates: [] as unknown[],
}));

const handle = (outcome: Promise<unknown>): Promise<unknown> & { outcome: Promise<unknown> } =>
  Object.assign(
    outcome.then((o) =>
      (o as Outcome).status === "success" ? (o as { value: unknown }).value : null,
    ),
    { outcome },
  );

vi.mock("./actions/environments.js", async (importOriginal) => {
  const ok = { dispatch: () => handle(Promise.resolve({ status: "success", value: {} })) };
  return {
    ...(await importOriginal<typeof EnvActions>()),
    loadEnvironments: {
      dispatch: () => handle(Promise.resolve({ status: "success", value: live.getAnswer })),
    },
    openEnvironmentShell: {
      dispatch: (args: { id: string; retry: boolean }) => {
        live.opens.push(args);
        return handle(
          live.openAnswers.shift() ?? Promise.resolve({ status: "success", value: undefined }),
        );
      },
    },
    updateEnvironment: {
      dispatch: (args: unknown) => {
        live.updates.push(args);
        return handle(Promise.resolve({ status: "success", value: {} }));
      },
    },
    createEnvironment: ok,
    deleteEnvironment: ok,
    resumeEnvironment: ok,
    stopEnvironment: ok,
    loadEnvironmentNetwork: ok,
  };
});
vi.mock("./confirm.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Confirm>()),
  confirm: (): Promise<boolean> => Promise.resolve(true),
}));

onBus(BUS_SHELL_OPEN, (shown) => {
  live.shown.push(shown);
});

let section: typeof Section;
let mount: HTMLElement;
let bootSeq = 0;

beforeEach(async () => {
  // Each case loads its own copy of the module; this push cancels any Open an earlier copy still waits on.
  push(unavailable("signedOut", `reset ${String(bootSeq)}`));
  await settle();
  resetHolds();
  live.opens = [];
  live.openAnswers = [];
  live.shown = [];
  live.updates = [];
  live.getAnswer = null;
  document.body.replaceChildren();
  mount = document.createElement("div");
  mount.id = "environments-mount";
  document.body.append(mount);
  bootSeq++;
  section = (await import(
    /* @vite-ignore */ `./settings-environments.ts?boot=${String(bootSeq)}`
  )) as typeof Section;
  section.initEnvironmentsSection();
});

let seq = 0;
const view = (
  sandboxes: [string, string][],
  extra: Partial<EnvironmentsView> = {},
): EnvironmentsView => ({
  boot: "b1",
  seq: ++seq,
  availability: "available",
  sandboxes: sandboxes.map(([id, status]) => ({
    id,
    display_name: `box ${id}`,
    status,
    created_at: "",
    idle_timeout_minutes: 30,
  })),
  ...extra,
});
const unavailable = (reason: string, boot = "b1"): EnvironmentsView => ({
  boot,
  seq: ++seq,
  availability: "unavailable",
  reason,
  sandboxes: [],
});

const push = (v: EnvironmentsView): void => {
  dispatch({ type: "environments_changed", payload: v });
};

const settle = async (): Promise<void> => {
  for (let i = 0; i < 5; i++) {
    await Promise.resolve();
  }
};

const notReady = (): Promise<Outcome> =>
  Promise.resolve({
    status: "error",
    error: { message: "not ready", code: "environment_not_ready", status: 409 },
  });

function type(field: HTMLInputElement, value: string): void {
  field.value = value;
  field.dispatchEvent(new Event("input", { bubbles: true }));
}

function row(id: string): HTMLElement {
  const r = mount.querySelector<HTMLElement>(`[data-environment-id="${id}"]`);
  if (r === null) {
    throw new Error(`no row ${id}`);
  }
  return r;
}

function button(scope: HTMLElement, label: string): HTMLButtonElement {
  const b = [...scope.querySelectorAll("button")].find((x) => x.textContent === label);
  if (b === undefined) {
    throw new Error(`no ${label} button`);
  }
  return b;
}

const createName = (): HTMLInputElement => {
  const f = mount.querySelector<HTMLInputElement>("form.environment-create input");
  if (f === null) {
    throw new Error("no create form");
  }
  return f;
};

const statusOf = (id: string): string => row(id).querySelector(".ssh-row-meta")?.textContent ?? "";

describe("a push never discards typed input", () => {
  it("keeps the Create form's text and focus through pushes and a reload", async () => {
    push(view([["a", "RUNNING"]]));
    const name = createName();
    name.focus();
    type(name, "half typed");
    push(
      view([
        ["a", "STOPPED"],
        ["b", "RUNNING"],
      ]),
    );
    push(unavailable("loading"));
    await new Promise(requestAnimationFrame);
    expect(mount.hidden).toBe(false);
    expect(row("b")).toBeDefined();
    push(view([["a", "RUNNING"]]));
    expect(createName()).toBe(name);
    expect(name.value).toBe("half typed");
    expect(document.activeElement).toBe(name);
    recheckUnsaved();
    expect(unsavedOwners()).toContain("a new sandbox");
  });

  it("hides the section while sandboxes are unavailable and keeps the Create form", () => {
    push(view([["a", "RUNNING"]]));
    const name = createName();
    type(name, "half typed");
    push(unavailable("turnedOff"));
    expect(mount.hidden).toBe(true);
    push(view([["a", "RUNNING"]]));
    expect(mount.hidden).toBe(false);
    expect(createName()).toBe(name);
    expect(name.value).toBe("half typed");
  });

  it("keeps an open rename form's values while kiro-cli renames the sandbox", () => {
    push(view([["a", "RUNNING"]]));
    const r = row("a");
    button(r, "Rename").click();
    const field = r.querySelector<HTMLInputElement>("form input");
    if (field === null) {
      throw new Error("no rename form");
    }
    field.focus();
    type(field, "my name");
    push(view([["a", "STOPPED"]]));
    expect(row("a")).toBe(r);
    expect(field.isConnected).toBe(true);
    expect(field.value).toBe("my name");
    expect(document.activeElement).toBe(field);
    expect(statusOf("a")).toContain("stopped");
    expect(button(r, "Resume")).toBeDefined();
    recheckUnsaved();
    expect(unsavedOwners()).toContain("changes to box a");
  });
});

describe("the newest view wins", () => {
  it("ignores a GET older than the last push", async () => {
    const older = view([["a", "STOPPED"]]);
    push(view([["a", "RUNNING"]]));
    live.getAnswer = older;
    await section.refreshEnvironments();
    expect(statusOf("a")).toContain("running");
  });

  it("applies a new boot's first view after a long run", () => {
    push(view([["a", "RUNNING"]], { seq: 40 }));
    push(view([["b", "RUNNING"]], { boot: "b2", seq: 1 }));
    expect(mount.querySelector('[data-environment-id="a"]')).toBeNull();
    expect(row("b")).toBeDefined();
  });
});

describe("Open shell", () => {
  it("opens the shell and takes focus on a direct success", async () => {
    push(view([["a", "RUNNING"]]));
    button(row("a"), "Open shell").click();
    await settle();
    expect(live.opens).toEqual([{ id: "a", retry: false }]);
    expect(live.shown).toEqual([{ id: "a", label: "box a", focus: true }]);
  });

  it("retries at once when the list already shows the sandbox running", async () => {
    push(view([["a", "RUNNING"]]));
    live.openAnswers.push(notReady());
    button(row("a"), "Open shell").click();
    await settle();
    expect(live.opens).toEqual([
      { id: "a", retry: false },
      { id: "a", retry: true },
    ]);
    expect(live.shown).toEqual([{ id: "a", label: "box a", focus: false }]);
  });

  it("retries once on the push showing it running, after STOPPED and PENDING", async () => {
    push(view([["a", "STOPPED"]]));
    live.openAnswers.push(notReady());
    button(row("a"), "Open shell").click();
    await settle();
    push(view([["a", "STOPPED"]]));
    push(view([["a", "PENDING"]]));
    await settle();
    expect(live.opens).toHaveLength(1);
    push(view([["a", "RUNNING"]]));
    push(view([["a", "RUNNING"]]));
    await settle();
    push(view([["a", "RUNNING"]]));
    await settle();
    expect(live.opens).toEqual([
      { id: "a", retry: false },
      { id: "a", retry: true },
    ]);
    expect(live.shown).toEqual([{ id: "a", label: "box a", focus: false }]);
  });

  it("does not re-arm when the retry itself finds the sandbox not ready", async () => {
    push(view([["a", "PENDING"]]));
    live.openAnswers.push(notReady(), notReady());
    button(row("a"), "Open shell").click();
    await settle();
    push(view([["a", "RUNNING"]]));
    await settle();
    push(view([["a", "RUNNING"]]));
    await settle();
    expect(live.opens).toHaveLength(2);
    expect(live.shown).toEqual([]);
  });

  it("cancels on STOPPED after the sandbox was seen starting, and on FAILED", async () => {
    push(
      view([
        ["a", "STOPPED"],
        ["b", "PENDING"],
      ]),
    );
    live.openAnswers.push(notReady());
    button(row("a"), "Open shell").click();
    await settle();
    push(
      view([
        ["a", "PENDING"],
        ["b", "PENDING"],
      ]),
    );
    push(
      view([
        ["a", "STOPPED"],
        ["b", "PENDING"],
      ]),
    );
    push(
      view([
        ["a", "RUNNING"],
        ["b", "PENDING"],
      ]),
    );
    await settle();
    expect(live.opens).toHaveLength(1);

    live.openAnswers.push(notReady());
    button(row("b"), "Open shell").click();
    await settle();
    push(
      view([
        ["a", "RUNNING"],
        ["b", "FAILED"],
      ]),
    );
    push(
      view([
        ["a", "RUNNING"],
        ["b", "RUNNING"],
      ]),
    );
    await settle();
    expect(live.opens).toHaveLength(2);
  });

  it("cancels when the section becomes unavailable, but not while it reloads", async () => {
    push(
      view([
        ["a", "PENDING"],
        ["b", "PENDING"],
      ]),
    );
    live.openAnswers.push(notReady());
    button(row("a"), "Open shell").click();
    await settle();
    push(unavailable("loading"));
    push(
      view([
        ["a", "RUNNING"],
        ["b", "PENDING"],
      ]),
    );
    await settle();
    expect(live.opens).toEqual([
      { id: "a", retry: false },
      { id: "a", retry: true },
    ]);

    live.openAnswers.push(notReady());
    button(row("b"), "Open shell").click();
    await settle();
    push(unavailable("signedOut"));
    push(
      view([
        ["a", "RUNNING"],
        ["b", "RUNNING"],
      ]),
    );
    await settle();
    expect(live.opens).toHaveLength(3);
  });

  it.each([
    ["a 403", { message: "no", code: "forbidden", status: 403 }],
    ["a missing plugin", { message: "no", code: "plugin_missing", status: 502 }],
    ["a network failure", { message: "no", code: "network", status: 0 }],
    ["a conflict", { message: "no", code: "environment_conflict", status: 409 }],
  ])("arms nothing on %s", async (_name, error) => {
    push(view([["a", "PENDING"]]));
    live.openAnswers.push(Promise.resolve({ status: "error", error }));
    button(row("a"), "Open shell").click();
    await settle();
    push(view([["a", "RUNNING"]]));
    await settle();
    expect(live.opens).toHaveLength(1);
    expect(live.shown).toEqual([]);
  });

  it("lets a second Open supersede the first", async () => {
    push(
      view([
        ["a", "PENDING"],
        ["b", "RUNNING"],
      ]),
    );
    const answers: ((o: Outcome) => void)[] = [];
    for (let i = 0; i < 2; i++) {
      live.openAnswers.push(
        new Promise((resolve) => {
          answers.push(resolve);
        }),
      );
    }
    button(row("a"), "Open shell").click();
    button(row("b"), "Open shell").click();
    await settle();
    answers[0]?.({
      status: "error",
      error: { message: "x", code: "environment_not_ready", status: 409 },
    });
    await settle();
    answers[1]?.({ status: "success", value: undefined });
    await settle();
    push(
      view([
        ["a", "RUNNING"],
        ["b", "RUNNING"],
      ]),
    );
    await settle();
    expect(live.opens).toEqual([
      { id: "a", retry: false },
      { id: "b", retry: false },
    ]);
    expect(live.shown.map((s) => s.id)).toEqual(["b"]);
  });
});
