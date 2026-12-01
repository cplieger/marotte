// Status indicators and the context bar.

import { $ } from "./dom.js";
import { formatTokens, formatMetering } from "./status-format.js";
import { creditFigure, humanName } from "./strings.js";
import { checkRuntimeHealth, runtimeStatusLine } from "./runtime-health.js";
import { contextInk, tokensUsed } from "./context-indicator.js";
import type { CompactionPoint } from "./context-indicator.js";
import { versionsSignal } from "./versions.js";
import { el, effect, touch } from "@cplieger/reactive";
import { announce } from "./legacy-ui/announce.js";
import { iconEl } from "./icon-el.js";
import { modelIcon } from "./icons.js";
import type { MeteringItem, ConnectionStatus } from "./types.js";
import type { SignInState } from "./wire/types.gen.js";

/** Options for updateContextBar — named fields prevent argument-order bugs. */
interface ContextBarUpdate {
  /** The context share in percent, withheld until the chat has a reading. */
  pct?: number;
  contextSize: number;
  /** The effective compaction point, resolved by context-ui.ts: where the chat compacts (null when
   *  nothing compacts automatically) and the ramp's T. */
  compaction: CompactionPoint;
  credits: number;
  turnCount: number;
  lastTurnMs: number;
  model: string;
  /** Already resolved by context-ui.ts: empty means the model advertises no reasoning effort, or no
   *  level resolved at all. This module renders it and decides nothing about it. */
  effort?: string;
  /** The model pick awaiting its apply, from the header's `pending_model`, or "" when none is
   *  pending. Every device carries it, and it clears when a header arrives with the field empty
   *  — so the badge is a READ rather than a local queue's memory. */
  pendingModel?: string;
  metering?: MeteringItem[];
  entryCount?: number;
  toolCount?: number;
  summarizedCount?: number;
}

class ContextBarController {
  private contextBarQueued = false;
  private contextBarArgs: ContextBarUpdate | null = null;

  update(opts: ContextBarUpdate): void {
    this.contextBarArgs = opts;
    if (!this.contextBarQueued) {
      this.contextBarQueued = true;
      requestAnimationFrame(() => {
        this.contextBarQueued = false;
        if (this.contextBarArgs !== null) {
          this.updateImpl(this.contextBarArgs);
        }
      });
    }
  }

  private updateImpl(opts: ContextBarUpdate): void {
    const { pct, contextSize, compaction, credits, turnCount, lastTurnMs, model } = opts;
    const metering = opts.metering ?? [];
    const entryCount = opts.entryCount ?? 0;
    const toolCount = opts.toolCount ?? 0;
    const summarizedCount = opts.summarizedCount ?? 0;

    if (pct === undefined) {
      $.contextLabel.style.removeProperty("--ctx-ink");
      $.contextLabel.textContent = "-";
      $.ctxTokens.textContent = "-";
    } else {
      const clamped = Math.min(100, Math.max(0, pct));
      $.contextLabel.style.setProperty("--ctx-ink", contextInk(clamped, compaction.t));
      $.contextLabel.textContent = `${pct.toFixed(0)}%`;
      $.ctxTokens.textContent =
        contextSize > 0
          ? `${formatTokens(Math.round(tokensUsed(pct, contextSize)))} / ${formatTokens(contextSize)}`
          : `${pct.toFixed(1)}%`;
    }
    $.contextIndicator.setAttribute(
      "data-tooltip",
      contextTooltip(compaction.at, pct !== undefined),
    );
    $.ctxCompactRow.classList.toggle("hidden", compaction.at === null);
    $.ctxCompactAt.textContent =
      compaction.at === null ? "" : `${String(Math.round(compaction.at))}%`;

    // Empty model = server-side default; label it "auto" rather than blank.
    const modelLabel = model === "" ? "auto" : humanName(model);
    const pending = opts.pendingModel ?? "";
    $.switchModelBtn.classList.toggle("pending", pending !== "");
    $.ctxModelPill.textContent = modelLabel;
    paintModelIcon($.switchModelBtn, modelIcon(model, "inline"));

    // The tier rides its OWN element, not the model label, for two reasons. The label is capped at
    // 10rem with an ellipsis, so a concatenated tier is the half that gets clipped.
    const effort = opts.effort ?? "";
    $.ctxEffortPill.textContent = effort === "" ? "" : `· ${effort}`;
    $.ctxEffortPill.classList.toggle("hidden", effort === "");
    // The button's aria-label wins over its own text, so the current selection reaches assistive
    // tech only from here, and the tooltip repeats it because a phone's pill is icon-only. Spelled
    // in words rather than with the separator, which a screen reader reads out.
    const current =
      effort === ""
        ? `Switch model, currently ${modelLabel}`
        : `Switch model, currently ${modelLabel} at ${effort} reasoning effort`;
    const name =
      pending === "" ? current : `${current}, switching to ${humanName(pending)} after this turn`;
    $.switchModelBtn.setAttribute("aria-label", name);
    $.switchModelBtn.setAttribute("data-tooltip", name);
    $.ctxCredits.textContent = credits > 0 ? `${creditFigure(credits)} cr` : "0.00 cr";
    $.ctxTurns.textContent = String(turnCount);
    $.ctxLastTurn.textContent = lastTurnMs > 0 ? `${(lastTurnMs / 1000).toFixed(1)}s` : "-";
    $.ctxEntries.textContent =
      summarizedCount > 0
        ? `${String(entryCount)} (${String(summarizedCount)} summarized)`
        : String(entryCount);
    $.ctxTools.textContent = String(toolCount);

    renderMetering(metering);
  }
}

const contextBar = new ContextBarController();

const paintedIcon = new WeakMap<Element, string>();

/** Unwrapped, before the label: the busy rule hides only a direct child svg (15-input.css). */
function paintModelIcon(pill: HTMLElement, icon: string): void {
  if (paintedIcon.get(pill) === icon) {
    return;
  }
  paintedIcon.set(pill, icon);
  const glyph = iconEl(icon);
  glyph.setAttribute("aria-hidden", "true");
  const old = pill.querySelector(":scope > svg");
  if (old === null) {
    pill.prepend(glyph);
  } else {
    old.replaceWith(glyph);
  }
}

/** The pill's hover text, naming where the chat compacts or saying nothing does, and saying when nothing is
 *  measured yet. */
function contextTooltip(at: number | null, measured: boolean): string {
  const lead = "Context usage: tokens, credits and turns for this chat.";
  const policy =
    at === null
      ? `${lead} Automatic compaction is off, so the conversation is compacted only when you compact it.`
      : `${lead} Compacts at ${String(Math.round(at))}%.`;
  return measured ? policy : `${policy} No context reading yet.`;
}

function renderMetering(items: MeteringItem[]): void {
  const box = $.ctxMetering;
  if (items.length <= 1) {
    box.classList.add("hidden");
    box.replaceChildren();
    return;
  }
  box.classList.remove("hidden");
  const rows: HTMLElement[] = items.map((item) =>
    el(
      "span",
      { className: "pill-metering-row" },
      el(
        "span",
        { className: "pill-metering-label" },
        item.value === 1 ? item.unit_singular : item.unit_plural,
      ),
      el("span", { className: "pill-metering-value" }, formatMetering(item.value)),
    ),
  );
  box.replaceChildren(...rows);
}

let statusAnnounceTimer: ReturnType<typeof setTimeout> | undefined;

/** Maps each ConnectionStatus to its CSS class, custom property colour, and the phrase the
 *  TRIGGER publishes as its description. */
const STATUS_STYLES: Readonly<
  Record<ConnectionStatus, { cls: string | null; color: string; tip: string }>
> = {
  connected: { cls: "connected", color: "var(--c-green)", tip: "Connected" },
  disconnected: { cls: "error", color: "var(--c-red)", tip: "Disconnected" },
  connecting: { cls: null, color: "var(--c-yellow)", tip: "Connecting…" },
};

export function setStatus(s: ConnectionStatus): void {
  lastStatus = s;
  paintMark();
  paintConnectionLine();

  // Debounced screen-reader announcement (2s stable).
  clearTimeout(statusAnnounceTimer);
  statusAnnounceTimer = setTimeout(() => {
    announce(`Connection ${s}`);
  }, 2000);
}

/** Mark the account button with the Kiro sign-in's state, beside the connection's. */
export function setSignInMark(state: SignInState): void {
  lastSignIn = state;
  paintMark();
}

/** The sign-in's mark while the connection is up; a lost connection outranks it. */
const SIGNIN_MARKS: Readonly<
  Partial<Record<SignInState, { cls: string; color: string; tip: string }>>
> = {
  failing: { cls: "signin-warn", color: "var(--c-yellow)", tip: "Connected. Kiro sign-in failing" },
  signed_out: { cls: "signin-ended", color: "var(--c-red)", tip: "Connected. Kiro sign-in ended" },
};

/** The status the transport last reported, held so the version arriving later can repaint the
 *  line without a second status change. */
let lastStatus: ConnectionStatus = "connecting";

let lastSignIn: SignInState = "none";

/** ONE writer of the dot's classes, the card's tint and the trigger's description, from both states. */
function paintMark(): void {
  const dot = $.statusDot;
  dot.classList.remove("connected", "error", "signin-warn", "signin-ended");
  const style = STATUS_STYLES[lastStatus];
  if (style.cls) {
    dot.classList.add(style.cls);
  }
  const mark = lastStatus === "connected" ? SIGNIN_MARKS[lastSignIn] : undefined;
  if (mark !== undefined) {
    dot.classList.add(mark.cls);
  }
  // The expanded card tints its border and background from --status-color. It is the dot's sibling,
  // not its child (15-input.css .pill-slot), so the value lands on the card: on the dot it would
  // reach nothing.
  $.statusCard.style.setProperty("--status-color", mark?.color ?? style.color);
  // THE STATE IS THE DESCRIPTION, NEVER THE NAME. The trigger's name comes from its contents (the
  // address plus the `.sr-only` subject) and stays that shape in every state; this is the state
  // channel beside it.
  $.accountBtn.dataset["tooltip"] = mark?.tip ?? style.tip;
}

/** The connection line: the status, plus WHICH server, once its version is known. */
function paintConnectionLine(): void {
  const build = versionsSignal().value.marotte;
  $.stWs.textContent =
    lastStatus === "connected" && build !== "" ? `connected to marotte ${build}` : lastStatus;
}

/** Repaint both card lines when the version pair lands. */
export function initStatusVersions(): void {
  effect(() => {
    // Read INSIDE the effect so it subscribes; paintConnectionLine reads it again for its own
    // value. `void` rather than a bare expression, matching forge-auth.ts: the read is the whole
    // point and the value is not wanted.
    touch(versionsSignal());
    paintConnectionLine();
    $.stKiro.textContent = runtimeStatusLine();
  });
}

export function updateContextBar(opts: ContextBarUpdate): void {
  contextBar.update(opts);
}

/** Paint the status card's agent-runtime line, then re-probe so an open card is never as stale
 *  as the last transport gap (the boot probe and the gap probe are the only other times
 *  /healthz is read). Painted twice on purpose: the cached line lands in the same frame the
 *  card opens in, and the fresh one replaces it when the probe answers. */
export function refreshRuntimeLine(): Promise<void> {
  $.stKiro.textContent = runtimeStatusLine();
  return checkRuntimeHealth().then(() => {
    $.stKiro.textContent = runtimeStatusLine();
  });
}

// The send button's face has a single owner, prompt-input.ts, and nothing here writes the
// composer's `disabled` props: a second writer fought its send-state machine on every turn
// boundary.
