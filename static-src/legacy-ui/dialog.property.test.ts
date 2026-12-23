import { describe, it, expect, beforeEach, afterEach, vi } from "vitest";
import fc from "fast-check";
import { createRoot, runWithOwner } from "@cplieger/reactive";

import { closeDialog, createDialog, openDialog, type DialogController } from "./dialog.js";
import { existingEngine } from "./dialog-engine.js";
import { topmostOpenDialog } from "./modal-host.js";
import {
  World,
  isInvalidState,
  sentinelsOnce,
  type CloseKind,
  type PlatformKind,
} from "./__test-helpers__/reentry.js";

// The re-entry property for one caller dialog driven by createDialog and the
// openDialog/closeDialog helpers. The reference model below is written from the
// documented contracts alone: every entry commits its intent at once, a
// browser open or close is an edge taken the moment the platform makes it, a
// dismissal's guard answer counts only when nothing changed while it ran, and
// dispose ends the controller at once. At every quiescent point the dialog's
// DOM and the resources it holds must be what the model's state implies.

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
  readonly cancelWorld: boolean;
  readonly onCloseDisposes: boolean;
  readonly onCloseThrows: boolean;
  readonly closeOnBackdrop: boolean;
  readonly script: readonly Step[];
  readonly injections: readonly {
    readonly at: number;
    readonly hit?: string;
    readonly actions: readonly InjAct[];
  }[];
}

type Ev =
  | { readonly t: "open"; readonly by: "ctl" | "helper"; readonly dead?: true }
  | { readonly t: "close"; readonly shown: boolean; readonly dead?: true }
  | { readonly t: "helperClose"; readonly cb: number | null; readonly shown: boolean }
  | { readonly t: "cancel" | "backdrop"; readonly shown: boolean }
  | { readonly t: "settle" | "release" | "second" }
  /** The error the controller's first realization threw released it here, after that
   *  realization converged: the moment the engine dropped the controller. */
  | { readonly t: "rollback" }
  | { readonly t: "guard-start" | "guard-throw" }
  | { readonly t: "guard-end"; readonly answer: boolean; readonly shown: boolean }
  /** A closeDialog callback ran: for an unshown leave, the close of its cycle has completed. */
  | { readonly t: "delivered"; readonly cb: number }
  /** The world cancelled the `beforetoggle` of a showModal() the page did not make. */
  | { readonly t: "refused"; readonly open: boolean }
  /** The engine's own showModal() reached its `beforetoggle` in a world that refuses every open. */
  | { readonly t: "attempt" }
  | {
      readonly t: "edge";
      readonly open: boolean;
      readonly opening: boolean;
      readonly closing: boolean;
    };

type Phase = "open" | "leaving" | "closed";

interface Cb {
  readonly id: number;
  readonly cycle: number;
  /** "closed": the close of its cycle completed. "dropped": the engine let it go uncalled, since a
   *  release cut the fade it waited for. */
  state: "waiting" | "closed" | "dropped";
  /** The order its close completed in: callbacks are delivered in this order. */
  rank: number;
}

function waits(cb: Cb, cycle: number): boolean {
  return cb.cycle === cycle && cb.state === "waiting";
}

/** The reference model: the engine's state, the controller facet and the waiters. */
class Model {
  phase: Phase = "closed";
  cycle = 0;
  rev = 0;
  facet = false;
  ended = false;
  expectInvalid = 0;
  unshown = false;
  /** A page close made while an open is under way, which writes `open` before the next
   *  microtask: the engine folds it closed at its next call, else as a reopen. */
  closePending = false;
  /** The world will cancel the engine's showModal: its `beforetoggle` listeners run
   *  first, and what they do before the refusal stands. */
  refusing = false;
  /** The engine's own showModal is in the `beforetoggle` the world refuses: a release there
   *  closes at once, and whether it cut a fade is decided when the call ends. */
  attempting = false;
  /** The callbacks the releases inside that showModal found waiting: dropped only if the
   *  open goes through after all, which the page decides by opening it before the refusal. */
  uncut: number[] | null = null;
  /** Shown-to-closed changes of the attached facet: at most one onClose each. */
  closes = 0;
  private ranks = 0;
  cbs: Cb[] = [];
  private pending: { rev: number; dismissible: boolean }[] = [];

  constructor(private readonly c: Case) {}

  private set(phase: Phase, cycleUp: boolean): void {
    if (phase === this.phase && !cycleUp) {
      return;
    }
    if (phase === "closed" && this.phase !== "closed" && this.facet && !this.ended) {
      this.closes++;
    }
    this.unshown = false;
    this.phase = phase;
    if (cycleUp) {
      this.cycle++;
    }
    this.rev++;
    if (phase === "closed") {
      for (const cb of this.cbs) {
        if (waits(cb, this.cycle)) {
          cb.state = "closed";
          cb.rank = ++this.ranks;
        }
      }
    }
  }

  /** The callbacks the engine still holds: those of the current cycle, until it closes. */
  undelivered(): number {
    return this.phase === "closed" ? 0 : this.cbs.filter((cb) => waits(cb, this.cycle)).length;
  }

  private engineOpen(): void {
    if (this.phase === "closed") {
      this.set("open", true);
      this.refusing = this.c.cancelWorld;
    } else if (this.phase === "leaving") {
      this.set("open", true);
    }
  }

  /** A leave asked for while the element is neither open nor being opened fades
   *  only if the page opens it before the leave is realized (an open edge). */
  private leave(shown: boolean): void {
    this.set("leaving", false);
    this.unshown = !shown;
  }

  /** At a quiescent point: an unshown leave no open edge reached had nothing to fade. */
  resolve(open: boolean): void {
    this.refusing = false;
    this.attempting = false;
    this.uncut = null;
    if (this.closePending && open) {
      // The open under way was the engine's own call, which the platform completed.
      this.closePending = false;
      this.set("open", true);
    }
    this.commitClose();
    if (this.phase === "leaving" && this.unshown) {
      this.set("closed", false);
    }
  }

  private dismissible(): boolean {
    return this.facet && !this.ended && this.phase === "open";
  }

  private dismiss(shown: boolean): void {
    if (!this.dismissible()) {
      return;
    }
    if (this.c.guard === "none") {
      this.leave(shown);
    }
  }

  private commitClose(): void {
    if (this.closePending) {
      this.closePending = false;
      this.set("closed", false);
    }
  }

  apply(ev: Ev): void {
    if (ev.t !== "edge" && ev.t !== "attempt") {
      this.commitClose();
    }
    switch (ev.t) {
      case "open":
        if (ev.dead === true || (ev.by === "ctl" && this.ended)) {
          this.expectInvalid++;
        } else {
          this.engineOpen();
        }
        return;
      case "close":
        if (ev.dead !== true && !this.ended && this.phase === "open") {
          this.leave(ev.shown);
        }
        return;
      case "helperClose":
        if (ev.cb !== null) {
          const closed = this.phase === "closed";
          this.cbs.push({
            id: ev.cb,
            cycle: this.cycle,
            state: closed ? "closed" : "waiting",
            rank: closed ? ++this.ranks : 0,
          });
          this.rev++;
        }
        if (this.phase === "open") {
          this.leave(ev.shown);
        }
        return;
      case "cancel":
        this.dismiss(ev.shown);
        return;
      case "backdrop":
        if (this.c.closeOnBackdrop) {
          this.dismiss(ev.shown);
        }
        return;
      case "guard-start":
        this.pending.push({ rev: this.rev, dismissible: this.dismissible() });
        return;
      case "guard-throw":
        this.pending.pop();
        return;
      case "guard-end": {
        const p = this.pending.pop();
        if (p?.dismissible === true && p.rev === this.rev && ev.answer) {
          this.leave(ev.shown);
        }
        return;
      }
      case "refused":
        // The refusal leaves the dialog closed unless the page opened it from a listener
        // before it; the cycle the open started stays.
        this.attempting = false;
        if (this.refusing) {
          this.refusing = false;
          if (!ev.open && this.phase !== "closed") {
            this.set("closed", false);
          }
        }
        // `open` is the page's attribute when the world refused: an open the page made there
        // stands, so the releases inside the call cut a fade, and the engine drops their callbacks.
        if (ev.open) {
          for (const cb of this.cbs) {
            if (this.uncut?.includes(cb.id) === true) {
              cb.state = "dropped";
              cb.rank = 0;
            }
          }
        }
        this.uncut = null;
        return;
      case "attempt":
        this.attempting = true;
        return;
      case "delivered": {
        // An unshown leave has no fade, so the engine closes it at once and its callback is
        // the first sign of that close. A shown leave closes only on its own close edge or
        // settle, so a callback there establishes nothing.
        const cb = this.cbs.find((x) => x.id === ev.cb);
        if (cb !== undefined && waits(cb, this.cycle) && this.phase === "leaving" && this.unshown) {
          this.set("closed", false);
        }
        return;
      }
      case "settle":
        if (this.phase === "leaving") {
          this.set("closed", false);
        }
        return;
      case "edge":
        if (ev.open && ev.closing) {
          // The engine's close in flight removes `open` after its listeners: the
          // page's open there never stands.
          return;
        }
        if (!ev.open && ev.opening && this.phase !== "closed") {
          this.closePending = true;
        } else if (!ev.open && this.phase !== "closed") {
          this.set("closed", false);
        } else if (ev.open && this.closePending) {
          // Closed and opened again before the engine saw the close: the close is never
          // applied, and the reopen drops the cycle's callbacks.
          this.closePending = false;
          this.set("open", true);
        } else if (ev.open && this.phase === "closed") {
          this.set("open", true);
        } else if (ev.open && this.unshown) {
          this.unshown = false;
        }
        return;
      case "rollback":
        // The error left at the drive's edge, after the first realization converged.
        this.resolve(false);
        this.apply({ t: "release" });
        return;
      case "release":
        if (this.ended) {
          return;
        }
        this.ended = true;
        this.facet = false;
        this.rev++;
        if (this.phase !== "closed" && this.attempting) {
          // Every release inside the call adds to what its outcome decides.
          this.uncut = [
            ...(this.uncut ?? []),
            ...this.cbs.filter((cb) => waits(cb, this.cycle)).map((cb) => cb.id),
          ];
          this.set("closed", false);
        } else if (this.phase !== "closed") {
          this.set("closed", true);
        }
        return;
      case "second":
        if (this.facet) {
          this.expectInvalid++;
        } else {
          this.facet = true;
          this.ended = false;
          this.rev++;
        }
        return;
    }
  }
}

interface Instance {
  ctl: DialogController | undefined;
  /** A release was asked for, or the engine dropped the controller. */
  ended: boolean;
  /** The error its first realization threw released it. */
  rolledBack: boolean;
  disposeParent: () => void;
  shownSinceClose: boolean;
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
  cancelWorld: fc.oneof(
    { weight: 4, arbitrary: fc.constant(false) },
    { weight: 1, arbitrary: fc.constant(true) },
  ),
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

function hasClass(el: Element, token: string): boolean {
  return el.classList.contains(token);
}

interface Outcome {
  readonly trace: number;
  /** The hit kinds in trace order, so a generated injection's hit is known after the run. */
  readonly kinds: readonly string[];
  readonly failure: string | null;
  /** Whether the dialog was open at the last quiescent point. */
  readonly open: boolean;
  /** The closeDialog callbacks in the order they were called. */
  readonly delivered: readonly number[];
  /** Whether the dialog was open when each closeDialog callback was first called. */
  readonly openAtCall: ReadonlyMap<number, boolean>;
  /** The onClose calls of the controller made last. */
  readonly closes: number;
  /** Whether the engine holds a controller at the end. */
  readonly attached: boolean;
}

/** A generated injection that created a controller from the opening beforetoggle of the dialog
 *  in a world that cancels every open, read from the real run's `kinds` (it places each injection
 *  on the dry run's `traceLength`). The engine mishandles it (the seed-419639567 case below); no
 *  marotte code outside legacy-ui listens for beforetoggle, so nothing cancels an open, which
 *  `dialog-premises.node.test.ts` keeps true. */
function controlsCancelledOpen(c: Case, traceLength: number, kinds: readonly string[]): boolean {
  return (
    c.cancelWorld &&
    c.injections.some(
      (inj) =>
        inj.hit === undefined &&
        kinds[traceLength === 0 ? 0 : inj.at % traceLength] === "beforetoggle:open@dialog" &&
        inj.actions.some((a) => a.k === "second"),
    )
  );
}

async function runCase(c: Case, traceLength: number | null): Promise<Outcome> {
  const w = new World<Ev>({
    onEdge: (_d, open, opening, closing) => ({ t: "edge", open, opening, closing }),
  });
  const m = new Model(c);
  let cbSeq = 0;
  let expectOwnerClosing = 0;
  const cbCalls = new Map<number, number>();
  const cbOrder: number[] = [];
  const openAtCall = new Map<number, boolean>();
  // A released controller's cleanup is a terminal effect: until the next quiescent
  // point it may take its class away from a dialog a newer controller then marks again.
  let releasedSinceQuiet = false;
  let failure: string | null = null;
  const fail = (why: string): void => {
    failure ??= why;
  };

  let inst: Instance = {
    ctl: undefined,
    ended: false,
    rolledBack: false,
    disposeParent: () => undefined,
    shownSinceClose: false,
    closes: 0,
  };

  const opener = w.probe("opener", "button");
  const elsewhere = w.probe("elsewhere", "button");
  const dialog = w.probe("dialog", "dialog") as HTMLDialogElement;
  // The element is shown, or a showModal under way will show it (none will in a world that refuses
  // every open): read by the harness, not the engine.
  const showing = (): boolean => dialog.open || (!c.cancelWorld && w.opening(dialog));
  const form = document.createElement("form");
  form.method = "dialog";
  form.append(w.probe("inner", "button"));
  dialog.append(form);
  w.quiet(() => {
    document.body.append(opener, elsewhere, dialog);
  });
  w.openPopover();
  if (c.cancelWorld) {
    w.ownListen(
      document,
      "beforetoggle",
      (e) => {
        if (e.target === dialog && (e as ToggleEvent).newState === "open") {
          e.preventDefault();
          if (!w.inRaw(dialog)) {
            w.emit({ t: "refused", open: dialog.open });
          }
        }
      },
      true,
    );
  }
  w.ownListen(
    document,
    "cancel",
    (e) => {
      if (e.target === dialog) {
        w.emit({ t: "cancel", shown: showing() });
      }
    },
    true,
  );
  // An open is seen at every hit and quiescent point: no open goes without one.
  w.onHit = (kind) => {
    if (dialog.open) {
      inst.shownSinceClose = true;
    }
    // Outside a raw platform call, an opening beforetoggle is the engine's own showModal.
    if (c.cancelWorld && kind === "beforetoggle:open@dialog" && !w.inRaw(dialog)) {
      w.emit({ t: "attempt" });
    }
  };
  w.quiet(() => {
    opener.focus();
  });

  // The controller whose facet the engine held at the last look, and the instances whose
  // createDialog call or case release is running. The world looks before every event it
  // records, so a release is recorded where the engine dropped the facet: a teardown's own
  // events follow it, the realization it ends precedes it.
  let holder: { readonly inst: Instance; readonly facet: object } | null = null;
  let creating: Instance | null = null;
  let releasing: Instance | null = null;
  w.observe = (): Ev | null => {
    const facet = existingEngine(dialog)?.state.facet ?? null;
    let seen: Ev | null = null;
    if (holder !== null && holder.facet !== facet) {
      const gone = holder.inst;
      holder = null;
      releasedSinceQuiet = true;
      if (releasing === gone) {
        seen = { t: "release" };
      } else if (creating === gone) {
        gone.ended = true;
        gone.rolledBack = true;
        seen = { t: "rollback" };
      } else {
        fail("the engine dropped a controller no release or rollback ended");
      }
    }
    if (holder === null && facet !== null) {
      holder = { inst, facet };
    }
    return seen;
  };

  const makeInstance = (): void => {
    const [disposeParent, parent] = createRoot((d, o) => [d, o] as const);
    const me: Instance = {
      ctl: undefined,
      ended: false,
      rolledBack: false,
      disposeParent,
      shownSinceClose: dialog.open,
      closes: 0,
    };
    const canDismiss =
      c.guard === "none"
        ? undefined
        : (): boolean => {
            w.emit({ t: "guard-start" });
            try {
              w.hit("canDismiss");
            } catch (error) {
              w.emit({ t: "guard-throw" });
              throw error;
            }
            const answer = c.guard === "allow";
            w.emit({ t: "guard-end", answer, shown: showing() });
            return answer;
          };
    const onClose = (): void => {
      me.closes++;
      if (me.ended) {
        fail("onClose after its controller's release was requested");
      }
      if (dialog.open) {
        fail("onClose while the dialog is open");
      }
      if (!me.shownSinceClose) {
        fail("onClose with no open since the last one");
      }
      me.shownSinceClose = false;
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
    // Current from its first setup hit, so a setup-time owner release reaches it.
    const previous = inst;
    inst = me;
    const outer = creating;
    creating = me;
    try {
      me.ctl = runWithOwner(parent, () =>
        createDialog(dialog, {
          closeOnBackdrop: c.closeOnBackdrop,
          onClose,
          ...(canDismiss === undefined ? {} : { canDismiss }),
        }),
      );
      w.look();
      if (me.rolledBack) {
        fail("createDialog returned a controller the engine dropped");
      }
    } catch (error) {
      if (isInvalidState(error)) {
        inst = previous;
      } else {
        // The first realization threw: the teardown it started has run, so the look records
        // its release now if no hit or event did, unless the owner released the controller first.
        w.look();
        if (!me.ended) {
          fail(`createDialog threw and kept its controller: ${String(error)}`);
        }
        if (me.rolledBack) {
          w.rolledBack();
        }
      }
      throw error;
    } finally {
      creating = outer;
    }
  };

  const release = (target: Instance, how: "dispose" | "owner"): void => {
    // The page disposes only a controller createDialog has returned to it.
    if (target !== inst || (how === "dispose" && target.ctl === undefined)) {
      return;
    }
    releasedSinceQuiet = true;
    w.entry(null, () => {
      target.ended = true;
      // A release ends an attached controller at once: the engine drops it before the call returns.
      const held = holder?.inst === target;
      const outer = releasing;
      releasing = target;
      try {
        if (how === "dispose") {
          target.ctl?.dispose();
        } else {
          target.disposeParent();
        }
      } finally {
        // The release this made, if no event inside it recorded it yet.
        w.look();
        releasing = outer;
      }
      if (held && holder?.inst === target) {
        fail(`a release by ${how} left the controller attached`);
      }
    });
    // Everything the controller offers is refused once it has ended, and changes nothing.
    const view = (): string =>
      `open=${String(dialog.open)} class="${dialog.className}" timers=${vi.getTimerCount().toString()}`;
    const refused = (what: string, fn: () => void): void => {
      const before = view();
      fn();
      const after = view();
      if (after !== before) {
        fail(`a refused ${what} after release changed the dialog: ${before} -> ${after}`);
      }
    };
    const ctl = target.ctl;
    if (ctl !== undefined) {
      // Tagged: by now a newer controller may be the current one.
      refused("open()", () => {
        w.entry({ t: "open", by: "ctl", dead: true }, () => {
          ctl.open();
        });
      });
      refused("close()", () => {
        w.entry({ t: "close", shown: showing(), dead: true }, () => {
          ctl.close();
        });
      });
    }
    // With no newer controller, the events reach only the ended one.
    const alone = inst === target;
    const dispatch = alone ? refused : (_what: string, fn: () => void): void => fn();
    dispatch("Escape", () => {
      w.entry(null, () => dialog.dispatchEvent(new Event("cancel", { cancelable: true })));
    });
    dispatch("backdrop press", () => {
      w.entry({ t: "backdrop", shown: showing() }, () => {
        backdropPress();
      });
    });
  };

  const backdropPress = (): void => {
    dialog.dispatchEvent(new MouseEvent("mousedown", { bubbles: true }));
    dialog.dispatchEvent(new MouseEvent("mouseup", { bubbles: true }));
  };

  const helperCb = (kind: CbKind): (() => void) | undefined => {
    if (kind === "none") {
      return undefined;
    }
    const id = ++cbSeq;
    return Object.assign(
      () => {
        cbCalls.set(id, (cbCalls.get(id) ?? 0) + 1);
        cbOrder.push(id);
        if (!openAtCall.has(id)) {
          openAtCall.set(id, dialog.open);
        }
        w.emit({ t: "delivered", cb: id });
        w.hit("closeDialogCallback");
        if (kind === "throw") {
          throw w.sentinel();
        }
      },
      { id },
    );
  };

  const act = (a: InjAct): void => {
    const ctl = inst.ctl;
    switch (a.k) {
      case "open":
        if (ctl !== undefined) {
          w.entry({ t: "open", by: "ctl" }, () => ctl.open());
        }
        return;
      case "close":
        if (ctl !== undefined) {
          w.entry({ t: "close", shown: showing() }, () => ctl.close());
        }
        return;
      case "escape":
        w.entry(null, () => dialog.dispatchEvent(new Event("cancel", { cancelable: true })));
        return;
      case "backdrop":
        w.entry({ t: "backdrop", shown: showing() }, backdropPress);
        return;
      case "helperOpen":
        w.entry({ t: "open", by: "helper" }, () => {
          openDialog(dialog);
        });
        return;
      case "helperClose": {
        const cb = helperCb(a.cb);
        const id = cb === undefined ? null : (cb as unknown as { id: number }).id;
        w.entry({ t: "helperClose", cb: id, shown: showing() }, () => {
          closeDialog(dialog, cb);
        });
        return;
      }
      case "second":
        if (!canOwn()) {
          // Code reached during an owner's disposal runs under that owner, where a binding acquires nothing.
          w.entry(null, () => {
            expectOwnerClosing++;
            createDialog(dialog);
          });
        } else {
          w.entry({ t: "second" }, makeInstance);
        }
        return;
      case "platformClose":
        w.platform(dialog, a.kind);
        return;
      case "platformOpen":
        w.platform(dialog, "showModal");
        return;
      case "platformOther":
        w.platform(dialog, a.kind);
        return;
      case "dispose":
        release(inst, "dispose");
        return;
      case "owner":
        release(inst, "owner");
        return;
      case "focusProbe":
        elsewhere.focus();
        return;
      case "throw":
        throw w.sentinel();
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
  let lastShown = false;
  let openAtLast = false;
  let closesAtLast = 0;
  let modelClosesAtLast = 0;
  let instAtLast: Instance | null = null;

  const quiescent = (where: string): void => {
    openAtLast = dialog.open;
    m.resolve(dialog.open);
    if (dialog.open) {
      inst.shownSinceClose = true;
    }
    const p = m.phase;
    const shown = p !== "closed";
    const checks: [boolean, string][] = [
      [dialog.open === shown, `dialog.open ${String(dialog.open)}, model ${p}`],
      [hasClass(dialog, "is-leaving") === (p === "leaving"), `is-leaving with model ${p}`],
      [hasClass(dialog, "uip-dialog") === m.facet, `uip-dialog with facet ${String(m.facet)}`],
      [
        dialog.querySelectorAll(":scope > .uip-visually-hidden").length ===
          (existingEngine(dialog) === undefined ? 0 : 2),
        "live regions from the library's first call on the dialog",
      ],
      [
        vi.getTimerCount() === (p === "leaving" ? 1 : 0),
        `${vi.getTimerCount().toString()} timers with model ${p}`,
      ],
      [w.ledger.count(dialog, ["cancel"]) === (m.facet ? 1 : 0), "cancel listener"],
      [
        w.ledger.count(dialog, ["mousedown", "mouseup"]) === (m.facet && c.closeOnBackdrop ? 2 : 0),
        "backdrop listeners",
      ],
      [
        w.ledger.count(document, ["click", "keydown", "focusin", "cancel"]) === 0,
        "document listeners",
      ],
      [(topmostOpenDialog() === dialog) === shown, "open rank"],
      [
        (existingEngine(dialog)?.outboxSize ?? 0) === m.undelivered(),
        `outbox holds ${String(existingEngine(dialog)?.outboxSize)}, model ${m.undelivered().toString()}`,
      ],
    ];
    for (const [ok, why] of checks) {
      if (!ok) {
        fail(`${where}: ${why}`);
        return;
      }
    }
    for (const cb of m.cbs) {
      const n = cbCalls.get(cb.id) ?? 0;
      if (n > 1 || (cb.state !== "closed" && n > 0)) {
        fail(`${where}: closeDialog callback ${cb.id.toString()} called ${n.toString()} times`);
      }
      if (cb.cycle === m.cycle && cb.state !== "dropped" && p === "closed" && n !== 1) {
        fail(
          `${where}: closeDialog callback ${cb.id.toString()} of a completed close called ${n.toString()} times`,
        );
      }
    }
    const rankOf = (id: number): number => m.cbs.find((cb) => cb.id === id)?.rank ?? 0;
    if (cbOrder.some((id, i) => i > 0 && rankOf(id) < rankOf(cbOrder[i - 1] ?? 0))) {
      fail(`${where}: closeDialog callbacks delivered out of order: ${cbOrder.join(",")}`);
    }
    if (instAtLast === inst && !inst.ended && lastShown && !shown && inst.closes === closesAtLast) {
      fail(`${where}: closed from shown with no onClose`);
    }
    if (instAtLast === inst && inst.closes - closesAtLast > m.closes - modelClosesAtLast) {
      fail(
        `${where}: ${(inst.closes - closesAtLast).toString()} onClose calls for ${(m.closes - modelClosesAtLast).toString()} closes`,
      );
    }
    lastShown = shown;
    closesAtLast = inst.closes;
    modelClosesAtLast = m.closes;
    instAtLast = inst;
    releasedSinceQuiet = false;
    const effects = w.checkEffects(where);
    if (effects !== null) {
      fail(effects);
    }
  };

  try {
    if (traceLength !== null) {
      for (const inj of c.injections) {
        w.place(
          inj,
          traceLength,
          inj.actions.map((a) => () => {
            act(a);
          }),
        );
      }
    }
    const pump = (): void => {
      for (const e of w.drain()) {
        m.apply(e);
      }
    };
    w.entry({ t: "second" }, makeInstance);
    await w.quiesce();
    pump();
    quiescent("create");
    for (const [i, step] of c.script.entries()) {
      if (step.k === "settle") {
        w.advance(400, { t: "settle" });
      } else if (step.k === "arm") {
        w.advance(0, null);
      } else if (step.k === "focusOpener") {
        w.entry(null, () => {
          opener.focus();
        });
      } else {
        act(step as Act);
      }
      await w.quiesce();
      pump();
      quiescent(`after step ${i.toString()} (${step.k})`);
      if (failure !== null) {
        break;
      }
    }
    const invalid = w.observed.filter(
      (o) => o.channel === "entry" && isInvalidState(o.error),
    ).length;
    if (failure === null && invalid !== m.expectInvalid) {
      fail(
        `${invalid.toString()} InvalidStateError thrown, model expects ${m.expectInvalid.toString()}`,
      );
    }
    const closingErrors = w.observed.filter(
      (o) => o.channel === "entry" && isOwnerClosing(o.error),
    ).length;
    if (failure === null && closingErrors !== expectOwnerClosing) {
      fail(
        `${closingErrors.toString()} owner-closing errors, model expects ${expectOwnerClosing.toString()}`,
      );
    }
    if (failure === null) {
      failure = sentinelsOnce(w, (e) => isInvalidState(e) || isOwnerClosing(e));
    }
    const missed = w.unreached()[0];
    if (traceLength !== null && failure === null && missed !== undefined) {
      failure = `the pinned hit ${missed} was never reached`;
    }
    return {
      trace: w.trace.length,
      kinds: [...w.trace],
      failure,
      open: openAtLast,
      delivered: [...cbOrder],
      openAtCall,
      closes: inst.closes,
      attached: (existingEngine(dialog)?.state.facet ?? null) !== null,
    };
  } finally {
    w.quiet(() => {
      try {
        inst.ctl?.dispose();
      } catch {
        // The case's own errors were already observed.
      }
      if (dialog.open) {
        dialog.close();
      }
    });
    await w.settleCleanup();
    w.dispose();
    vi.clearAllTimers();
    document.body.replaceChildren();
  }
}

beforeEach(() => {
  vi.useFakeTimers();
});

afterEach(() => {
  vi.useRealTimers();
  document.body.replaceChildren();
});

describe("dialog: re-entry property", () => {
  it("the dialog and what it holds follow the committed state through re-entry at every reaction point", async () => {
    await fc.assert(
      fc.asyncProperty(caseArb, async (c) => {
        const dry = await runCase(c, null);
        const out = await runCase(c, dry.trace);
        fc.pre(!controlsCancelledOpen(c, dry.trace, out.kinds));
        expect(out.failure).toBeNull();
      }),
      {
        numRuns: 150,
        // Counterexamples found earlier, kept as regressions.
        examples: [
          // An open() and a closeDialog() from the closing beforetoggle of the settle's
          // own close: the leave fades the dialog again.
          [
            {
              guard: "none",
              cancelWorld: false,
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
              cancelWorld: false,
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
              cancelWorld: false,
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
              cancelWorld: false,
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
              cancelWorld: false,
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
              cancelWorld: false,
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
              cancelWorld: false,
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
              cancelWorld: false,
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
              cancelWorld: false,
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
              cancelWorld: false,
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
              cancelWorld: false,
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
              cancelWorld: false,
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
              cancelWorld: false,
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
              cancelWorld: false,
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
              cancelWorld: false,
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
              cancelWorld: false,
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
              cancelWorld: false,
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
              cancelWorld: false,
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
          // An open a beforetoggle listener cancels holds no rank.
          [
            {
              guard: "none",
              cancelWorld: true,
              onCloseDisposes: false,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [{ k: "open" }],
              injections: [],
            },
          ],
          // G1: an open() from the focus restoration of a raw close keeps the dialog
          // open and wired, though onClose would dispose it.
          [
            {
              guard: "none",
              cancelWorld: false,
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
              cancelWorld: false,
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
              cancelWorld: false,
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
              cancelWorld: false,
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
              cancelWorld: false,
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
              cancelWorld: false,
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
              cancelWorld: false,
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
              cancelWorld: false,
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
              cancelWorld: false,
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
          // A closeDialog() and a dispose() from the beforetoggle of an open the page
          // then refuses: no fade was cut, so the callback runs.
          [
            {
              guard: "none",
              cancelWorld: true,
              onCloseDisposes: false,
              onCloseThrows: false,
              closeOnBackdrop: false,
              script: [{ k: "open" }, { k: "platformOther", kind: "show" }],
              injections: [
                { at: 0, actions: [{ k: "platformOpen" }] },
                { at: 2, actions: [{ k: "helperClose", cb: "log" }, { k: "dispose" }] },
              ],
            },
          ],
          // A dismissal and a browser close inside the engine's own showModal, which then
          // writes open again: the close completed the leave, so the dialog ends closed.
          [
            {
              guard: "allow",
              cancelWorld: false,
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
              cancelWorld: false,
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
              cancelWorld: false,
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
              cancelWorld: false,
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
              cancelWorld: false,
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
              cancelWorld: false,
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
              cancelWorld: false,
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
              cancelWorld: false,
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
              cancelWorld: false,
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
              cancelWorld: false,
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
          // A closeDialog() and a raw `open` from the beforetoggle of an open the page then
          // refuses: the page's open stands, so the leave fades it.
          [
            {
              guard: "none",
              cancelWorld: true,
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
                    { k: "platformOther", kind: "addOpen" },
                  ],
                },
              ],
            },
          ],
          // A raw `open` and its removal in the engine's own showModal's beforetoggle:
          // neither is a toggle, so the showModal writes `open` after them and it ends open.
          [
            {
              guard: "none",
              cancelWorld: false,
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
              cancelWorld: false,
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
              cancelWorld: false,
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

  // Seed -175801058: a throwing closeDialog() callback from the first controller's first class
  // write rolls it back, and the page calls show() and throws from that teardown's class
  // removal. The release comes before the page's open, which stands.
  it("keeps the page's open from the teardown of a controller its first realization rolled back", async () => {
    const c: Case = {
      guard: "none",
      cancelWorld: false,
      onCloseDisposes: false,
      onCloseThrows: false,
      closeOnBackdrop: false,
      script: [],
      injections: [
        { at: 0, hit: "attr:class@dialog", actions: [{ k: "helperClose", cb: "throw" }] },
        {
          at: 1,
          hit: "attr:class@dialog",
          actions: [{ k: "platformOther", kind: "show" }, { k: "throw" }],
        },
      ],
    };
    const dry = await runCase(c, null);
    const out = await runCase(c, dry.trace);
    expect(out.failure).toBeNull();
    expect(out.open).toBe(true);
  });

  // Seed 20658018: a throwing closeDialog() callback and a raw showModal() from the first
  // controller's first class write roll it back, and the page calls closeDialog() and closes
  // the form from the closing beforetoggle of that teardown. The release comes first, so that
  // callback waits for the form's close and is called once, with the dialog closed.
  it("calls a closeDialog callback made in a rolled-back controller's teardown once", async () => {
    const c: Case = {
      guard: "none",
      cancelWorld: false,
      onCloseDisposes: false,
      onCloseThrows: false,
      closeOnBackdrop: false,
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
    };
    const dry = await runCase(c, null);
    const out = await runCase(c, dry.trace);
    expect(out.failure).toBeNull();
    expect(out.delivered).toEqual([1, 2]);
    expect(out.openAtCall.get(2)).toBe(false);
  });

  // Seed 340952245: after the owner's release and a raw showModal(), a second controller's
  // first realization takes the dialog as shown, and a form close from its class write calls
  // its onClose, which would dispose it. createDialog has not returned the controller yet, so
  // there is nothing to dispose: the controller stays attached.
  it("keeps a controller whose onClose runs before createDialog returns it", async () => {
    const c: Case = {
      guard: "none",
      cancelWorld: false,
      onCloseDisposes: true,
      onCloseThrows: false,
      closeOnBackdrop: false,
      script: [{ k: "owner" }, { k: "platformOpen" }, { k: "second" }],
      injections: [
        { at: 2, hit: "attr:class@dialog", actions: [{ k: "platformClose", kind: "form" }] },
      ],
    };
    const dry = await runCase(c, null);
    const out = await runCase(c, dry.trace);
    expect(out.failure).toBeNull();
    expect(out.open).toBe(false);
    expect(out.closes).toBe(1);
    expect(out.attached).toBe(true);
  });

  // A closeDialog() and a raw `open` from the beforetoggle of an open the page then refuses, and a
  // dispose() at that `open` write: the page's open stands, so the dispose cut a fade and the
  // callback is dropped.
  it("drops a closeDialog callback whose fade a dispose cut inside an open the page refuses", async () => {
    const c: Case = {
      guard: "none",
      cancelWorld: true,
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
            { k: "platformOther", kind: "addOpen" },
          ],
        },
        { at: 0, hit: "attr:open@dialog", actions: [{ k: "dispose" }] },
      ],
    };
    const dry = await runCase(c, null);
    const out = await runCase(c, dry.trace);
    expect(out.failure).toBeNull();
    expect(out.delivered).toEqual([]);
    expect(out.open).toBe(false);
  });

  // A closeDialog() and an openDialog() from the closing beforetoggle of the settle's close in a world
  // that refuses every open, and a dispose() at that close's `open` removal. The engine is in its own
  // close, not its showModal, so the dispose cuts the leave at once and drops the callback.
  it("drops a closeDialog callback a dispose cuts inside the engine's own close", async () => {
    const c: Case = {
      guard: "none",
      cancelWorld: true,
      onCloseDisposes: false,
      onCloseThrows: false,
      closeOnBackdrop: false,
      script: [{ k: "platformOther", kind: "addOpen" }, { k: "close" }, { k: "settle" }],
      injections: [
        {
          at: 0,
          hit: "beforetoggle:closed@dialog",
          actions: [{ k: "helperOpen" }, { k: "helperClose", cb: "log" }],
        },
        { at: 1, hit: "attr:open@dialog", actions: [{ k: "dispose" }] },
      ],
    };
    const dry = await runCase(c, null);
    const out = await runCase(c, dry.trace);
    expect(out.failure).toBeNull();
    expect(out.delivered).toEqual([]);
  });

  // Seed 275208621: in a world that refuses every open, the page's raw showModal() from the first
  // class write is refused, and an openDialog() and a closeDialog() from its opening beforetoggle ask
  // for the leave of a dialog that never shows. That leave has nothing to fade, so the callback runs
  // at once and the dialog stays closed.
  it("runs a closeDialog callback at once for a leave asked inside an open the world refuses", async () => {
    const c: Case = {
      guard: "none",
      cancelWorld: true,
      onCloseDisposes: false,
      onCloseThrows: false,
      closeOnBackdrop: false,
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
    };
    const dry = await runCase(c, null);
    const out = await runCase(c, dry.trace);
    expect(out.failure).toBeNull();
    expect(out.delivered).toEqual([1]);
    expect(out.openAtCall.get(1)).toBe(false);
    expect(out.open).toBe(false);
  });

  // Seed 419639567 pins a defect of the copied engine: a controller created from the opening
  // beforetoggle of an open the page cancels takes the dialog as shown, so the cancelled open
  // calls its onClose. A fixed engine turns this red: then delete it and `controlsCancelledOpen`.
  it("calls onClose for a cancelled open when the controller was created in its beforetoggle", async () => {
    const c: Case = {
      guard: "none",
      cancelWorld: true,
      onCloseDisposes: false,
      onCloseThrows: false,
      closeOnBackdrop: false,
      script: [{ k: "dispose" }, { k: "helperOpen" }],
      injections: [{ at: 83, actions: [{ k: "second" }] }],
    };
    const dry = await runCase(c, null);
    const out = await runCase(c, dry.trace);
    expect(out.kinds[83 % dry.trace]).toBe("beforetoggle:open@dialog");
    expect(out.failure).toBe("onClose with no open since the last one");
  });
});
