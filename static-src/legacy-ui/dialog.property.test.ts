import { describe, it, expect, beforeEach, afterEach, vi } from "vitest";
import fc from "fast-check";
import { createRoot, runWithOwner } from "@cplieger/reactive";

import { closeDialog, createDialog, openDialog, type DialogController } from "./dialog.js";
import { existingEngine } from "./dialog-engine.js";
import { topmostOpenDialog } from "./modal-host.js";
import {
  type World,
  explore,
  exploreOnce,
  firstFailure,
  isInvalidState,
  sentinelsOnce,
  type CloseKind,
  type Injection,
  type PlatformKind,
  type Scenario,
} from "./__test-helpers__/reentry.js";

// The re-entry property for one caller dialog driven by createDialog and the
// openDialog/closeDialog helpers. Its checks hold for every interleaving, so they need
// no model of what one meant; what depends on order is in the focused cases after it.

type Other = Exclude<PlatformKind, CloseKind | "showModal">;
type CbKind = "log" | "throw" | "none";

type Act =
  | { readonly k: "open" | "close" | "escape" | "backdrop" | "helperOpen" | "second" }
  | { readonly k: "helperClose"; readonly cb: CbKind }
  | { readonly k: "platformClose"; readonly kind: CloseKind }
  | { readonly k: "platformOpen" }
  | { readonly k: "platformOther"; readonly kind: Other }
  | { readonly k: "dispose" | "owner" };

type Step = Act | { readonly k: "settle" | "arm" | "focusOpener" };
type InjAct = Act | { readonly k: "focusProbe" | "throw" };

interface Case {
  readonly guard: "none" | "allow" | "refuse";
  readonly onCloseDisposes: boolean;
  readonly onCloseThrows: boolean;
  readonly closeOnBackdrop: boolean;
  readonly script: readonly Step[];
  readonly injections: readonly Injection<InjAct>[];
}

/** What a focused case reads back from its run. */
interface Outcome {
  /** Whether the dialog was open at the last quiescent point. */
  open: boolean;
  /** The closeDialog callbacks in the order they were called. */
  readonly delivered: number[];
  /** Where each closeDialog callback was first called: inside the case's "start" or "step <i>"
   *  entry, or "after" it, before the next quiescent point. */
  readonly calledIn: Map<number, string>;
  /** Whether the dialog was open when each closeDialog callback was first called. */
  readonly openAtCall: Map<number, boolean>;
  /** The onClose calls of the controller made last. */
  closes: number;
  /** Whether the engine held a controller at the last quiescent point. */
  attached: boolean;
  /** What each quiescent point saw: its label, the dialog open and fading, the callbacks the
   *  engine held and the calls made so far. */
  readonly points: {
    readonly at: string;
    readonly open: boolean;
    readonly leaving: boolean;
    readonly held: number;
    readonly called: number;
  }[];
  /** The callbacks the engine held right after each closeDialog call returned. */
  readonly heldAfterAsk: Map<number, number>;
  /** Opening beforetoggles the world refused, and those it refused inside a raw platform call. */
  refused: number;
  refusedInPlatform: number;
}

/** A controller the case made, with what its checks need. */
interface Instance {
  ctl: DialogController | undefined;
  /** A release was asked for, or its first realization threw. */
  ended: boolean;
  readonly disposeParent: () => void;
  /** The dialog was seen open since this controller's last onClose. */
  seenOpen: boolean;
  closes: number;
}

const CLOSERS: readonly CloseKind[] = ["form", "requestClose", "closeWatcher", "close"];
const OTHERS: readonly Other[] = [
  "show",
  "sameOpen",
  "addOpen",
  "removeOpen",
  "reopenModal",
  "reopenShow",
];

const actArb: fc.Arbitrary<Act> = fc.oneof(
  fc.constantFrom<Act>(
    { k: "open" },
    { k: "close" },
    { k: "escape" },
    { k: "backdrop" },
    { k: "helperOpen" },
    { k: "second" },
    { k: "platformOpen" },
    { k: "dispose" },
    { k: "owner" },
  ),
  fc.constantFrom<CbKind>("log", "throw", "none").map((cb): Act => ({ k: "helperClose", cb })),
  fc.constantFrom(...CLOSERS).map((kind): Act => ({ k: "platformClose", kind })),
  fc.constantFrom(...OTHERS).map((kind): Act => ({ k: "platformOther", kind })),
);

const stepArb: fc.Arbitrary<Step> = fc.oneof(
  { weight: 4, arbitrary: actArb },
  {
    weight: 2,
    arbitrary: fc.constantFrom<Step>({ k: "settle" }, { k: "arm" }, { k: "focusOpener" }),
  },
);

const injArb: fc.Arbitrary<InjAct> = fc.oneof(
  { weight: 5, arbitrary: actArb },
  { weight: 1, arbitrary: fc.constantFrom<InjAct>({ k: "focusProbe" }, { k: "throw" }) },
);

const caseArb: fc.Arbitrary<Case> = fc.record({
  guard: fc.constantFrom("none", "allow", "refuse"),
  onCloseDisposes: fc.boolean(),
  onCloseThrows: fc.oneof(
    { weight: 4, arbitrary: fc.constant(false) },
    { weight: 1, arbitrary: fc.constant(true) },
  ),
  closeOnBackdrop: fc.boolean(),
  script: fc.array(stepArb, { minLength: 1, maxLength: 8 }),
  injections: fc.array(
    fc.record({
      at: fc.nat({ max: 400 }),
      actions: fc.array(injArb, { minLength: 1, maxLength: 2 }),
    }),
    { maxLength: 2 },
  ),
});

/** Whether the current reactive owner, if any, still accepts a new root. */
function canOwn(): boolean {
  try {
    createRoot((dispose) => {
      dispose();
    });
    return true;
  } catch {
    return false;
  }
}

function isOwnerClosing(error: unknown): boolean {
  return error instanceof Error && error.message.includes("under an owner that is being disposed");
}

/**
 * One case on one dialog. `refuseOpens` makes a world that cancels the `beforetoggle` of
 * every open: no marotte code does that (dialog-premises.node.test.ts), so only the focused
 * cases use it. `out` is filled as the run goes.
 */
function dialogScenario(
  w: World,
  c: Case,
  refuseOpens: boolean,
  out: Outcome,
): Scenario<Step | InjAct> {
  let failure: string | null = null;
  const fail = (why: string): void => {
    failure ??= why;
  };
  let where = "start";
  let steps = 0;
  let cbSeq = 0;
  let platformDepth = 0;
  const cbCalls = new Map<number, number>();
  // A released controller's cleanup takes its class away at the release's pass: until the
  // next quiescent point that removal is admissible after an injection.
  let releasedSinceQuiet = false;
  // The controller made last, and what the last quiescent point saw of it.
  let inst: Instance | null = null;
  let last: { readonly inst: Instance | null; readonly open: boolean; readonly closes: number } = {
    inst: null,
    open: false,
    closes: 0,
  };

  const opener = w.probe("opener", "button");
  const elsewhere = w.probe("elsewhere", "button");
  const dialog = w.probe("dialog", "dialog") as HTMLDialogElement;
  const form = document.createElement("form");
  form.method = "dialog";
  form.append(w.probe("inner", "button"));
  dialog.append(form);
  w.quiet(() => {
    document.body.append(opener, elsewhere, dialog);
  });
  w.openPopover();
  if (refuseOpens) {
    // Added after the world's own listener, so the hit of each opening beforetoggle runs first.
    w.ownListen(
      document,
      "beforetoggle",
      (e) => {
        if (e.target === dialog && (e as ToggleEvent).newState === "open") {
          e.preventDefault();
          out.refused++;
          if (platformDepth > 0) {
            out.refusedInPlatform++;
          }
        }
      },
      true,
    );
  }
  // An open is seen at every hit and quiescent point: no open goes without one.
  w.onHit = () => {
    if (dialog.open && inst !== null) {
      inst.seenOpen = true;
    }
  };
  w.admit = (wr) => {
    if (!releasedSinceQuiet || wr.el !== dialog || wr.name !== "class") {
      return undefined;
    }
    const before = new Set((wr.old ?? "").split(/\s+/).filter((t) => t !== ""));
    const after = new Set((wr.value ?? "").split(/\s+/).filter((t) => t !== ""));
    const removed = [...before].filter((t) => !after.has(t));
    const added = [...after].filter((t) => !before.has(t));
    return removed.length === 1 && removed[0] === "uip-dialog" && added.length === 0
      ? true
      : undefined;
  };
  w.quiet(() => {
    opener.focus();
  });

  const attached = (): boolean => (existingEngine(dialog)?.state.facet ?? null) !== null;

  /** A controller's open(): an InvalidStateError exactly when its release was asked before
   *  the call (a release that code inside the call reaches comes after it). */
  const openOf = (me: Instance, ctl: DialogController): void => {
    const ended = me.ended;
    try {
      ctl.open();
    } catch (error) {
      if (!isInvalidState(error)) {
        throw error;
      }
      if (!ended) {
        fail("open() of a live controller threw an InvalidStateError");
      }
      return;
    }
    if (ended) {
      fail("open() of a released controller did not throw");
    }
  };

  const release = (target: Instance, how: "dispose" | "owner"): void => {
    // The page disposes only a controller createDialog has returned to it.
    if (target !== inst || (how === "dispose" && target.ctl === undefined)) {
      return;
    }
    releasedSinceQuiet = true;
    const held = attached();
    w.entry(null, () => {
      target.ended = true;
      if (how === "dispose") {
        target.ctl?.dispose();
      } else {
        target.disposeParent();
      }
    });
    // A release ends an attached controller before it returns, unless code it reached made a newer one.
    if (held && inst === target && attached()) {
      fail(`a release by ${how} left the controller attached`);
    }
    // Everything the ended controller offers is refused, and changes nothing.
    const view = (): string =>
      `open=${String(dialog.open)} class="${dialog.className}" timers=${vi.getTimerCount().toString()}`;
    const unchanged = (what: string, fn: () => void): void => {
      const before = view();
      w.entry(null, fn);
      const after = view();
      if (after !== before) {
        fail(`a ${what} after release changed the dialog: ${before} -> ${after}`);
      }
    };
    const ctl = target.ctl;
    if (ctl !== undefined) {
      unchanged("refused open()", () => {
        openOf(target, ctl);
      });
      unchanged("close()", () => {
        ctl.close();
      });
    }
    // With no newer controller, the dismissals reach only the ended one.
    const run =
      inst === target ? unchanged : (_what: string, fn: () => void): void => w.entry(null, fn);
    run("Escape", () => dialog.dispatchEvent(new Event("cancel", { cancelable: true })));
    run("backdrop press", backdropPress);
  };

  const create = (): void => {
    const [disposeParent, parent] = createRoot((d, o) => [d, o] as const);
    const me: Instance = {
      ctl: undefined,
      ended: false,
      disposeParent,
      seenOpen: dialog.open,
      closes: 0,
    };
    const canDismiss =
      c.guard === "none"
        ? undefined
        : (): boolean => {
            w.hit("canDismiss");
            return c.guard === "allow";
          };
    const onClose = (): void => {
      me.closes++;
      if (me.ended) {
        fail("onClose after its controller's release was asked");
      }
      if (dialog.open) {
        fail("onClose while the dialog is open");
      }
      if (!me.seenOpen) {
        fail("onClose with no open since the last one");
      }
      me.seenOpen = false;
      w.hit("onClose");
      // The page holds its controller only once createDialog has returned it.
      if (c.onCloseDisposes && me.ctl !== undefined) {
        w.newTarget();
        release(me, "dispose");
      }
      if (c.onCloseThrows) {
        throw w.sentinel();
      }
    };
    // Current from its first setup hit, so a release at one reaches it.
    const previous = inst;
    inst = me;
    const taken = attached();
    try {
      me.ctl = runWithOwner(parent, () =>
        createDialog(dialog, {
          closeOnBackdrop: c.closeOnBackdrop,
          onClose,
          ...(canDismiss === undefined ? {} : { canDismiss }),
        }),
      );
    } catch (error) {
      if (isInvalidState(error)) {
        // A controller was attached already: nothing was acquired.
        inst = previous;
        if (!taken) {
          fail("createDialog refused a dialog that has no controller");
        }
        return;
      }
      if (!me.ended) {
        // Its first realization threw, and the teardown that started has run: its writes
        // and the realization's share the window, so nothing in it is judged.
        me.ended = true;
        releasedSinceQuiet = true;
        w.rolledBack();
        if (inst === me && attached()) {
          fail(`createDialog threw and kept its controller: ${String(error)}`);
        }
      }
      throw error;
    }
    if (taken) {
      fail("createDialog took a dialog that has a controller");
    }
    if (inst === me && !me.ended && !attached()) {
      fail("createDialog returned a controller the engine does not hold");
    }
  };

  const createUnderClosingOwner = (): void => {
    try {
      createDialog(dialog);
    } catch (error) {
      if (isOwnerClosing(error)) {
        return;
      }
      throw error;
    }
    fail("createDialog under a closing owner returned a controller");
  };

  const backdropPress = (): void => {
    dialog.dispatchEvent(new MouseEvent("mousedown", { bubbles: true }));
    dialog.dispatchEvent(new MouseEvent("mouseup", { bubbles: true }));
  };

  const helperCb = (kind: CbKind): { readonly id: number; readonly fn: () => void } | undefined => {
    if (kind === "none") {
      return undefined;
    }
    const id = ++cbSeq;
    const fn = (): void => {
      const n = (cbCalls.get(id) ?? 0) + 1;
      cbCalls.set(id, n);
      if (n > 1) {
        fail(`closeDialog callback ${id.toString()} called ${n.toString()} times`);
      } else {
        out.delivered.push(id);
        out.calledIn.set(id, where);
        out.openAtCall.set(id, dialog.open);
      }
      w.hit("closeDialogCallback");
      if (kind === "throw") {
        throw w.sentinel();
      }
    };
    return { id, fn };
  };

  const act = (a: Step | InjAct, injected: boolean): undefined => {
    if (injected) {
      perform(a);
    } else {
      where = `step ${(steps++).toString()}`;
      perform(a);
      where = `after ${where}`;
    }
    return undefined;
  };

  const perform = (a: Step | InjAct): void => {
    const ctl = inst?.ctl;
    switch (a.k) {
      case "settle":
        w.advance(400, null);
        return;
      case "arm":
        w.advance(0, null);
        return;
      case "focusOpener":
        w.entry(null, () => {
          opener.focus();
        });
        return;
      case "focusProbe":
        elsewhere.focus();
        return;
      case "throw":
        throw w.sentinel();
      case "open":
        if (inst !== null && ctl !== undefined) {
          const me = inst;
          w.entry(null, () => {
            openOf(me, ctl);
          });
        }
        return;
      case "close":
        if (ctl !== undefined) {
          w.entry(null, () => {
            ctl.close();
          });
        }
        return;
      case "escape":
        w.entry(null, () => dialog.dispatchEvent(new Event("cancel", { cancelable: true })));
        return;
      case "backdrop":
        w.entry(null, backdropPress);
        return;
      case "helperOpen":
        w.entry(null, () => {
          openDialog(dialog);
        });
        return;
      case "helperClose": {
        const cb = helperCb(a.cb);
        w.entry(null, () => {
          try {
            closeDialog(dialog, cb?.fn);
          } catch (error) {
            if (isInvalidState(error)) {
              fail("closeDialog threw an InvalidStateError");
            }
            throw error;
          }
          if (cb !== undefined) {
            out.heldAfterAsk.set(cb.id, existingEngine(dialog)?.outboxSize ?? 0);
          }
        });
        return;
      }
      case "second":
        // Code reached during an owner's disposal runs under that owner, where a binding
        // acquires nothing and createDialog throws.
        w.entry(null, canOwn() ? create : createUnderClosingOwner);
        return;
      case "platformClose":
      case "platformOther":
      case "platformOpen":
        platformDepth++;
        try {
          w.platform(dialog, a.k === "platformOpen" ? "showModal" : a.kind);
        } finally {
          platformDepth--;
        }
        return;
      case "dispose":
      case "owner":
        if (inst !== null) {
          release(inst, a.k);
        }
        return;
    }
  };

  return {
    start: () => {
      w.entry(null, create);
      where = "after start";
    },
    act,
    check: (at) => {
      if (dialog.open && inst !== null) {
        inst.seenOpen = true;
      }
      const engine = existingEngine(dialog);
      const holds = attached();
      const leaving = dialog.classList.contains("is-leaving");
      const shown = dialog.open ? (leaving ? "leaving" : "open") : "closed";
      const timers = vi.getTimerCount();
      out.open = dialog.open;
      out.closes = inst?.closes ?? 0;
      out.attached = holds;
      out.points.push({
        at,
        open: dialog.open,
        leaving,
        held: engine?.outboxSize ?? 0,
        called: out.delivered.length,
      });
      const closedUnseen =
        inst !== null &&
        last.inst === inst &&
        !inst.ended &&
        last.open &&
        !dialog.open &&
        inst.closes === last.closes;
      last = { inst, open: dialog.open, closes: inst?.closes ?? 0 };
      releasedSinceQuiet = false;
      return (
        (failure === null ? null : `${at}: ${failure}`) ??
        firstFailure(at, [
          [!leaving || dialog.open, "is-leaving on a closed dialog"],
          [
            engine === undefined || engine.state.phase === shown,
            `the engine holds ${String(engine?.state.phase)} while the browser shows ${shown}`,
          ],
          [
            dialog.classList.contains("uip-dialog") === holds,
            `uip-dialog with a controller held ${String(holds)}`,
          ],
          [
            dialog.querySelectorAll(":scope > .uip-visually-hidden").length ===
              (engine === undefined ? 0 : 2),
            "live regions from the library's first call on the dialog",
          ],
          [timers === (leaving ? 1 : 0), `${timers.toString()} timers while ${shown}`],
          [w.ledger.count(dialog, ["cancel"]) === (holds ? 1 : 0), "cancel listener"],
          [
            w.ledger.count(dialog, ["mousedown"]) === (holds && c.closeOnBackdrop ? 1 : 0),
            "backdrop mousedown listener",
          ],
          [
            w.ledger.count(dialog, ["mouseup"]) === (holds && c.closeOnBackdrop ? 1 : 0),
            "backdrop mouseup listener",
          ],
          [
            w.ledger.count(document, ["click", "keydown", "focusin", "cancel"]) === 0,
            "document listeners",
          ],
          [(topmostOpenDialog() === dialog) === dialog.open, "open rank"],
          [
            leaving || (engine?.outboxSize ?? 0) === 0,
            `${String(engine?.outboxSize)} closeDialog callbacks held while ${shown}`,
          ],
          [!closedUnseen, "a shown dialog closed under its live controller with no onClose"],
        ])
      );
    },
    // The engine reports showModal()'s InvalidStateError for an open it cannot make (a dialog
    // the page showed without a modal); the calls that must or must not throw are checked where
    // they are made.
    finish: () => failure ?? sentinelsOnce(w, isInvalidState),
    cleanup: () => {
      try {
        inst?.ctl?.dispose();
      } catch {
        // The case's own errors were already observed.
      }
      if (dialog.open) {
        dialog.close();
      }
    },
  };
}

function newOutcome(): Outcome {
  return {
    open: false,
    delivered: [],
    calledIn: new Map(),
    openAtCall: new Map(),
    closes: 0,
    attached: false,
    points: [],
    heldAfterAsk: new Map(),
    refused: 0,
    refusedInPlatform: 0,
  };
}

/** Run a case and read back what its real run did: once when every injection names its hit
 *  kind, else after a dry run that places the others on its trace. */
async function runDialog(
  c: Case,
  refuseOpens = false,
): Promise<Outcome & { readonly failure: string | null }> {
  let out = newOutcome();
  const pinned = c.injections.every((inj) => inj.hit !== undefined);
  const run = pinned ? exploreOnce : explore;
  const failure = await run((w: World) => {
    out = newOutcome();
    return dialogScenario(w, c, refuseOpens, out);
  }, c);
  return { ...out, failure };
}

const plain = {
  guard: "none",
  onCloseDisposes: false,
  onCloseThrows: false,
  closeOnBackdrop: false,
} as const;

beforeEach(() => {
  vi.useFakeTimers();
});

afterEach(() => {
  vi.useRealTimers();
  document.body.replaceChildren();
});

describe("dialog: re-entry property", () => {
  it("keeps the dialog and what it holds consistent through re-entry at every reaction point", async () => {
    await fc.assert(
      fc.asyncProperty(caseArb, async (c) => {
        expect((await runDialog(c)).failure).toBeNull();
      }),
      {
        numRuns: 150,
        // Interleavings found earlier, kept as inputs for the checks above. Each comment says
        // what the engine does in it; only the focused cases assert such an outcome.
        examples: [
          // An open() and a closeDialog() from the closing beforetoggle of the settle's
          // own close: the leave fades the dialog again.
          [
            {
              guard: "none",
              onCloseDisposes: false,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [{ k: "open" }, { k: "close" }, { k: "settle" }],
              injections: [
                {
                  at: 0,
                  hit: "beforetoggle:closed@dialog",
                  actions: [{ k: "open" }, { k: "helperClose", cb: "log" }],
                },
              ],
            },
          ],
          // dispose() and a raw show() or showModal() from the beforetoggle of the
          // engine's own showModal(): the page's open stands.
          [
            {
              guard: "none",
              onCloseDisposes: false,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [{ k: "open" }],
              injections: [
                {
                  at: 0,
                  hit: "beforetoggle:open@dialog",
                  actions: [{ k: "dispose" }, { k: "platformOther", kind: "show" }],
                },
              ],
            },
          ],
          [
            {
              guard: "none",
              onCloseDisposes: false,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [{ k: "open" }],
              injections: [
                {
                  at: 0,
                  hit: "beforetoggle:open@dialog",
                  actions: [{ k: "dispose" }, { k: "platformOther", kind: "reopenModal" }],
                },
              ],
            },
          ],
          // A raw show() from the class removal of a rolled-back controller's teardown:
          // the dialog, with no controller, follows it open.
          [
            {
              guard: "none",
              onCloseDisposes: false,
              onCloseThrows: true,
              closeOnBackdrop: false,
              script: [{ k: "dispose" }],
              injections: [
                { at: 0, hit: "attr:class@dialog", actions: [{ k: "helperClose", cb: "throw" }] },
                {
                  at: 1,
                  hit: "attr:class@dialog",
                  actions: [{ k: "platformOther", kind: "show" }],
                },
              ],
            },
          ],
          // showModal() or show() from the dialog's own close toggle: adopted at the observer's microtask.
          [
            {
              guard: "none",
              onCloseDisposes: false,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [{ k: "platformOpen" }, { k: "platformClose", kind: "close" }],
              injections: [
                { at: 0, hit: "toggle:closed@dialog", actions: [{ k: "platformOpen" }] },
              ],
            },
          ],
          [
            {
              guard: "none",
              onCloseDisposes: false,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [{ k: "platformOpen" }, { k: "platformClose", kind: "form" }],
              injections: [
                {
                  at: 0,
                  hit: "toggle:closed@dialog",
                  actions: [{ k: "platformOther", kind: "show" }],
                },
              ],
            },
          ],
          // A callback error rolls the first realization back after a fade it started: its teardown is terminal.
          [
            {
              guard: "none",
              onCloseDisposes: false,
              onCloseThrows: true,
              closeOnBackdrop: false,
              script: [{ k: "platformOther", kind: "reopenModal" }],
              injections: [
                {
                  at: 0,
                  hit: "attr:class@dialog",
                  actions: [{ k: "helperClose", cb: "throw" }, { k: "platformOpen" }],
                },
                {
                  at: 0,
                  hit: "beforetoggle:open@dialog",
                  actions: [{ k: "helperOpen" }, { k: "helperClose", cb: "log" }],
                },
              ],
            },
          ],
          // A raw show() and a form close in the opening beforetoggle of the engine's own
          // showModal: that showModal opens the dialog again, so it ends open.
          [
            {
              guard: "none",
              onCloseDisposes: false,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [{ k: "open" }],
              injections: [
                {
                  at: 0,
                  hit: "beforetoggle:open@dialog",
                  actions: [{ k: "platformOther", kind: "reopenShow" }],
                },
                {
                  at: 0,
                  hit: "beforetoggle:closed@popover",
                  actions: [{ k: "platformClose", kind: "form" }],
                },
              ],
            },
          ],
          // A raw close and show() from canDismiss discards its answer.
          [
            {
              guard: "allow",
              onCloseDisposes: false,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [{ k: "platformOther", kind: "reopenShow" }],
              injections: [
                {
                  at: 0,
                  hit: "beforetoggle:closed@popover",
                  actions: [{ k: "platformClose", kind: "requestClose" }],
                },
                { at: 0, hit: "canDismiss", actions: [{ k: "platformOther", kind: "reopenShow" }] },
              ],
            },
          ],
          // A sentinel thrown while the platform reports an error is never reported again.
          [
            {
              guard: "none",
              onCloseDisposes: false,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [
                { k: "platformOther", kind: "reopenModal" },
                { k: "helperClose", cb: "throw" },
                { k: "platformClose", kind: "form" },
                { k: "open" },
                { k: "platformClose", kind: "form" },
              ],
              injections: [
                { at: 0, hit: "window-error", actions: [{ k: "focusProbe" }] },
                { at: 0, hit: "focus@elsewhere", actions: [{ k: "throw" }, { k: "focusProbe" }] },
              ],
            },
          ],
          // A second controller made inside a disposed one's close: the old cleanup's class removal is terminal.
          [
            {
              guard: "none",
              onCloseDisposes: false,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [
                { k: "platformOther", kind: "reopenModal" },
                { k: "dispose" },
                { k: "platformOther", kind: "reopenModal" },
              ],
              injections: [
                { at: 0, hit: "beforetoggle:closed@dialog", actions: [{ k: "second" }] },
              ],
            },
          ],

          // An open() from the beforetoggle of a raw showModal() made in a closeDialog
          // callback, then a form close: the page's close is the last edge, so it ends closed.
          [
            {
              guard: "none",
              onCloseDisposes: false,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [{ k: "helperClose", cb: "log" }, { k: "open" }],
              injections: [
                {
                  at: 0,
                  hit: "closeDialogCallback",
                  actions: [{ k: "platformOpen" }, { k: "platformClose", kind: "form" }],
                },
                { at: 0, hit: "beforetoggle:open@dialog", actions: [{ k: "open" }] },
              ],
            },
          ],
          // An attribute-only close and open during a fade, neither with a toggle event:
          // the removal closes the dialog with its callback and onClose, and an addition
          // inside a raw close's focus restoration reopens it.
          [
            {
              guard: "none",
              onCloseDisposes: false,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [
                { k: "open" },
                { k: "helperClose", cb: "log" },
                { k: "platformOther", kind: "removeOpen" },
              ],
              injections: [],
            },
          ],
          [
            {
              guard: "none",
              onCloseDisposes: false,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [{ k: "open" }, { k: "close" }, { k: "platformClose", kind: "close" }],
              injections: [
                {
                  at: 0,
                  hit: "focus@opener",
                  actions: [{ k: "platformOther", kind: "addOpen" }],
                },
              ],
            },
          ],
          // A same-value open write during a closeDialog fade, as a step and at the
          // leave's class write: the fade still closes the dialog and calls back.
          [
            {
              guard: "none",
              onCloseDisposes: false,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [
                { k: "helperOpen" },
                { k: "helperClose", cb: "log" },
                { k: "platformOther", kind: "sameOpen" },
                { k: "settle" },
              ],
              injections: [],
            },
          ],
          [
            {
              guard: "none",
              onCloseDisposes: false,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [{ k: "open" }, { k: "close" }, { k: "settle" }],
              injections: [
                {
                  at: 1,
                  hit: "attr:class@dialog",
                  actions: [{ k: "platformOther", kind: "sameOpen" }],
                },
              ],
            },
          ],
          // A raw close and showModal() from the focus restoration of the settle's own close: it ends open.
          [
            {
              guard: "none",
              onCloseDisposes: false,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [{ k: "open" }, { k: "close" }, { k: "settle" }],
              injections: [
                {
                  at: 0,
                  hit: "focus@opener",
                  actions: [{ k: "platformOther", kind: "reopenModal" }],
                },
              ],
            },
          ],
          // A form close and an open() in the focusing steps of the engine's own showModal: it ends open.
          [
            {
              guard: "none",
              onCloseDisposes: false,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [{ k: "open" }],
              injections: [
                {
                  at: 0,
                  hit: "focus@inner",
                  actions: [{ k: "platformClose", kind: "form" }, { k: "open" }],
                },
              ],
            },
          ],
          // G1: an open() from the focus restoration of a raw close keeps the dialog
          // open and wired, though onClose would dispose it.
          [
            {
              guard: "none",
              onCloseDisposes: true,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [{ k: "open" }, { k: "platformClose", kind: "close" }],
              injections: [{ at: 0, hit: "focus@opener", actions: [{ k: "open" }] }],
            },
          ],
          // G2: a dispose() there throws nothing and calls no throwing onClose.
          [
            {
              guard: "none",
              onCloseDisposes: false,
              onCloseThrows: true,
              closeOnBackdrop: false,
              script: [{ k: "open" }, { k: "platformClose", kind: "close" }, { k: "second" }],
              injections: [{ at: 0, hit: "focus@opener", actions: [{ k: "dispose" }] }],
            },
          ],
          // An owner a pending close's callback disposes while a new controller starts.
          [
            {
              guard: "none",
              onCloseDisposes: false,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [
                { k: "dispose" },
                { k: "helperOpen" },
                { k: "helperClose", cb: "log" },
                { k: "platformClose", kind: "close" },
              ],
              injections: [
                { at: 0, hit: "focus@opener", actions: [{ k: "second" }] },
                { at: 0, hit: "closeDialogCallback", actions: [{ k: "owner" }] },
              ],
            },
          ],
          // A dispose at the leave's is-leaving write arms no settle watcher after it.
          [
            {
              guard: "none",
              onCloseDisposes: false,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [{ k: "open" }, { k: "close" }],
              injections: [{ at: 1, hit: "attr:class@dialog", actions: [{ k: "dispose" }] }],
            },
          ],
          [
            {
              guard: "none",
              onCloseDisposes: false,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [{ k: "helperClose", cb: "log" }],
              injections: [
                {
                  at: 1,
                  hit: "attr:class@dialog",
                  actions: [{ k: "second" }, { k: "platformClose", kind: "form" }],
                },
                { at: 0, hit: "attr:class@dialog", actions: [{ k: "owner" }, { k: "open" }] },
              ],
            },
          ],
          [
            {
              guard: "none",
              onCloseDisposes: false,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [{ k: "owner" }, { k: "settle" }],
              injections: [{ at: 1, hit: "attr:class@dialog", actions: [{ k: "second" }] }],
            },
          ],
          [
            {
              guard: "none",
              onCloseDisposes: false,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [{ k: "open" }],
              injections: [
                {
                  at: 0,
                  hit: "attr:class@dialog",
                  actions: [{ k: "helperOpen" }, { k: "helperClose", cb: "throw" }],
                },
              ],
            },
          ],
          [
            {
              guard: "none",
              onCloseDisposes: false,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [{ k: "settle" }],
              injections: [
                {
                  at: 0,
                  hit: "attr:class@dialog",
                  actions: [{ k: "helperOpen" }, { k: "helperClose", cb: "log" }],
                },
              ],
            },
          ],
          [
            {
              guard: "none",
              onCloseDisposes: false,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [
                { k: "owner" },
                { k: "platformOpen" },
                { k: "helperClose", cb: "throw" },
                { k: "helperClose", cb: "log" },
              ],
              injections: [],
            },
          ],
          // A dismissal and a browser close inside the engine's own showModal, which then
          // writes open again: the close completed the leave, so the dialog ends closed.
          [
            {
              guard: "allow",
              onCloseDisposes: true,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [{ k: "open" }, { k: "platformClose", kind: "closeWatcher" }],
              injections: [
                {
                  at: 49,
                  actions: [{ k: "platformOpen" }, { k: "platformClose", kind: "closeWatcher" }],
                },
              ],
            },
          ],
          // A teardown inside the engine's own showModal whose open goes through cuts a
          // fade, even when the open's focus steps close the dialog again.
          [
            {
              guard: "none",
              onCloseDisposes: false,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [{ k: "open" }],
              injections: [
                {
                  at: 0,
                  hit: "beforetoggle:open@dialog",
                  actions: [{ k: "helperClose", cb: "log" }, { k: "dispose" }],
                },
              ],
            },
          ],
          [
            {
              guard: "none",
              onCloseDisposes: false,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [{ k: "open" }],
              injections: [
                {
                  at: 0,
                  hit: "beforetoggle:open@dialog",
                  actions: [{ k: "helperClose", cb: "log" }, { k: "dispose" }],
                },
                { at: 0, hit: "focus@inner", actions: [{ k: "platformClose", kind: "close" }] },
              ],
            },
          ],
          [
            {
              guard: "none",
              onCloseDisposes: false,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [{ k: "open" }],
              injections: [
                {
                  at: 0,
                  hit: "beforetoggle:open@dialog",
                  actions: [{ k: "helperClose", cb: "log" }, { k: "dispose" }],
                },
                { at: 0, hit: "focus@inner", actions: [{ k: "platformClose", kind: "form" }] },
              ],
            },
          ],
          // A page reopen after the engine's own superseded open write stands, and a
          // reopen before it drops the fade's callbacks.
          [
            {
              guard: "none",
              onCloseDisposes: false,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [{ k: "open" }],
              injections: [
                {
                  at: 0,
                  hit: "beforetoggle:open@dialog",
                  actions: [
                    { k: "close" },
                    { k: "platformOpen" },
                    { k: "platformClose", kind: "close" },
                  ],
                },
                {
                  at: 1,
                  hit: "focus@inner",
                  actions: [{ k: "platformOther", kind: "reopenModal" }],
                },
              ],
            },
          ],
          [
            {
              guard: "none",
              onCloseDisposes: false,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [{ k: "open" }],
              injections: [
                {
                  at: 0,
                  hit: "beforetoggle:open@dialog",
                  actions: [
                    { k: "helperClose", cb: "log" },
                    { k: "platformOpen" },
                    { k: "platformClose", kind: "close" },
                  ],
                },
                {
                  at: 0,
                  hit: "focus@inner",
                  actions: [{ k: "platformOther", kind: "reopenModal" }],
                },
              ],
            },
          ],
          // The same reopens, then a page close in the engine's own showModal's focus
          // steps: the reopen before the own write still dropped the fade's callbacks.
          [
            {
              guard: "none",
              onCloseDisposes: false,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [{ k: "open" }],
              injections: [
                {
                  at: 0,
                  hit: "beforetoggle:open@dialog",
                  actions: [
                    { k: "helperClose", cb: "log" },
                    { k: "platformOpen" },
                    { k: "platformClose", kind: "close" },
                    { k: "platformOpen" },
                    { k: "platformClose", kind: "close" },
                  ],
                },
                { at: 2, hit: "focus@inner", actions: [{ k: "platformClose", kind: "close" }] },
              ],
            },
          ],
          [
            {
              guard: "none",
              onCloseDisposes: false,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [{ k: "open" }],
              injections: [
                {
                  at: 0,
                  hit: "beforetoggle:open@dialog",
                  actions: [
                    { k: "helperClose", cb: "log" },
                    { k: "platformOpen" },
                    { k: "platformClose", kind: "close" },
                  ],
                },
                {
                  at: 0,
                  hit: "focus@inner",
                  actions: [{ k: "platformOther", kind: "reopenModal" }],
                },
                { at: 2, hit: "focus@inner", actions: [{ k: "platformClose", kind: "close" }] },
              ],
            },
          ],
          // A dispose() in the focus steps of a page showModal(), then a page close and
          // show() in the dispose's own beforetoggle: the dispose's close removes `open`
          // after its listeners, so the dialog ends closed.
          [
            {
              guard: "none",
              onCloseDisposes: false,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [
                { k: "helperClose", cb: "log" },
                { k: "platformOpen" },
                { k: "helperClose", cb: "log" },
              ],
              injections: [
                { at: 0, hit: "focus@inner", actions: [{ k: "dispose" }] },
                {
                  at: 0,
                  hit: "beforetoggle:closed@dialog",
                  actions: [
                    { k: "platformOther", kind: "removeOpen" },
                    { k: "platformOther", kind: "show" },
                  ],
                },
              ],
            },
          ],
          // A native showModal() and a closeDialog() from the beforetoggle of the engine's own
          // showModal(), then a raw removal of `open` while the native one hides the popover:
          // the engine's showModal still writes `open` after them, and the engine closes it again.
          [
            {
              guard: "none",
              onCloseDisposes: false,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [{ k: "open" }, { k: "platformOther", kind: "show" }],
              injections: [
                {
                  at: 0,
                  hit: "beforetoggle:open@dialog",
                  actions: [{ k: "platformOpen" }, { k: "helperClose", cb: "log" }],
                },
                {
                  at: 0,
                  hit: "beforetoggle:closed@popover",
                  actions: [{ k: "platformOther", kind: "removeOpen" }],
                },
              ],
            },
          ],
          // A raw `open` and its removal in the engine's own showModal's beforetoggle:
          // neither is a toggle, so the showModal writes `open` after them and it ends open.
          [
            {
              guard: "none",
              onCloseDisposes: false,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [{ k: "open" }],
              injections: [
                {
                  at: 0,
                  hit: "beforetoggle:open@dialog",
                  actions: [
                    { k: "platformOther", kind: "addOpen" },
                    { k: "platformOther", kind: "removeOpen" },
                  ],
                },
              ],
            },
          ],
          // A raw show() and close in the engine's own showModal's beforetoggle, the close's
          // `open` removed by hand in its own beforetoggle: the showModal is still to write
          // `open` while the close's toggle is on top of it, and the dialog ends open.
          [
            {
              guard: "none",
              onCloseDisposes: false,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [{ k: "open" }],
              injections: [
                {
                  at: 0,
                  hit: "beforetoggle:open@dialog",
                  actions: [
                    { k: "platformOther", kind: "show" },
                    { k: "platformClose", kind: "close" },
                  ],
                },
                {
                  at: 0,
                  hit: "beforetoggle:closed@dialog",
                  actions: [{ k: "platformOther", kind: "removeOpen" }],
                },
              ],
            },
          ],
          // An open and an unshown leave from the controller's first class write: the
          // leave closes at once, and its callback shows the dialog again.
          [
            {
              guard: "none",
              onCloseDisposes: false,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [{ k: "helperClose", cb: "log" }],
              injections: [
                {
                  at: 0,
                  hit: "attr:class@dialog",
                  actions: [{ k: "helperOpen" }, { k: "helperClose", cb: "log" }],
                },
                {
                  at: 0,
                  hit: "closeDialogCallback",
                  actions: [{ k: "platformOther", kind: "show" }, { k: "open" }],
                },
              ],
            },
          ],
        ],
      },
    );
  }, 60000);
});

describe("dialog: closeDialog callbacks and onClose in order", () => {
  it("calls each callback of a completed fade once, in order, when onClose reopens the dialog", async () => {
    const out = await runDialog({
      ...plain,
      script: [
        { k: "open" },
        { k: "helperClose", cb: "log" },
        { k: "helperClose", cb: "log" },
        { k: "settle" },
      ],
      injections: [{ at: 0, hit: "onClose", actions: [{ k: "helperOpen" }] }],
    });
    expect(out.failure).toBeNull();
    const asked = out.points.find((p) => p.at.startsWith("step 2 "));
    expect(asked).toMatchObject({ open: true, leaving: true, held: 2, called: 0 });
    expect(out.closes).toBe(1);
    expect(out.delivered).toEqual([1, 2]);
    expect(out.calledIn.get(1)).toBe("step 3");
    expect(out.calledIn.get(2)).toBe("step 3");
    expect(out.open).toBe(true);
  });

  it("drops the callbacks of a fade that a reopen cancels before it completes", async () => {
    const out = await runDialog({
      ...plain,
      script: [
        { k: "open" },
        { k: "helperClose", cb: "log" },
        { k: "helperClose", cb: "log" },
        { k: "open" },
        { k: "close" },
        { k: "settle" },
      ],
      injections: [],
    });
    expect(out.failure).toBeNull();
    const asked = out.points.find((p) => p.at.startsWith("step 2 "));
    expect(asked).toMatchObject({ open: true, leaving: true, held: 2, called: 0 });
    expect(out.delivered).toEqual([]);
    expect(out.closes).toBe(1);
    expect(out.open).toBe(false);
  });

  // Seed -175801058: a throwing closeDialog() callback from the first controller's first class
  // write rolls it back, and the page calls show() and throws from that teardown's class
  // removal. The release comes before the page's open, which stands.
  it("keeps the page's open from the teardown of a controller its first realization rolled back", async () => {
    const out = await runDialog({
      ...plain,
      script: [],
      injections: [
        { at: 0, hit: "attr:class@dialog", actions: [{ k: "helperClose", cb: "throw" }] },
        {
          at: 1,
          hit: "attr:class@dialog",
          actions: [{ k: "platformOther", kind: "show" }, { k: "throw" }],
        },
      ],
    });
    expect(out.failure).toBeNull();
    expect(out.open).toBe(true);
  });

  // Seed 20658018: a throwing closeDialog() callback and a raw showModal() from the first
  // controller's first class write roll it back, and the page calls closeDialog() and closes
  // the form from the closing beforetoggle of that teardown. The release comes first, so that
  // callback waits for the form's close and is called once, with the dialog closed.
  it("calls a closeDialog callback made in a rolled-back controller's teardown once", async () => {
    const out = await runDialog({
      ...plain,
      script: [],
      injections: [
        {
          at: 0,
          hit: "attr:class@dialog",
          actions: [{ k: "helperClose", cb: "throw" }, { k: "platformOpen" }],
        },
        {
          at: 0,
          hit: "beforetoggle:closed@dialog",
          actions: [
            { k: "helperClose", cb: "log" },
            { k: "platformClose", kind: "form" },
          ],
        },
      ],
    });
    expect(out.failure).toBeNull();
    expect(out.delivered).toEqual([1, 2]);
    expect(out.openAtCall.get(2)).toBe(false);
  });

  // Seed 340952245: after the owner's release and a raw showModal(), a second controller's
  // first realization takes the dialog as shown, and a form close from its class write calls
  // its onClose, which would dispose it. createDialog has not returned the controller yet, so
  // there is nothing to dispose: the controller stays attached.
  it("keeps a controller whose onClose runs before createDialog returns it", async () => {
    const out = await runDialog({
      ...plain,
      onCloseDisposes: true,
      script: [{ k: "owner" }, { k: "platformOpen" }, { k: "second" }],
      injections: [
        { at: 2, hit: "attr:class@dialog", actions: [{ k: "platformClose", kind: "form" }] },
      ],
    });
    expect(out.failure).toBeNull();
    expect(out.open).toBe(false);
    expect(out.closes).toBe(1);
    expect(out.attached).toBe(true);
  });
});

// A world that cancels the beforetoggle of every open. No marotte code does that
// (dialog-premises.node.test.ts), so these shapes are not generated: each is a focused case.
describe("dialog: opens the world refuses", () => {
  it("gives an open the world cancels no rank and leaves the dialog closed", async () => {
    const out = await runDialog({ ...plain, script: [{ k: "open" }], injections: [] }, true);
    expect(out.failure).toBeNull();
    expect(out.refused).toBeGreaterThan(0);
    expect(out.open).toBe(false);
  });

  // A closeDialog() and a dispose() from the beforetoggle of an open the page then refuses.
  it("runs a closeDialog callback whose leave a dispose inside a refused open did not cut", async () => {
    const out = await runDialog(
      {
        ...plain,
        script: [{ k: "open" }, { k: "platformOther", kind: "show" }],
        injections: [
          { at: 0, hit: "attr:class@dialog", actions: [{ k: "platformOpen" }] },
          {
            at: 1,
            hit: "beforetoggle:open@dialog",
            actions: [{ k: "helperClose", cb: "log" }, { k: "dispose" }],
          },
        ],
      },
      true,
    );
    expect(out.failure).toBeNull();
    expect(out.delivered).toEqual([1]);
  });

  // A closeDialog() and a raw `open` from the beforetoggle of the engine's own showModal(),
  // which the world refuses: the page's open stands, so the leave fades it, and the callback
  // waits for the fade.
  it("calls the callback of a leave asked inside a refused open only once its fade ends", async () => {
    const out = await runDialog(
      {
        ...plain,
        script: [{ k: "open" }, { k: "settle" }],
        injections: [
          {
            at: 0,
            hit: "beforetoggle:open@dialog",
            actions: [
              { k: "helperClose", cb: "log" },
              { k: "platformOther", kind: "addOpen" },
            ],
          },
        ],
      },
      true,
    );
    expect(out.failure).toBeNull();
    const faded = out.points.find((p) => p.at.startsWith("step 0 "));
    expect(faded).toMatchObject({ open: true, leaving: true, called: 0 });
    expect(out.delivered).toEqual([1]);
    expect(out.calledIn.get(1)).toBe("step 1");
    expect(out.openAtCall.get(1)).toBe(false);
    expect(out.open).toBe(false);
  });

  // A closeDialog() and a raw `open` from the beforetoggle of an open the page then refuses, and a
  // dispose() at that `open` write: the page's open stands, so the dispose cut a fade and the
  // callback is dropped.
  it("drops a closeDialog callback whose fade a dispose cut inside an open the page refuses", async () => {
    const out = await runDialog(
      {
        ...plain,
        script: [{ k: "open" }],
        injections: [
          {
            at: 0,
            hit: "beforetoggle:open@dialog",
            actions: [
              { k: "helperClose", cb: "log" },
              { k: "platformOther", kind: "addOpen" },
            ],
          },
          { at: 0, hit: "attr:open@dialog", actions: [{ k: "dispose" }] },
        ],
      },
      true,
    );
    expect(out.failure).toBeNull();
    expect(out.delivered).toEqual([]);
    expect(out.open).toBe(false);
  });

  // An openDialog() and a closeDialog() from the closing beforetoggle of the settle's close, and
  // a dispose() at that close's `open` removal. The engine is in its own close, not its
  // showModal, so the dispose cuts the leave at once and drops the callback.
  it("drops a closeDialog callback a dispose cuts inside the engine's own close", async () => {
    const out = await runDialog(
      {
        ...plain,
        script: [{ k: "platformOther", kind: "addOpen" }, { k: "close" }, { k: "settle" }],
        injections: [
          {
            at: 0,
            hit: "beforetoggle:closed@dialog",
            actions: [{ k: "helperOpen" }, { k: "helperClose", cb: "log" }],
          },
          { at: 1, hit: "attr:open@dialog", actions: [{ k: "dispose" }] },
        ],
      },
      true,
    );
    expect(out.failure).toBeNull();
    expect(out.delivered).toEqual([]);
  });

  // A raw showModal() nested in the beforetoggle of the engine's own showModal(), and from the
  // nested one's beforetoggle a closeDialog(), a dispose() and an openDialog() before the world
  // refuses them: the reopen supersedes the leave, so its callback is never called.
  it("drops the callback of a leave a reopen superseded inside refused opens", async () => {
    const out = await runDialog(
      {
        ...plain,
        script: [{ k: "open" }, { k: "settle" }],
        injections: [
          { at: 0, hit: "beforetoggle:open@dialog", actions: [{ k: "platformOpen" }] },
          {
            at: 1,
            hit: "beforetoggle:open@dialog",
            actions: [{ k: "helperClose", cb: "log" }, { k: "dispose" }, { k: "helperOpen" }],
          },
        ],
      },
      true,
    );
    expect(out.failure).toBeNull();
    expect(out.heldAfterAsk.get(1)).toBe(1);
    expect(out.delivered).toEqual([]);
    expect(out.open).toBe(false);
  });

  // A raw `open`, then a close watcher's close, whose `cancel` the controller turns into a leave;
  // at that leave's is-leaving write a raw removal of `open` and an openDialog() restart the
  // engine's showModal inside the raw close, and the world refuses it. The page's close is the
  // newest edge.
  it("ends closed when the engine's showModal restarts inside a raw close the world follows", async () => {
    const out = await runDialog(
      {
        ...plain,
        script: [
          { k: "platformOther", kind: "addOpen" },
          { k: "platformClose", kind: "closeWatcher" },
        ],
        injections: [
          {
            at: 1,
            hit: "attr:class@dialog",
            actions: [{ k: "platformOther", kind: "removeOpen" }, { k: "helperOpen" }],
          },
        ],
      },
      true,
    );
    expect(out.failure).toBeNull();
    expect(out.refusedInPlatform).toBeGreaterThan(0);
    expect(out.open).toBe(false);
  });

  // Seed 275208621: the page's raw showModal() from the first class write is refused, and an
  // openDialog() and a closeDialog() from its opening beforetoggle ask for the leave of a
  // dialog that never shows. That leave has nothing to fade, so the callback runs inside that
  // entry, with the dialog closed, and the dialog stays closed.
  it("runs a closeDialog callback inside the entry that asks for a leave of an open the world refuses", async () => {
    const out = await runDialog(
      {
        ...plain,
        script: [{ k: "open" }, { k: "platformClose", kind: "form" }],
        injections: [
          {
            at: 0,
            hit: "attr:class@dialog",
            actions: [{ k: "platformOpen" }, { k: "platformClose", kind: "form" }],
          },
          {
            at: 0,
            hit: "beforetoggle:open@dialog",
            actions: [{ k: "helperOpen" }, { k: "helperClose", cb: "log" }],
          },
        ],
      },
      true,
    );
    expect(out.failure).toBeNull();
    expect(out.delivered).toEqual([1]);
    expect(out.calledIn.get(1)).toBe("start");
    expect(out.openAtCall.get(1)).toBe(false);
    expect(out.open).toBe(false);
  });
});
