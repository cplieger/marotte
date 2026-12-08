// A passing hook folds into its tool group's header badge, whatever its trigger; one that printed or failed keeps its
// row. Rendered through the production dispatcher, so the fold, the header and the window's predicates are the
// shipped ones.

import { describe, it, expect, beforeEach, afterEach } from "vitest";
import { userEvent } from "vitest/browser";
import type { Turn } from "./turns.js";
import type { Entry, EntryToolCall, EntryToolResult } from "./wire/types.gen.js";
import { toolResultID } from "./entry-ids.js";

for (const id of [
  "messages",
  "messages-wrap",
  "messages-wrap-outer",
  "chat-view",
  "scroll-bottom",
]) {
  if (document.getElementById(id) === null) {
    const d = document.createElement("div");
    d.id = id;
    document.body.appendChild(d);
  }
}

const {
  buildAssistantBody,
  updateAssistantBody,
  resetBlockRenders,
  initBlockRenderer,
  dropHead,
  mountHeadRange,
} = await import("./messages-blocks.js");
const { rendersNothing } = await import("./block-window.js");
const { clearAllEntrySigs, ensureToolCallSig, toolCallSigKey, toolCallSigs } =
  await import("./store-signals.js");
const { initToolCallbacks } = await import("./messages-tools.js");
const { refreshGroupHeader, groupBody } = await import("./tool-group.js");
const { setActive } = await import("./store.js");
const { setHookStatusShown } = await import("./hook-fold.js");
const { hookTriggerLabel } = await import("./hook-badge.js");

const CHAT_ID = "c-hook-fold";
setActive(CHAT_ID);
// As messages.ts wires it: a card's settle refreshes its group.
initToolCallbacks({ refreshGroupHeader });

initBlockRenderer({
  pushEntryEffect: (): void => {
    /* noop */
  },
  disposeEntryEffects: (): void => {
    /* noop */
  },
  liveAnchorChanged: () => undefined,
  makeRow: () => {
    const row = document.createElement("div");
    row.className = "msg-row";
    return row;
  },
  makeEvent: (e: Entry) => {
    const row = document.createElement("div");
    row.className = `event event-${e.kind}`;
    return row;
  },
});

let turnSeq = 0;
let hosts: HTMLElement[] = [];

function entry(
  turnID: string,
  seq: number,
  kind: Entry["kind"],
  payload: unknown,
  id: string,
): Entry {
  return { id, turn: turnID, kind, seq, ts: seq + 1, payload };
}

function call(turnID: string, seq: number, over: Partial<EntryToolCall>): Entry {
  const base: EntryToolCall = {
    id: `tool-${String(seq)}`,
    title: "Run Command",
    status: "completed",
    kind: "execute",
    ts: 1,
  };
  return entry(turnID, seq, "tool_call", Object.assign(base, over), `${turnID}-c${String(seq)}`);
}

const GUARDS = [
  { name: "animap seat guard", file: ".kiro/hooks/animap-seat-guard.json" },
  { name: "Destructive command guard", file: ".kiro/hooks/destructive-guard.json" },
] as const;

function hook(turnID: string, seq: number, name: string, over: Partial<EntryToolCall> = {}): Entry {
  return call(turnID, seq, {
    id: `hook-op-${String(seq)}`,
    title: `Hook fired: ${name}`,
    kind: "hook",
    source_path: `.kiro/hooks/${name.replaceAll(" ", "-")}.json`,
    hook_trigger: "PreToolUse",
    ...over,
  } as Partial<EntryToolCall>);
}

/** A hook the trigger cache could not name: the server stamps no trigger. */
function untriggered(e: Entry): Entry {
  const { hook_trigger: _dropped, ...call } = e.payload as EntryToolCall;
  return { ...e, payload: call };
}

/** The user's case: each command followed by its two passing guards. */
function guardedCommands(turnID: string, n: number, from = 1): Entry[] {
  const out: Entry[] = [];
  let seq = from;
  for (let i = 0; i < n; i++) {
    out.push(call(turnID, seq, { id: `cmd-${String(i)}`, title: `cmd ${String(i)}` }));
    seq++;
    for (const g of GUARDS) {
      out.push(hook(turnID, seq, g.name, { source_path: g.file }));
      seq++;
    }
  }
  return out;
}

function turnOf(turnID: string, body: Entry[]): Turn {
  return {
    id: turnID,
    n: 1,
    trigger: { id: `${turnID}-p`, text: "go" },
    body,
    openEntries: new Map(),
    ts: 1,
    outcome: "completed",
    rewindTo: undefined,
    branchFrom: undefined,
  };
}

interface Render {
  readonly turnID: string;
  readonly body: HTMLElement;
}

function render(build: (turnID: string) => Entry[]): Render {
  turnSeq += 1;
  const turnID = `t-hf-${String(turnSeq)}`;
  const host = document.createElement("div");
  host.className = "turn-body";
  document.body.appendChild(host);
  hosts.push(host);
  buildAssistantBody(host, turnOf(turnID, build(turnID)), CHAT_ID, false);
  return { turnID, body: host };
}

/** Cards a reader sees as rows: mounted and not hidden. */
function shownRows(root: HTMLElement): HTMLElement[] {
  return [...root.querySelectorAll<HTMLElement>(".tool-call")].filter(
    (c) => !c.hidden && c.closest("[hidden]") === null,
  );
}

function shownHookRows(root: HTMLElement): HTMLElement[] {
  return shownRows(root).filter((c) => c.dataset["kind"] === "hook");
}

function header(root: HTMLElement): HTMLElement {
  const h = root.querySelector<HTMLElement>(".tool-group-header");
  if (h === null) {
    throw new Error("no group header");
  }
  return h;
}

function badge(root: HTMLElement): HTMLElement | null {
  const b = root.querySelector<HTMLElement>(".tool-group-hooks");
  return b === null || b.hidden ? null : b;
}

function hooksButton(root: HTMLElement): HTMLButtonElement {
  const b = root.querySelector<HTMLButtonElement>(".tool-group .tool-group-hooks");
  if (b === null) {
    throw new Error("no hooks badge button");
  }
  return b;
}

function popoverPanel(): HTMLElement | null {
  return document.querySelector<HTMLElement>(".tool-hook-popover");
}

/** The popover's entries as [count, name], top to bottom. */
function popoverEntries(): string[][] {
  return [...(popoverPanel()?.querySelectorAll<HTMLElement>(".tool-hook-item") ?? [])].map((li) => [
    li.querySelector(".tool-hook-count")?.textContent ?? "",
    li.querySelector(".tool-title")?.textContent ?? "",
  ]);
}

/** The popover's entries' trigger lines, top to bottom. */
function popoverTriggers(): string[] {
  return [...(popoverPanel()?.querySelectorAll(".tool-hook-trigger") ?? [])].map(
    (t) => t.textContent,
  );
}

/** One command followed by a passing run of each named hook, in order. */
function commandWithHooks(...names: string[]): (turnID: string) => Entry[] {
  return (t) => [
    call(t, 1, { id: "cmd-a", title: "go vet" }),
    ...names.map((n, i) => hook(t, 2 + i, n)),
  ];
}

beforeEach(() => {
  resetBlockRenders();
  clearAllEntrySigs();
  toolCallSigs.clearAll();
  setHookStatusShown(true);
});

afterEach(() => {
  resetBlockRenders();
  for (const panel of document.querySelectorAll(".tool-hook-popover")) {
    panel.remove();
  }
  for (const host of hosts) {
    host.remove();
  }
  hosts = [];
  setHookStatusShown(true);
});

describe("passing tool-trigger hooks fold into the group header", () => {
  it("draws four commands with an 8 badge and no hook rows", () => {
    const r = render((t) => guardedCommands(t, 4));
    expect(shownHookRows(r.body)).toHaveLength(0);
    expect(shownRows(r.body)).toHaveLength(4);
    const count = header(r.body).querySelector(".tool-group-count")?.textContent ?? "";
    expect(count.startsWith("Ran 4 commands")).toBe(true);
    expect(count).not.toContain("hook");
    expect(badge(r.body)?.textContent).toContain("8");
    expect(hooksButton(r.body).getAttribute("aria-label")).toBe("8 hooks ran");
  });

  it("draws a lone command with its two guards as its own card, the 2 badge on that card", () => {
    const r = render((t) => guardedCommands(t, 1));
    const group = r.body.querySelector<HTMLElement>(".tool-group");
    expect(group?.classList.contains("tool-group-bare")).toBe(true);
    expect(hooksButton(r.body).closest<HTMLElement>(".tool-call")?.dataset["title"]).toBe("cmd 0");
    expect(badge(r.body)?.textContent).toContain("2");
    expect(hooksButton(r.body).getAttribute("aria-label")).toBe("2 hooks ran");
  });

  it("shows only the badge while the group is collapsed", () => {
    const r = render((t) => [
      ...guardedCommands(t, 2),
      entry(t, 7, "text", { text: "done" }, `${t}-say#7`),
    ]);
    const group = r.body.querySelector<HTMLElement>(".tool-group");
    expect(group?.classList.contains("tool-group-collapsed")).toBe(true);
    expect(badge(r.body)?.textContent).toContain("4");
    expect(r.body.querySelector(".tool-hook-list")).toBeNull();
  });
});

describe("passing turn hooks fold into the group they sit in", () => {
  it("folds a prompt-submit hook and an unresolved-trigger hook, counting them in the badge", async () => {
    const r = render((t) => [
      hook(t, 1, "prompt check", { hook_trigger: "UserPromptSubmit" }),
      untriggered(hook(t, 2, "mystery")),
      call(t, 3, { id: "cmd-a" }),
      hook(t, 4, GUARDS[0].name),
    ]);
    expect(shownHookRows(r.body)).toHaveLength(0);
    expect(hooksButton(r.body).getAttribute("aria-label")).toBe("3 hooks ran");
    await userEvent.click(hooksButton(r.body));
    await expect
      .poll(() => popoverTriggers())
      .toEqual(["at turn start (prompt sent)", "trigger unknown", "before a tool runs"]);
  });

  it("folds a stop hook after the group's last command", async () => {
    const r = render((t) => [
      call(t, 1, { id: "cmd-a" }),
      hook(t, 2, "stop check", { hook_trigger: "Stop" }),
    ]);
    expect(shownHookRows(r.body)).toHaveLength(0);
    expect(hooksButton(r.body).getAttribute("aria-label")).toBe("1 hook ran");
    await userEvent.click(hooksButton(r.body));
    await expect.poll(() => popoverTriggers()).toEqual(["at turn end (agent stops)"]);
  });

  it("folds every quiet hook beside a refused card, whatever its trigger", () => {
    const r = render((t) => [
      hook(t, 1, "prompt check", { hook_trigger: "UserPromptSubmit" }),
      call(t, 2, { id: "cmd-x", title: "rm -rf /", status: "failed" }),
      hook(t, 3, GUARDS[0].name),
      untriggered(hook(t, 4, "mystery")),
    ]);
    expect(shownHookRows(r.body)).toHaveLength(0);
    expect(hooksButton(r.body).getAttribute("aria-label")).toBe("3 hooks ran");
  });

  it("folds the quiet guards of a run of commands with failures into one badge", async () => {
    const r = render((t) => [
      ...guardedCommands(t, 3),
      call(t, 10, { id: "cmd-f1", title: "git commit", status: "failed" }),
      hook(t, 11, GUARDS[1].name, { source_path: GUARDS[1].file }),
      call(t, 12, { id: "cmd-f2", title: "go test", status: "failed" }),
      hook(t, 13, GUARDS[1].name, { source_path: GUARDS[1].file }),
    ]);
    expect(shownHookRows(r.body)).toHaveLength(0);
    const badges = [...r.body.querySelectorAll<HTMLElement>(".tool-group-hooks")].filter(
      (b) => !b.hidden,
    );
    expect(badges.map((b) => b.getAttribute("aria-label"))).toEqual(["8 hooks ran"]);
    await userEvent.click(hooksButton(r.body));
    await expect
      .poll(() => popoverEntries())
      .toEqual([
        ["3×", GUARDS[0].name],
        ["5×", GUARDS[1].name],
      ]);
  });
});

describe("a hook that does something keeps its row", () => {
  it("keeps every quiet hook of a group folded once its command is refused, live", () => {
    const r = render((t) => guardedCommands(t, 4));
    expect(shownHookRows(r.body)).toHaveLength(0);
    // The first command, refused by its guard: KAS fails the call with the hook's intercept text, and the store
    // republishes the card's settled value.
    const first = guardedCommands(r.turnID, 1)[0];
    const call = first?.payload as EntryToolCall;
    ensureToolCallSig(CHAT_ID, "t1", call.id, call).value = {
      ...call,
      status: "failed",
      output: "blocked",
    };
    expect(shownHookRows(r.body)).toHaveLength(0);
    expect(hooksButton(r.body).getAttribute("aria-label")).toBe("8 hooks ran");
  });

  it("folds the quiet hooks of a policy-denied command into its badge", () => {
    const r = render((t) => [
      call(t, 1, {
        id: "cmd-d",
        title: "rm -rf /",
        status: "failed",
        denial: { capability: "shell", resource: "rm -rf /", scope: "workspace", source: "policy" },
      } as Partial<EntryToolCall>),
      hook(t, 2, GUARDS[0].name),
      hook(t, 3, GUARDS[1].name),
    ]);
    expect(shownHookRows(r.body)).toHaveLength(0);
    expect(hooksButton(r.body).getAttribute("aria-label")).toBe("2 hooks ran");
  });

  it("keeps a hook that printed output and a failed hook as rows, folding the quiet ones", () => {
    const r = render((t) => [
      call(t, 1, { id: "cmd-a" }),
      call(t, 2, { id: "cmd-b" }),
      hook(t, 3, "printer", { output: "lint: 2 warnings" }),
      hook(t, 4, "broken", { status: "failed" }),
      hook(t, 5, GUARDS[1].name),
    ]);
    const shown = shownHookRows(r.body).map((c) => c.dataset["title"]);
    expect(shown).toEqual(["Hook fired: printer", "Hook fired: broken"]);
    expect(hooksButton(r.body).getAttribute("aria-label")).toBe("1 hook ran");
  });

  it("counts a lone card's printing and failed hooks in its badge as well as keeping their rows", () => {
    const r = render((t) => [
      call(t, 1, { id: "cmd-a" }),
      hook(t, 2, "printer", { output: "lint: 2 warnings" }),
      hook(t, 3, "broken", { status: "failed" }),
      hook(t, 4, GUARDS[1].name),
    ]);
    const shown = shownHookRows(r.body).map((c) => c.dataset["title"]);
    expect(shown).toEqual(["Hook fired: printer", "Hook fired: broken"]);
    expect(hooksButton(r.body).getAttribute("aria-label")).toBe("3 hooks ran");
  });

  it("keeps a printing and a failed turn hook as rows, folding the quiet one", () => {
    const r = render((t) => [
      hook(t, 1, "prompt printer", { hook_trigger: "UserPromptSubmit", output: "3 unread" }),
      hook(t, 2, "prompt check", { hook_trigger: "UserPromptSubmit" }),
      call(t, 3, { id: "cmd-a" }),
      hook(t, 4, "stop broken", { hook_trigger: "Stop", status: "failed" }),
    ]);
    const shown = shownHookRows(r.body).map((c) => c.dataset["title"]);
    expect(shown).toEqual(["Hook fired: prompt printer", "Hook fired: stop broken"]);
    expect(hooksButton(r.body).getAttribute("aria-label")).toBe("3 hooks ran");
  });

  it("folds a quiet turn hook past the prose into the last card before it, else the first after it", () => {
    const r = render((t) => [
      hook(t, 1, "prompt check", { hook_trigger: "UserPromptSubmit" }),
      entry(t, 2, "text", { text: "on it" }, `${t}-say#2`),
      call(t, 3, { id: "cmd-a", title: "cmd a" }),
      entry(t, 4, "text", { text: "saved" }, `${t}-say#4`),
      hook(t, 5, "save check", { hook_trigger: "PostFileSave" }),
      entry(t, 6, "text", { text: "next" }, `${t}-say#6`),
      call(t, 7, { id: "cmd-b", title: "cmd b" }),
      entry(t, 8, "text", { text: "done" }, `${t}-say#8`),
      hook(t, 9, "stop check", { hook_trigger: "Stop" }),
    ]);
    expect(shownHookRows(r.body)).toHaveLength(0);
    const labels = [...r.body.querySelectorAll<HTMLElement>(".tool-group-hooks")].map((b) => [
      b.closest<HTMLElement>(".tool-call")?.dataset["title"],
      b.getAttribute("aria-label"),
    ]);
    expect(labels).toEqual([
      ["cmd a", "2 hooks ran"],
      ["cmd b", "1 hook ran"],
    ]);
  });

  it("folds a quiet plugin Stop handler past the prose into the card before it, naming its trigger", async () => {
    const r = render((t) => [
      call(t, 1, { id: "cmd-a", title: "go test" }),
      entry(t, 2, "text", { text: "done" }, `${t}-say#2`),
      call(t, 3, {
        id: "hook-op-3",
        title: "Hook fired: lint plugin, Stop handler 1",
        kind: "hook",
        hook_trigger: "Stop",
        hook_plugin: "lint",
      }),
    ]);
    expect(shownHookRows(r.body)).toHaveLength(0);
    expect(hooksButton(r.body).getAttribute("aria-label")).toBe("1 hook ran");
    await userEvent.click(hooksButton(r.body));
    await expect.poll(() => popoverTriggers()).toEqual(["at turn end (agent stops)"]);
  });

  it("keeps a quiet tool-trigger hook past the prose as a row: it gates no card there", () => {
    const r = render((t) => [
      call(t, 1, { id: "cmd-a" }),
      entry(t, 2, "text", { text: "done" }, `${t}-say#2`),
      hook(t, 3, GUARDS[0].name),
    ]);
    expect(shownHookRows(r.body).map((c) => c.dataset["title"])).toEqual([
      `Hook fired: ${GUARDS[0].name}`,
    ]);
    expect(r.body.querySelector(".tool-group-hooks")).toBeNull();
  });

  it("leaves hooks out of the header summary: a hook row is no operation", () => {
    const r = render((t) => [
      call(t, 1, { id: "cmd-a", title: "go vet" }),
      call(t, 2, { id: "edit-a", title: "Edit a.ts", kind: "edit" }),
      hook(t, 3, "prompt check", { hook_trigger: "UserPromptSubmit" }),
      hook(t, 4, GUARDS[0].name),
      hook(t, 5, GUARDS[1].name),
    ]);
    const count = header(r.body).querySelector(".tool-group-count")?.textContent ?? "";
    expect(count).toBe("2 operations: 1 command, 1 edit");
    expect(badge(r.body)?.textContent).toContain("3");
  });

  it("still names a failed hook row in the header, without counting it as an operation", () => {
    const r = render((t) => [
      call(t, 1, { id: "cmd-a", title: "go vet" }),
      call(t, 2, { id: "cmd-b", title: "go test" }),
      hook(t, 3, "broken", { status: "failed" }),
    ]);
    const count = header(r.body).querySelector(".tool-group-count")?.textContent ?? "";
    expect(count).toMatch(/^Ran 2 commands: go vet, go test/);
    expect(count).toContain("1 failed");
    expect(count).not.toContain("hook");
  });

  it("draws a group of only quiet tool-trigger hooks as rows: there is no card to fold into", () => {
    const r = render((t) => [hook(t, 1, GUARDS[0].name), hook(t, 2, GUARDS[1].name)]);
    expect(shownHookRows(r.body)).toHaveLength(2);
    expect(badge(r.body)).toBeNull();
  });
});

describe("the hooks badge opens a popover of the folded hooks", () => {
  const GUARD_A = GUARDS[0].name;
  const GUARD_B = GUARDS[1].name;

  it("is a button outside the header's own button, counting runs, with no list in the group", () => {
    const r = render(commandWithHooks(GUARD_A, GUARD_A, GUARD_A, GUARD_B, GUARD_B));
    const b = hooksButton(r.body);
    expect(b.tagName).toBe("BUTTON");
    expect(b.closest(".tool-group-header")).toBeNull();
    expect(b.textContent).toContain("5");
    expect(b.getAttribute("aria-label")).toBe("5 hooks ran");
    expect(r.body.querySelector(".tool-hook-list")).toBeNull();
    expect(popoverPanel()).toBeNull();
  });

  it("lists each distinct hook once with its run count, in order of first appearance", async () => {
    const r = render(commandWithHooks(GUARD_B, GUARD_A, GUARD_B, GUARD_B, GUARD_A));
    await userEvent.click(hooksButton(r.body));
    await expect
      .poll(() => popoverEntries())
      .toEqual([
        ["3×", GUARD_B],
        ["2×", GUARD_A],
      ]);
    expect(hooksButton(r.body).getAttribute("aria-expanded")).toBe("true");
  });

  it("states each entry's trigger in plain words", async () => {
    const r = render((t) => [
      call(t, 1, { id: "cmd-a", title: "go vet" }),
      hook(t, 2, GUARD_A, { hook_trigger: "PreToolUse" }),
      hook(t, 3, GUARD_B, { hook_trigger: "PostToolUse" }),
    ]);
    await userEvent.click(hooksButton(r.body));
    await expect.poll(() => popoverTriggers()).toEqual(["before a tool runs", "after a tool runs"]);
  });

  it("keeps one hook on two triggers as two entries", async () => {
    const r = render((t) => [
      call(t, 1, { id: "cmd-a", title: "go vet" }),
      hook(t, 2, GUARD_A, { hook_trigger: "PreToolUse" }),
      hook(t, 3, GUARD_A, { hook_trigger: "PostToolUse" }),
      hook(t, 4, GUARD_A, { hook_trigger: "PreToolUse" }),
    ]);
    expect(hooksButton(r.body).textContent).toContain("3");
    await userEvent.click(hooksButton(r.body));
    await expect
      .poll(() => popoverEntries())
      .toEqual([
        ["2×", GUARD_A],
        ["1×", GUARD_A],
      ]);
    expect(popoverTriggers()).toEqual(["before a tool runs", "after a tool runs"]);
  });

  it("gives each entry its hook file's chip", async () => {
    const r = render(commandWithHooks(GUARD_A, GUARD_B));
    await userEvent.click(hooksButton(r.body));
    await expect.poll(() => popoverEntries()).toHaveLength(2);
    const labels = [...(popoverPanel()?.querySelectorAll(".tool-file-link") ?? [])].map((l) =>
      l.getAttribute("aria-label"),
    );
    expect(labels).toEqual([
      "Open the hook file animap-seat-guard.json",
      "Open the hook file Destructive-command-guard.json",
    ]);
  });

  it("names a plugin handler's plugin where a file hook shows its chip, one entry per handler", async () => {
    const plugin = (t: string, seq: number, n: number): Entry =>
      call(t, seq, {
        id: `hook-op-${String(seq)}`,
        title: `Hook fired: lint plugin, PreToolUse handler ${String(n)}`,
        kind: "hook",
        hook_trigger: "PreToolUse",
        hook_plugin: "lint",
      });
    const r = render((t) => [
      call(t, 1, { id: "cmd-a", title: "go vet" }),
      plugin(t, 2, 1),
      plugin(t, 3, 2),
      plugin(t, 4, 1),
    ]);
    await userEvent.click(hooksButton(r.body));
    await expect
      .poll(() => popoverEntries())
      .toEqual([
        ["2×", "lint plugin, PreToolUse handler 1"],
        ["1×", "lint plugin, PreToolUse handler 2"],
      ]);
    expect(popoverTriggers()).toEqual(["before a tool runs", "before a tool runs"]);
    const sources = [...(popoverPanel()?.querySelectorAll(".tool-hook-source") ?? [])].map(
      (n) => n.textContent,
    );
    expect(sources).toEqual(["from the lint plugin", "from the lint plugin"]);
    expect(popoverPanel()?.querySelector(".tool-file-link")).toBeNull();
  });

  it("keeps a group's failed run of a hook in place and out of the passing count", async () => {
    const r = render((t) => [
      call(t, 1, { id: "cmd-a", title: "go vet" }),
      call(t, 2, { id: "cmd-b", title: "go test" }),
      hook(t, 3, GUARD_A),
      hook(t, 4, GUARD_A),
      hook(t, 5, GUARD_A),
      hook(t, 6, GUARD_A, { status: "failed" }),
    ]);
    const rows = shownHookRows(r.body);
    expect(rows.map((c) => c.dataset["outcome"])).toEqual(["fail"]);
    expect(hooksButton(r.body).textContent).toContain("3");
    await userEvent.click(hooksButton(r.body));
    await expect.poll(() => popoverEntries()).toEqual([["3×", GUARD_A]]);
  });

  it("keeps a lone card's failed run of a hook in place and counts it with the passing runs", async () => {
    const r = render((t) => [
      call(t, 1, { id: "cmd-a", title: "go vet" }),
      hook(t, 2, GUARD_A, { status: "failed" }),
      hook(t, 3, GUARD_A),
      hook(t, 4, GUARD_A),
    ]);
    const rows = shownHookRows(r.body);
    expect(rows.map((c) => c.dataset["outcome"])).toEqual(["fail"]);
    expect(hooksButton(r.body).textContent).toContain("3");
    await userEvent.click(hooksButton(r.body));
    await expect.poll(() => popoverEntries()).toEqual([["3×", GUARD_A]]);
  });

  it("opens from the keyboard, moves focus inside, and returns it on Escape", async () => {
    const r = render(commandWithHooks(GUARD_A, GUARD_A));
    const b = hooksButton(r.body);
    b.focus();
    await userEvent.keyboard("{Enter}");
    await expect.poll(() => popoverPanel()?.contains(document.activeElement)).toBe(true);
    await userEvent.keyboard("{Escape}");
    await expect.poll(() => popoverPanel()).toBeNull();
    expect(document.activeElement).toBe(b);
    expect(b.getAttribute("aria-haspopup")).toBe("dialog");
    expect(b.getAttribute("aria-expanded")).toBe("false");
    await userEvent.keyboard(" ");
    await expect.poll(() => popoverEntries()).toEqual([["2×", GUARD_A]]);
  });

  it("leaves the group's own fold alone when the badge is pressed", async () => {
    const r = render(commandWithHooks(GUARD_A));
    const head = header(r.body);
    expect(head.getAttribute("aria-expanded")).toBe("true");
    await userEvent.click(hooksButton(r.body));
    expect(head.getAttribute("aria-expanded")).toBe("true");
  });

  it("follows a hook arriving while it is open", async () => {
    const r = render(commandWithHooks(GUARD_A));
    await userEvent.click(hooksButton(r.body));
    await expect.poll(() => popoverEntries()).toEqual([["1×", GUARD_A]]);
    const card = r.body.querySelector<HTMLElement>(
      `.tool-call[data-title="Hook fired: ${GUARD_A}"]`,
    );
    expect(card).not.toBeNull();
    const twin = card?.cloneNode(true) as HTMLElement;
    card?.after(twin);
    refreshGroupHeader(r.body.querySelector<HTMLElement>(".tool-group") as HTMLElement);
    await expect.poll(() => popoverEntries()).toEqual([["2×", GUARD_A]]);
  });
});

describe("hook trigger wording", () => {
  it.each<[string, string]>([
    ["SessionStart", "at agent spawn (session start)"],
    ["SessionEnd", "at session end"],
    ["UserPromptSubmit", "at turn start (prompt sent)"],
    ["Stop", "at turn end (agent stops)"],
    ["SubagentStop", "when a sub-agent stops"],
    ["PreToolUse", "before a tool runs"],
    ["PermissionRequest", "Runs when a permission rule would ask"],
    ["PostToolUse", "after a tool runs"],
    ["PreTaskExec", "before a spec task"],
    ["PostTaskExec", "after a spec task"],
    ["PreCompact", "before the context is compacted"],
    ["PostCompact", "after the context is compacted"],
    ["PostFileCreate", "after a file is created"],
    ["PostFileSave", "after a file is saved"],
    ["PostFileDelete", "after a file is deleted"],
    ["Manual", "run by hand"],
  ])("words %s as %s", (trigger, want) => {
    expect(hookTriggerLabel(trigger)).toBe(want);
  });

  it("shows a trigger it has no wording for as it came, and an unnamed one as unknown", () => {
    expect(hookTriggerLabel("FutureTrigger")).toBe("FutureTrigger");
    expect(hookTriggerLabel("constructor")).toBe("constructor");
    expect(hookTriggerLabel("")).toBe("trigger unknown");
  });
});

describe("Show hook status gates the badge and its popover", () => {
  const A = GUARDS[0].name;

  it("draws the badge with the switch on and none with it off", () => {
    const r = render(commandWithHooks(A, A));
    expect(hooksButton(r.body).textContent).toContain("2");
    setHookStatusShown(false);
    expect(r.body.querySelector(".tool-group-hooks")).toBeNull();
    expect(popoverPanel()).toBeNull();
  });

  it("closes an open popover when the switch turns off, and offers it again when it turns on", async () => {
    const r = render(commandWithHooks(A, A));
    await userEvent.click(hooksButton(r.body));
    await expect.poll(() => popoverEntries()).toEqual([["2×", A]]);
    setHookStatusShown(false);
    await expect.poll(() => popoverPanel()).toBeNull();
    expect(r.body.querySelector(".tool-group-hooks")).toBeNull();
    setHookStatusShown(true);
    await userEvent.click(hooksButton(r.body));
    await expect.poll(() => popoverEntries()).toEqual([["2×", A]]);
  });

  it("keeps a failed hook's row and leaves it out of the badge with the switch off", () => {
    setHookStatusShown(false);
    const r = render((t) => [
      call(t, 1, { id: "cmd-a", title: "go vet" }),
      hook(t, 2, A),
      hook(t, 3, A, { status: "failed" }),
    ]);
    expect(r.body.querySelector(".tool-group-hooks")).toBeNull();
    expect(shownHookRows(r.body).map((c) => c.dataset["outcome"])).toEqual(["fail"]);
  });
});

describe("Show hook status off", () => {
  it("hides the badge and every quiet hook beside a refused card, keeping the failed hook and the refused card", () => {
    setHookStatusShown(false);
    const r = render((t) => [
      ...guardedCommands(t, 1),
      call(t, 4, { id: "cmd-x", title: "rm -rf /", status: "failed" }),
      hook(t, 5, GUARDS[0].name),
      hook(t, 6, "broken", { status: "failed" }),
      entry(t, 7, "text", { text: "between" }, `${t}-say#7`),
      hook(t, 8, "prompt check", { hook_trigger: "Stop" }),
      ...guardedCommands(t, 1, 9),
    ]);
    const groups = [...r.body.querySelectorAll<HTMLElement>(".tool-group")].filter(
      (g) => !g.hidden,
    );
    expect(groups.map((g) => badge(g))).toEqual([null, null]);
    expect(shownHookRows(r.body).map((c) => c.dataset["title"])).toEqual(["Hook fired: broken"]);
    expect(shownRows(r.body).some((c) => c.dataset["title"] === "rm -rf /")).toBe(true);
  });

  it("hides every quiet turn hook, beside a command or a refused one, and draws no badge for them", () => {
    setHookStatusShown(false);
    const r = render((t) => [
      hook(t, 1, "prompt check", { hook_trigger: "UserPromptSubmit" }),
      untriggered(hook(t, 2, "mystery")),
      call(t, 3, { id: "cmd-a" }),
      hook(t, 4, "stop check", { hook_trigger: "Stop" }),
      entry(t, 5, "text", { text: "between" }, `${t}-say#5`),
      hook(t, 6, "spawn check", { hook_trigger: "SessionStart" }),
      call(t, 7, { id: "cmd-x", title: "rm -rf /", status: "failed" }),
    ]);
    expect(shownHookRows(r.body)).toHaveLength(0);
    expect(r.body.querySelector(".tool-group-hooks")).toBeNull();
  });

  it("folds an unresolved-trigger hook beside a refused card, and hides it once the switch turns off", () => {
    const r = render((t) => [
      hook(t, 1, "prompt check", { hook_trigger: "UserPromptSubmit" }),
      call(t, 2, { id: "cmd-x", title: "rm -rf /", status: "failed" }),
      untriggered(hook(t, 3, "mystery")),
    ]);
    expect(shownHookRows(r.body)).toHaveLength(0);
    expect(hooksButton(r.body).getAttribute("aria-label")).toBe("2 hooks ran");
    setHookStatusShown(false);
    expect(shownHookRows(r.body)).toHaveLength(0);
    expect(r.body.querySelector(".tool-group-hooks")).toBeNull();
  });

  it("draws nothing for a wake turn holding only quiet stop hooks", () => {
    setHookStatusShown(false);
    const t = "t-wake";
    const turn = turnOf(t, [
      hook(t, 1, "stop a", { hook_trigger: "Stop" }),
      hook(t, 2, "stop b", { hook_trigger: "Stop" }),
    ]);
    expect(rendersNothing(turn)).toBe(true);
    setHookStatusShown(true);
    expect(rendersNothing(turn)).toBe(false);
  });

  // A quiet hook draws no card with the switch off (`hookRenders`); the views rebuild every mounted body on a flip.
  it("brings the badge back on the rebuild that follows the switch turning on again", () => {
    setHookStatusShown(false);
    const off = render((t) => guardedCommands(t, 2));
    expect(badge(off.body)).toBeNull();
    expect(off.body.querySelectorAll('.tool-call[data-kind="hook"]')).toHaveLength(0);
    setHookStatusShown(true);
    const on = render((t) => guardedCommands(t, 2));
    expect(badge(on.body)?.textContent).toContain("4");
  });
});

describe("a group the window drops", () => {
  /** Two guarded runs split by prose: seqs 1-6 and 8-13, each command followed by its two guards. */
  function twoRuns(t: string): Entry[] {
    return [
      ...guardedCommands(t, 2, 1),
      entry(t, 7, "text", { text: "between" }, `${t}-say#7`),
      ...guardedCommands(t, 2, 8),
    ];
  }

  function mount(t: string): { body: HTMLElement; turn: Turn } {
    const turn = turnOf(t, twoRuns(t));
    const body = document.createElement("div");
    body.className = "turn-body";
    document.body.appendChild(body);
    hosts.push(body);
    buildAssistantBody(body, turn, CHAT_ID, false);
    return { body, turn };
  }

  it("leaves no empty shell when every card of a group goes", () => {
    const { body, turn } = mount("t-drop-whole");
    dropHead(turn, { from: 7, to: 14 });
    const groups = [...body.querySelectorAll<HTMLElement>(".tool-group")];
    expect(groups).toHaveLength(1);
    expect(groups[0]?.querySelectorAll(".tool-call")).toHaveLength(6);
  });

  it("mounts the dropped group again when the window grows back over it", () => {
    const { body, turn } = mount("t-drop-regrow");
    dropHead(turn, { from: 7, to: 14 });
    mountHeadRange(turn, { from: 1, to: 14 }, false);
    expect(body.querySelector(".entry-fallback")).toBeNull();
    const seqs = [...body.querySelectorAll<HTMLElement>(".tool-call")].map((c) =>
      Number(c.dataset["entrySeq"]),
    );
    expect(seqs).toEqual([1, 2, 3, 4, 5, 6, 8, 9, 10, 11, 12, 13]);
    expect(badge(body)?.textContent).toContain("4");
  });

  it("gives a turn hook back its row when the window drops the only command it folded into", () => {
    const t = "t-drop-stray";
    const turn = turnOf(t, [
      call(t, 1, { id: "cmd-a" }),
      hook(t, 2, GUARDS[0].name),
      entry(t, 3, "text", { text: "done" }, `${t}-say#3`),
      hook(t, 4, "stop check", { hook_trigger: "Stop" }),
    ]);
    const body = document.createElement("div");
    body.className = "turn-body";
    document.body.appendChild(body);
    hosts.push(body);
    buildAssistantBody(body, turn, CHAT_ID, false);
    expect(badge(body)?.getAttribute("aria-label")).toBe("2 hooks ran");
    dropHead(turn, { from: 2, to: 5 });
    expect(shownHookRows(body).map((c) => c.dataset["title"])).toEqual([
      `Hook fired: ${GUARDS[0].name}`,
      "Hook fired: stop check",
    ]);
    expect(body.querySelector(".tool-group-hooks")).toBeNull();
  });

  it("keeps a group the reader closed closed once the window gives back the cards it dropped", async () => {
    const { body, turn } = mount("t-drop-closed");
    const first = (): HTMLElement => body.querySelector<HTMLElement>(".tool-group")!;
    await userEvent.click(header(first()));
    await userEvent.click(header(first()));
    expect(header(first()).getAttribute("aria-expanded"), "premise: the reader closed it").toBe(
      "false",
    );
    dropHead(turn, { from: 4, to: 14 });
    expect(first().querySelector(".tool-call:not([hidden])")?.closest("[inert]")).toBeNull();
    mountHeadRange(turn, { from: 1, to: 14 }, false);
    expect(first().querySelectorAll(".tool-call")).toHaveLength(6);
    expect(header(first()).getAttribute("aria-expanded")).toBe("false");
    expect(groupBody(first()).inert).toBe(true);
  });

  it("recounts a group that keeps some of its cards", async () => {
    const { body, turn } = mount("t-drop-part");
    dropHead(turn, { from: 4, to: 14 });
    const first = body.querySelector<HTMLElement>(".tool-group")!;
    expect(first.querySelectorAll(".tool-call")).toHaveLength(3);
    expect(badge(first)?.textContent).toContain("2");
    // The group the drop left with one command shows it, though the group had folded shut.
    expect(first.querySelector(".tool-call:not([hidden])")?.closest("[inert]")).toBeNull();
    await userEvent.click(hooksButton(first));
    await expect.poll(() => popoverEntries().map(([n]) => n)).toEqual(["1\u00d7", "1\u00d7"]);
  });
});

describe("a hook's refusal shows on the call it refused", () => {
  const INTERCEPT =
    'Tool "execute_bash" was intercepted by PreToolUse hooks before execution.\n\n' +
    "Each <HOOK_INSTRUCTION> block below is a separate request that you must address:\n\n" +
    "destructive-guard: blocked [git-commit] a commit needs a landing marker\n\n" +
    "The tool was NOT executed. Address each hook instruction, then decide whether to proceed.";

  function settled(t: string, seq: number, of: Entry, result: EntryToolResult): Entry {
    return entry(t, seq, "tool_result", result, toolResultID(of.id));
  }

  function refusalLine(card: HTMLElement | undefined): string | null {
    return card?.querySelector(".tool-summary .tool-hook-refusal")?.textContent ?? null;
  }

  /** A launch card's danger notices, each as its head and paragraphs. */
  function launchNotices(card: HTMLElement | undefined): { head: string; paras: string[] }[] {
    return [...(card?.querySelectorAll<HTMLElement>('.cp-notice[data-tone="danger"]') ?? [])].map(
      (n) => ({
        head: n.querySelector("strong")?.textContent ?? "",
        paras: [...n.querySelectorAll("p")].map((p) => p.textContent ?? ""),
      }),
    );
  }

  const NOTICE = {
    head: "Blocked by a hook: g [r]",
    paras: INTERCEPT.split("\n\n"),
  };

  it("names the refusing hook on the refused card's claim row, its full text in the body", async () => {
    let refused: Entry | undefined;
    const r = render((t) => {
      refused = call(t, 3, { id: "cmd-x", title: "git commit", status: "in_progress" });
      return [
        call(t, 1, { id: "cmd-a", title: "git status" }),
        hook(t, 2, GUARDS[1].name, { source_path: GUARDS[1].file }),
        refused,
        settled(t, 4, refused, {
          status: "failed",
          output: INTERCEPT,
          hook_refusal: { hook: "destructive-guard [git-commit]" },
        }),
      ];
    });
    expect(hooksButton(r.body).getAttribute("aria-label")).toBe("1 hook ran");
    const cards = shownRows(r.body).filter((c) => c.dataset["title"] === "git commit");
    expect(cards).toHaveLength(1);
    const card = cards[0];
    expect(refusalLine(card)).toBe("Blocked by a hook: destructive-guard [git-commit]");
    const group = card!.closest<HTMLElement>(".tool-group")!;
    await userEvent.click(header(group));
    await userEvent.click(header(group));
    expect(header(group).getAttribute("aria-expanded")).toBe("true");
    expect(refusalLine(card)).toBe("Blocked by a hook: destructive-guard [git-commit]");
    // The details body is built on first open.
    await userEvent.click(card!.querySelector<HTMLElement>(".tool-summary")!);
    expect(card?.querySelector(".tool-details")?.textContent).toContain(
      "destructive-guard: blocked [git-commit] a commit needs a landing marker",
    );
    expect(shownHookRows(r.body)).toHaveLength(0);
  });

  it("opens a refused read's full text, though a read card has no details of its own", async () => {
    let refused: Entry | undefined;
    const r = render((t) => {
      refused = call(t, 1, {
        id: "read-x",
        title: "Read a.md",
        kind: "read",
        status: "in_progress",
      });
      return [
        refused,
        settled(t, 2, refused, {
          status: "failed",
          output: INTERCEPT,
          hook_refusal: { hook: "g [r]" },
        }),
      ];
    });
    const card = shownRows(r.body).find((c) => c.dataset["title"] === "Read a.md");
    expect(refusalLine(card)).toBe("Blocked by a hook: g [r]");
    await userEvent.click(card!.querySelector<HTMLElement>(".tool-summary")!);
    expect(card?.querySelector(".tool-details")?.textContent).toContain(
      "destructive-guard: blocked [git-commit]",
    );
  });

  it("draws a refused delegate invocation as the ordinary card that names the hook", () => {
    let refused: Entry | undefined;
    const r = render((t) => {
      refused = call(t, 1, {
        id: "inv-x",
        title: "Sub-agent: helper",
        kind: "other",
        status: "in_progress",
        agent_subtask_id: "sub-x",
      });
      return [
        refused,
        settled(t, 2, refused, {
          status: "failed",
          output: INTERCEPT,
          hook_refusal: { hook: "g [r]" },
        }),
      ];
    });
    expect(r.body.querySelector(".subagent-card, [data-subtask]")).toBeNull();
    const card = shownRows(r.body).find((c) => c.dataset["title"] === "Sub-agent: helper");
    expect(launchNotices(card)).toEqual([NOTICE]);
    expect(r.body.querySelectorAll('.cp-notice[data-tone="danger"]')).toHaveLength(1);
  });

  it("draws a refused run launch carrying a workflow id as the ordinary card", () => {
    let refused: Entry | undefined;
    const r = render((t) => {
      refused = call(t, 1, {
        id: "wf-x",
        title: "Run Workflow",
        kind: "other",
        status: "in_progress",
        tool_name: "run_workflow",
      });
      return [
        refused,
        settled(t, 2, refused, {
          status: "failed",
          output: INTERCEPT,
          workflow_id: "wf_refused",
          hook_refusal: { hook: "g [r]" },
        }),
      ];
    });
    const card = shownRows(r.body).find((c) => c.dataset["title"] === "Run Workflow");
    expect(launchNotices(card)).toEqual([NOTICE]);
    expect(r.body.querySelectorAll('.cp-notice[data-tone="danger"]')).toHaveLength(1);
  });

  // Each host mounts first, the refusal lands on a later pass, and two more passes and a group toggle keep the one
  // ordinary card that names the hook.
  it.each([
    {
      name: "a delegate invocation",
      over: { title: "Sub-agent: helper", kind: "other" as const, agent_subtask_id: "sub-x" },
      result: {},
      host: ".subagent-card, [data-subtask]",
    },
    {
      name: "a run launch",
      over: {
        title: "Run Workflow",
        kind: "other" as const,
        tool_name: "run_workflow",
        workflow_id: "wf_refused",
      },
      result: { workflow_id: "wf_refused" },
      host: ".run-card",
    },
  ])(
    "re-mounts $name a later refusal reached as the ordinary card",
    async ({ over, result, host }) => {
      const turnID = "t-hf-remount-" + over.title.replaceAll(" ", "-");
      const launch = call(turnID, 1, { id: "host-x", status: "in_progress", ...over });
      const body = document.createElement("div");
      body.className = "turn-body";
      document.body.appendChild(body);
      hosts.push(body);
      const before = [launch, call(turnID, 2, { id: "cmd-a", title: "git status" })];
      buildAssistantBody(body, turnOf(turnID, before), CHAT_ID, true);
      expect(body.querySelector(host), "premise: the host card mounted").not.toBeNull();
      const refused = settled(turnID, 3, launch, {
        status: "failed",
        output: INTERCEPT,
        hook_refusal: { hook: "g [r]" },
        ...result,
      });
      const after = [...before, refused];
      // The store's republish of the settled call, which reaches a host that armed the call's signal.
      const sig = toolCallSigs.get(toolCallSigKey(CHAT_ID, turnID, "host-x"));
      if (sig !== undefined) {
        sig.value = { ...sig.peek(), ...(refused.payload as EntryToolResult) };
      }
      for (let pass = 0; pass < 3; pass++) {
        updateAssistantBody(body, turnOf(turnID, after), CHAT_ID, false);
      }
      expect(body.querySelector(host)).toBeNull();
      const cards = shownRows(body).filter((c) => c.dataset["title"] === over.title);
      expect(cards).toHaveLength(1);
      expect(launchNotices(cards[0])).toEqual([NOTICE]);
      const group = body.querySelector<HTMLElement>(".tool-group");
      if (group !== null) {
        await userEvent.click(header(group));
        await userEvent.click(header(group));
      }
      const again = [...body.querySelectorAll<HTMLElement>(".tool-call")].filter(
        (c) => c.dataset["title"] === over.title,
      );
      expect(again).toHaveLength(1);
      expect(launchNotices(again[0])).toEqual([NOTICE]);
      expect(body.querySelectorAll('.cp-notice[data-tone="danger"]')).toHaveLength(1);
    },
  );

  it("gives a run's card to a later launch once a hook refused the first mention", () => {
    const r = render((t) => {
      const first = call(t, 1, {
        id: "wf-refused",
        title: "Run Workflow",
        kind: "other",
        tool_name: "run_workflow",
      });
      const second = call(t, 3, { id: "wf-launch", title: "Run Workflow", kind: "other" });
      return [
        first,
        settled(t, 2, first, {
          status: "failed",
          output: INTERCEPT,
          workflow_id: "wf_shared",
          hook_refusal: { hook: "g [r]" },
        }),
        second,
        settled(t, 4, second, { status: "completed", workflow_id: "wf_shared" }),
      ];
    });
    expect(r.body.querySelectorAll(".run-card")).toHaveLength(1);
    const card = shownRows(r.body).find((c) => c.dataset["title"] === "Run Workflow");
    expect(launchNotices(card)).toEqual([NOTICE]);
  });

  it("marks no refusal on a command that exited non-zero", () => {
    let failed: Entry | undefined;
    const r = render((t) => {
      failed = call(t, 1, { id: "cmd-f", title: "go test", status: "in_progress" });
      return [
        failed,
        hook(t, 2, GUARDS[1].name, { source_path: GUARDS[1].file }),
        settled(t, 3, failed, { status: "failed", output: "Output:\n\n\nExit Code: 1\n" }),
      ];
    });
    const card = shownRows(r.body).find((c) => c.dataset["title"] === "go test");
    expect(card?.dataset["outcome"]).toBe("fail");
    expect(refusalLine(card)).toBeNull();
    expect(shownHookRows(r.body)).toHaveLength(0);
  });
});
