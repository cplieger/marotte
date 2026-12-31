// Shell panel: the server's shared PTY for one target (Local or a sandbox this device opened), rendered by
// @cplieger/web-terminal-ui's createTerminal over /api/shell/ws. The UI package and engine own input, rendering, the
// wire protocol and reconnect; marotte keeps only the panel chrome and its lifecycle (device-view persistence,
// bounded reattach, the target choice).

import {
  clearLocalScrollback,
  createTerminal,
  localScrollbackStorage,
} from "@cplieger/web-terminal-ui";
import { presetSingle } from "@cplieger/web-terminal-ui/presets/single";
import { mobileToolbar } from "@cplieger/web-terminal-ui/features/mobile-toolbar";
import type { MobileToolbarApi } from "@cplieger/web-terminal-ui/features/mobile-toolbar";
import type {
  PaneHandle,
  TerminalContext,
  TerminalFeature,
  TerminalHandle,
} from "@cplieger/web-terminal-ui";
import { el } from "@cplieger/reactive";
import { $ } from "./dom.js";
import { BUS_SHELL_OPEN, onBus, onSSE } from "./bus.js";
import { showToast } from "./toast.js";
import { announce } from "./legacy-ui/announce.js";
import type { EnvironmentsView } from "./wire/types.gen.js";
import { getScrollEl } from "./messages.js";
import { shiftScroll } from "./scroll.js";
import { setShellRunCallback } from "./code-blocks.js";
import {
  shellHeight,
  shellOpen as storedShellOpen,
  setShellHeight,
  setShellOpen as recordShellOpen,
} from "./device-view.js";
import {
  SHELL_MIN_H,
  clampShellH,
  releaseStoredShellPanel,
  shellMaxH,
  shellPanelPx,
} from "./shell-height.js";
import { confirm as confirmDialog } from "./confirm.js";
import { restartShell } from "./actions/shell.js";
import { refreshGitStatus } from "./git-status-store.js";
import { attachSplitter, type Splitter } from "./splitter.js";
import { touchCapable } from "./pointer-tier.js";
import { toolbarHome } from "./toolbar-more.js";
import { appFieldChord, trackShellPresses } from "./shell-keys.js";

/** The container's own shell; every other target is a sandbox id. */
const LOCAL_SHELL = "local";

/** The socket path of one target. */
export function shellWsPath(t: string): string {
  return t === LOCAL_SHELL ? "/api/shell/ws" : `/api/shell/ws?target=${encodeURIComponent(t)}`;
}

/** Whether `view` takes `id`'s shell away: absent from an available list, or the list unavailable for any reason but
 *  `loading`, which KAS publishes on a reload and an identity change (the server retires on the same rule). */
function environmentLost(view: EnvironmentsView, id: string): boolean {
  if (view.availability === "available") {
    return !view.sandboxes.some((s) => s.id === id);
  }
  return view.reason !== "loading";
}

let target = LOCAL_SHELL;
/** Bumped each time the terminal is rebuilt; a queued Run carries the one it was clicked under. */
let targetEpoch = 0;
/** The sandboxes this device opened, id to label, in the target choice's order. */
const openTargets = new Map<string, string>();
/** The shown sandbox's session ended; its credential is single-use, so only Restart or Open brings it back. */
let remoteEnded = false;
// Awaited before the first server resize so the PTY is sized on real cell metrics. ONE family — the
// one the width probe measures — declared in css/00-fonts.css, and never --font-mono's stack:
// `@cplieger/web-terminal-ui`'s `fontReady` owns why.
const SHELL_FONT_READY = '14px "Monaspace Neon NF"';

// The scrollback store is built at MODULE load, not inside ensureTerminal, even though the terminal
// itself stays lazy.
const SHELL_OUTPUT = { prefix: "marotte.shell-scrollback." };
const shellScrollback = localScrollbackStorage(SHELL_OUTPUT);
let keepsOutput = true;

/** Whether this browser keeps the shell's output. Off deletes what it has, and holds although the shell stays open
 *  behind the sign-in and goes on saving. */
export function keepShellOutput(on: boolean): void {
  keepsOutput = on;
  if (!on) {
    clearLocalScrollback(SHELL_OUTPUT);
  }
}

const SHELL_THEME: Readonly<Record<string, string>> = {
  // The glyph font FIRST, ahead of the text face: it carries only the codepoints that have to tile,
  // so the browser takes box drawing, blocks, shades, braille and the mosaic blocks from it and
  // everything else from Monaspace behind it.
  "--font-mono": '"Web Terminal Glyphs", "Monaspace Neon NF", monospace',
  "--bg": "var(--c-term-bg)",
  "--text": "var(--c-term-fg)",
  "--accent": "var(--c-accent)",
  "--surface": "var(--c-bg-tertiary)",
  "--border": "var(--c-border)",
  // The library's banner defaults miss 4.5:1 on this --surface (offline in both themes, restarted in light).
  "--banner-offline": "var(--c-danger)",
  "--banner-restarted": "var(--c-warning)",
  // The library sizes its key grid, scroll button and menu rows at one touch size on every tier.
  "--touch-target": "var(--ctl-h)",
};

const encoder = new TextEncoder();
const CR = new Uint8Array([0x0d]);

interface PendingRun {
  readonly cmd: string;
  readonly target: string;
  readonly epoch: number;
}

/** Runs clicked while the shell's input was not ready, oldest first, each bound to the target shown at its click. */
const pendingRuns: PendingRun[] = [];
/** The run queue's context; null until the terminal exists. */
let runCtx: TerminalContext | null = null;
/** Restart POSTs in flight: the server kills the PTY with whatever it was sent meanwhile. */
let restartsInFlight = 0;

function shownPane(ctx: TerminalContext): PaneHandle | null {
  return ctx.shell.pane(ctx.shell.selected());
}

/** A Run sent before the pane's input is ready waits in the library's queue, which a server
 *  restart drops at the next resume. */
function inputReady(ctx: TerminalContext): boolean {
  return shownPane(ctx)?.inputReady() === true && restartsInFlight === 0;
}

/**
 * A block goes through `paste`, which brackets it under DEC mode 2004 (xterm ctlseqs "Bracketed
 * Paste Mode") as the session's modes stand when it is sent. A line and the block's CR go as
 * bytes, which the kernel accepts as a `key` input that sticky Ctrl leaves alone.
 */
function sendRun(ctx: TerminalContext, cmd: string): void {
  if (cmd.includes("\n")) {
    ctx.paste(cmd);
    ctx.send(CR);
    return;
  }
  ctx.send(encoder.encode(`${cmd}\r`));
}

function flushRuns(): void {
  if (runCtx === null || !inputReady(runCtx)) {
    return;
  }
  for (const run of pendingRuns.splice(0)) {
    if (run.target === target && run.epoch === targetEpoch) {
      sendRun(runCtx, run.cmd);
    }
  }
}

function targetLabel(t: string): string {
  return t === LOCAL_SHELL ? "Local" : (openTargets.get(t) ?? t);
}

function runNotSent(t: string): void {
  showToast(`Run not sent: the ${targetLabel(t)} shell closed.`, "error");
}

/** Drop every queued Run with one notice: none is ever redirected onto another shell. */
function dropRuns(): void {
  const dropped = pendingRuns.splice(0);
  const first = dropped[0];
  if (first !== undefined) {
    runNotSent(first.target);
  }
}

function runQueue(): TerminalFeature {
  return {
    name: "runQueue",
    setup(ctx) {
      runCtx = ctx;
      ctx.on("input:ready", flushRuns);
      return {
        teardown: () => {
          // A terminal destroyed in the task that built it tears this down a microtask late (the library awaits
          // setup), after its successor installed its own context.
          if (runCtx === ctx) {
            runCtx = null;
          }
        },
      };
    },
  };
}

/** The kernel sends a key's byte from its listener on the focused input, before keys.ts's document
 *  listener sees the event, so the chords keys.ts runs from a field are claimed here unsent. */
function appChords(): TerminalFeature {
  return {
    name: "appChords",
    setup(ctx) {
      return { teardown: ctx.registerKeydown((ev) => appFieldChord(ev, true)) };
    },
  };
}

// A session that ends leaves this panel dead until something reattaches, and the panel is the only
// thing that can decide to.

/** How long a session must have run for its end to count as a fresh incident rather than another
 *  failure of the spawn that replaced the last one. Above the ladder's longest step, or a storm
 *  would reset its own backoff. */
const REATTACH_STABLE_MS = 3000;
/** Consecutive reattaches before the panel gives up and leaves "Session ended" standing. A shell
 *  that dies as fast as it is spawned (a login file that exits, a missing interpreter) must not
 *  be respawned forever; four attempts across ~2s ride out a transient and stop well short of a
 *  hot loop. */
const REATTACH_MAX = 4;
/** First backoff step; each later attempt doubles it (0, 250, 500, 1000ms). */
const REATTACH_BASE_MS = 250;

let reattachAttempts = 0;
/** When the last reattach actually ran (0 = never), for the stability window. */
let reattachedAt = 0;
/** Counts reattaches so an awaiting caller can tell whether one landed while it was waiting. The
 *  restart POST and the ended close race each other, and this is what keeps the winner from
 *  being reconnected over. */
let reattachSeq = 0;
let reattachTimer: ReturnType<typeof setTimeout> | null = null;

/** Queue ONE reattach, backing off across consecutive failures. Idempotent: a second call while
 *  a reattach is already pending is the two triggers (the ended close and the restart response)
 *  naming the same incident, not two incidents. The FIRST attempt runs synchronously, because by
 *  the time either trigger fires the server has already installed the replacement handler — the
 *  swap precedes the kill that closes the socket, and the restart response comes after both — so
 *  there is nothing to wait for. */
function scheduleReattach(reason: "ended" | "restart"): void {
  // No terminal means no connection to reattach; the first panel open connects.
  if (handle === null || reattachTimer !== null) {
    return;
  }
  if (reason === "restart" || Date.now() - reattachedAt > REATTACH_STABLE_MS) {
    reattachAttempts = 0;
  }
  if (reattachAttempts >= REATTACH_MAX) {
    return;
  }
  const delay = reattachAttempts === 0 ? 0 : REATTACH_BASE_MS * 2 ** (reattachAttempts - 1);
  reattachAttempts++;
  if (delay === 0) {
    reattachShell();
    return;
  }
  reattachTimer = setTimeout(() => {
    reattachTimer = null;
    reattachShell();
  }, delay);
}

function reattachShell(): void {
  reattachedAt = Date.now();
  reattachSeq++;
  handle?.reattach();
}

/** A sandbox Restart replaces only the session: marotte can end the local plugin but not the SSM session's work on the
 *  sandbox, which can go on after a disconnect (AWS Session Manager, "End a session"). */
function restartQuestion(t: string): { title: string; body: string; confirmLabel: string } {
  return {
    title: `Restart the ${targetLabel(t)} shell?`,
    body:
      t === LOCAL_SHELL
        ? "Anything running in it is killed."
        : "This opens a new shell in the sandbox. Programs already running there may keep running: Stop the sandbox to end them.",
    confirmLabel: "Restart",
  };
}

/** Kill the PTY and get a fresh one, for the target shown when Restart was pressed. Confirmed, because unlike the
 *  clear it destroys whatever is running. */
async function hostRestart(): Promise<void> {
  const shown = target;
  const epoch = targetEpoch;
  if (!(await confirmDialog(restartQuestion(shown))) || epoch !== targetEpoch) {
    return;
  }
  const seq = reattachSeq;
  // Keys typed during the POST wait. On success, those typed before the replacement's resume are
  // dropped with the old shell, and those typed at its prompt while the POST is still out reach it
  // at release. A failed restart sends them on to the same shell.
  const release = runCtx === null ? undefined : shownPane(runCtx)?.holdInput();
  restartsInFlight++;
  const out = await restartShell.dispatch({ target: shown }).outcome;
  restartsInFlight--;
  release?.();
  if (epoch !== targetEpoch) {
    flushRuns(); // the panel moved to another target meanwhile, whose Runs this POST held
    return;
  }
  if (out.status === "error" && out.error.code === "environment_not_found") {
    forgetShellTarget(shown);
    return;
  }
  const restarted = out.status === "success";
  if (restarted && shown !== LOCAL_SHELL) {
    remoteEnded = false;
    reattachShell();
  } else if (restarted && reattachSeq === seq) {
    scheduleReattach("restart");
  }
  flushRuns();
}

let handle: TerminalHandle | null = null;
let initialized = false;

let keys: TerminalFeature<MobileToolbarApi> | null = null;

/** ONE writer, because a face left behind is the whole failure mode of a toggle whose panel lives
 *  somewhere else. */
function toggleKeys(): void {
  const api = keys?.api;
  if (api === undefined) {
    return; // no terminal yet: the panel's first open builds it
  }
  api.toggle();
  $.shellKeysBtn.setAttribute("aria-pressed", api.isOpen() ? "true" : "false");
}

/** The toggle's two faces, both Lucide (`maximize` / `minimize`) flattened into one path: four
 *  corners pointing OUT to enter full screen, the same four pointing IN to leave. */
const FS_ICON_ENTER =
  "M8 3H5a2 2 0 0 0-2 2v3M21 8V5a2 2 0 0 0-2-2h-3M3 16v3a2 2 0 0 0 2 2h3M16 21h3a2 2 0 0 0 2-2v-3";
const FS_ICON_LEAVE =
  "M8 3v3a2 2 0 0 1-2 2H3M21 8h-3a2 2 0 0 1-2-2V3M3 16h3a2 2 0 0 1 2 2v3M16 21v-3a2 2 0 0 1 2-2h3";

/** Write every part of the toggle that depends on whether the panel is full screen: the pressed
 *  flag, the label, and the glyph. */
function setFullscreenBtnState(on: boolean): void {
  const fsBtn = $.shellFullscreenBtn;
  fsBtn.setAttribute("aria-pressed", on ? "true" : "false");
  const label = on ? "Exit full screen" : "Full screen";
  fsBtn.setAttribute("data-tooltip", label);
  fsBtn.setAttribute("aria-label", label);
  // Optional chained: the panel's glyph is markup this module does not build, and a missing one is
  // no reason to drop the rest of the state.
  fsBtn.querySelector("path")?.setAttribute("d", on ? FS_ICON_LEAVE : FS_ICON_ENTER);
}

/** Wire the panel's full-screen toggle. aria-pressed mirrors the panel class so the button reads
 *  as a toggle; setShellOpen resets both when the panel closes. */
function wireFullscreenToggle(): void {
  const fsBtn = $.shellFullscreenBtn;
  setFullscreenBtnState(false);
  fsBtn.addEventListener("click", () => {
    const panel = $.shellPanel;
    if (!panel.classList.contains("shell-fullscreen")) {
      panel.classList.add("shell-fullscreen");
      setFullscreenBtnState(true);
      return;
    }
    // Without it the class drop is instantaneous and there is nothing to animate — CSS cannot
    // transition an element out of a state it has already left.
    panel.classList.add("shell-fullscreen-leaving");
    setFullscreenBtnState(false);
    const done = (): void => {
      panel.classList.remove("shell-fullscreen", "shell-fullscreen-leaving");
    };
    panel.addEventListener("animationend", done, { once: true });
    // Belt and braces: reduced-motion zeroes the animation, and a suppressed renderer may never
    // fire animationend, which would strand the panel fullscreen with the button already reading
    // "off".
    setTimeout(done, 250);
  });
}

export function revealShellKeys(): void {
  $.shellKeysBtn.classList.remove("hidden");
}

/** Wire the shell panel's host controls. Called once from app.ts on boot. The terminal itself is
 *  NOT created here — it is built lazily on first open (see ensureTerminal), so a session that
 *  never opens the shell opens no WebSocket. */
export function initShellPanel(): void {
  if (initialized) {
    return;
  }
  initialized = true;
  trackShellPresses();

  // Toolbar button opens/toggles the panel; the header X closes it.
  $.shellBtn.addEventListener("click", () => {
    setShellOpen(!shellOpen);
  });
  $.shellToggleBtn.addEventListener("click", () => {
    setShellOpen(false);
  });
  // Restart button kills the PTY and gets a fresh one.
  $.shellRestartBtn.addEventListener("click", () => {
    void hostRestart();
  });
  // Key-toolbar button drives the grid; the library draws no toggle for it.
  $.shellKeysBtn.classList.toggle("hidden", !touchCapable());
  $.shellKeysBtn.addEventListener("click", () => {
    toggleKeys();
  });

  wireFullscreenToggle();

  setShellRunCallback((cmd: string) => {
    if (!shellOpen) {
      setShellOpen(true, { focus: false });
    }
    if (remoteEnded) {
      runNotSent(target);
      return;
    }
    pendingRuns.push({ cmd, target, epoch: targetEpoch });
    flushRuns();
  });
  onBus(BUS_SHELL_OPEN, ({ id, label, focus }) => {
    showShellTarget(id, label, { focus });
  });
  onSSE("environments_changed", (_chat, view) => {
    for (const id of [...openTargets.keys()]) {
      if (environmentLost(view, id)) {
        forgetShellTarget(id);
      }
    }
  });

  initShellResize();
}

/** Keyboard resize step (2rem) per ArrowUp/ArrowDown on the handle. */
const SHELL_KEY_STEP = 32;

/** The panel's height while nothing has applied one: the CSS default in `.shell-panel { height:
 *  var(--shell-h, 16rem) }` (21-shell-panel.css). Shadowed here rather than read back, because
 *  neither reading is available when it is needed: a CLOSED panel measures 0 (the closed state
 *  pins height 0) and a computed read during the open transition measures the tween. */
const SHELL_DEFAULT_H = 256;

let splitter: Splitter | undefined;

/** Clamp (and round) a panel height, then apply it via the --shell-h custom property the panel's
 *  `height` consumes. Returns the applied value. */
function applyShellH(h: number): number {
  const clamped = shellPanelPx(h);
  $.shellPanel.style.setProperty("--shell-h", `${String(clamped)}px`);
  splitter?.syncAria(clamped);
  return clamped;
}

/** Drag-to-resize on the panel's top edge handle (bottom-docked, so dragging up grows the
 *  panel). The height lands in --shell-h and persists per-device in device-view (shell_h; 0 =
 *  CSS default). The handle is also a keyboard separator: ArrowUp grows, ArrowDown shrinks (WCAG
 *  2.1.1). */
function initShellResize(): void {
  splitter = attachSplitter({
    handle: $.shellResize,
    axis: "y",
    direction: -1,
    orientation: "horizontal",
    label: "Resize shell",
    keys: { grow: "ArrowUp", shrink: "ArrowDown" },
    step: () => SHELL_KEY_STEP,
    measure: () => $.shellPanel.getBoundingClientRect().height,
    limits: () => ({ min: SHELL_MIN_H, max: shellMaxH() }),
    apply: applyShellH,
    commit: setShellHeight,
    frame: "immediate",
    // Suspend the panel's height transition so it tracks the pointer 1:1 instead of easing 200ms
    // behind it (see .shell-panel.resizing).
    onDragStart: () => {
      $.shellPanel.classList.add("resizing");
    },
    onDragEnd: () => {
      $.shellPanel.classList.remove("resizing");
    },
  });

  // Restore the persisted height (re-clamped: the viewport may have changed since it was saved).
  // Harmless while closed — the closed state pins height 0; the value takes effect on open.
  const saved = shellHeight();
  if (saved > 0) {
    applyShellH(saved);
    return;
  }
  // Nothing stored, so the panel is on the CSS default and the separator still needs a value.
  splitter.syncAria(clampShellH(SHELL_DEFAULT_H));
}

/** Build the current target's terminal into the (empty) #shell-terminal root, once per target: the
 *  server PTY persists across WS reconnects, so reopening the panel reuses the same terminal and its
 *  live connection, and only rebuildTerminal, on a target switch, replaces it. */
function ensureTerminal(): void {
  if (handle !== null) {
    return;
  }
  handle = createTerminal($.shellTerminal, {
    features: () => {
      keys = mobileToolbar({ externalToggle: true });
      return [runQueue(), appChords(), ...presetSingle(), keys];
    },
    layout: "container",
    wsPath: shellWsPath(target),
    fontReady: SHELL_FONT_READY,
    theme: SHELL_THEME,
    // The Shell panel is a secondary surface and raises no toast, so `toast` stays unset; announcements go to the announcer.
    announce,
    // Local's end is recoverable (the next connect gets a fresh PTY), so typing `exit` or wedging a child ends with
    // a new prompt rather than a dead panel. A sandbox's has no successor until Restart or Open, so a Run waiting
    // for it would otherwise run minutes later on whatever replaces it.
    onSessionEnded: () => {
      if (target === LOCAL_SHELL) {
        scheduleReattach("ended");
        return;
      }
      remoteEnded = true;
      dropRuns();
    },
    // Restore Local's scrollback from this device rather than pulling it back over the wire; a sandbox's comes from
    // the server's replay.
    ...(target === LOCAL_SHELL && {
      persistScrollback: {
        ...shellScrollback,
        save: (id, entry) => {
          if (keepsOutput) {
            shellScrollback.save(id, entry);
          }
        },
      },
    }),
  });
}

/** Connect the panel to the current target afresh, dropping every Run queued for the shell it leaves. */
function rebuildTerminal(): void {
  dropRuns();
  targetEpoch++;
  remoteEnded = false;
  // The library holds one terminal per document, so the old one goes before the new one is built.
  handle?.destroy();
  handle = null;
  keys = null;
  if (reattachTimer !== null) {
    clearTimeout(reattachTimer);
    reattachTimer = null;
  }
  reattachAttempts = 0;
  if (shellOpen) {
    ensureTerminal();
  }
}

function switchTarget(t: string): void {
  if (t === target) {
    return;
  }
  target = t;
  if (targetSelect !== null) {
    targetSelect.value = t;
  }
  rebuildTerminal();
}

/** Built with the first sandbox shell and removed with the last: while the chat is shown the page holds no field
 *  outside its view (surface-parking.test.ts). */
let targetSelect: HTMLSelectElement | null = null;

function ensureTargetSelect(): HTMLSelectElement {
  if (targetSelect !== null) {
    return targetSelect;
  }
  const select = el(
    "select",
    { id: "shell-target", className: "rf-select shell-target", "aria-label": "Shell target" },
    el("option", { value: LOCAL_SHELL }, "Local"),
  ) as HTMLSelectElement;
  select.addEventListener("change", () => {
    switchTarget(select.value);
  });
  $.shellKeysBtn.before(select);
  targetSelect = select;
  return select;
}

/** Show a sandbox's opened shell in the panel, adding it to the target choice. Open on the shown, ended target
 *  reconnects to the session the server just minted. */
export function showShellTarget(id: string, label: string, opts: { focus?: boolean } = {}): void {
  openTargets.set(id, label);
  const select = ensureTargetSelect();
  const option =
    [...select.options].find((o) => o.value === id) ??
    select.appendChild(el("option", { value: id }) as HTMLOptionElement);
  option.textContent = label;
  if (target !== id) {
    switchTarget(id);
  } else if (remoteEnded) {
    remoteEnded = false;
    reattachShell();
  }
  setShellOpen(true, opts);
}

/** Drop a sandbox whose shell is gone from the target choice, back to Local if it was shown. */
function forgetShellTarget(id: string): void {
  if (target === id) {
    switchTarget(LOCAL_SHELL);
  }
  openTargets.delete(id);
  [...(targetSelect?.options ?? [])].find((o) => o.value === id)?.remove();
  if (openTargets.size === 0) {
    targetSelect?.remove();
    targetSelect = null;
  }
}

let shellOpen = false;

/** Open: build the terminal on first use (opening its WebSocket), remove `shell-closed` (CSS slides
 *  the panel up, or keeps it where prepaint.js already painted it open) and release the pre-paint
 *  state, mark the toolbar button active, then focus the terminal via its handle (skipped with
 *  focus:false — the boot-time restore must not steal focus from the prompt input). */
function setShellOpen(open: boolean, opts: { focus?: boolean } = {}): void {
  shellOpen = open;
  if (open) {
    // Capture the chat scroll-area height before the panel steals vertical space, so the same
    // content stays in view once it opens.
    const prevHeight = getScrollEl().clientHeight;
    ensureTerminal();
    // Same task as the class removal, so the pre-paint rule hands over to the base rule at an equal
    // height and no transition starts.
    $.shellPanel.classList.remove("shell-closed");
    releaseStoredShellPanel();
    $.shellBtn.classList.add("active");
    $.shellBtn.setAttribute("aria-pressed", "true");
    requestAnimationFrame(() => {
      if (opts.focus !== false) {
        handle?.focus();
      }
      const shrunk = prevHeight - getScrollEl().clientHeight;
      if (shrunk > 0) {
        shiftScroll(shrunk);
      }
    });
  } else {
    // Leave fullscreen before closing: the fullscreen rule pins height with !important
    // (un-animatable collapse), and a persisted class would make the next open start fullscreen.
    $.shellPanel.classList.remove("shell-fullscreen");
    setFullscreenBtnState(false);
    // The panel usually holds focus (the terminal's hidden textarea); hiding it would drop focus to
    // <body> and restart Tab order from the document top (WCAG 2.4.3). Hand focus back to the
    // toolbar button instead, or to More while the button is in its menu.
    if ($.shellPanel.contains(document.activeElement)) {
      toolbarHome($.shellBtn).focus({ preventScroll: true });
    }
    releaseStoredShellPanel();
    $.shellPanel.classList.add("shell-closed");
    $.shellBtn.classList.remove("active");
    $.shellBtn.setAttribute("aria-pressed", "false");
    // Whatever the user typed in here may have written to the tree — a `git commit`, a build, an
    // editor invoked at the prompt — and this panel is the one writer that can name nothing about
    // it.
    void refreshGitStatus();
  }
  recordShellOpen(open);
}

/** Restore the shell panel on page load when this device left it open. Runs the full open path
 *  (build terminal; no slide, since prepaint.js already painted the panel open), so the
 *  WebSocket only opens when the shell was actually left open — but without focusing the
 *  terminal, so boot doesn't steal focus from the prompt input. */
export function restoreShell(): void {
  if (storedShellOpen()) {
    setShellOpen(true, { focus: false });
  }
}
