// shell.ts wiring tests.

import { describe, it, expect, vi, afterEach, type Mock } from "vitest";
import type {
  CreateTerminalOptions,
  PersistedScrollback,
  TerminalContext,
  TerminalFeature,
  TerminalHandle,
} from "@cplieger/web-terminal-ui";
import indexHtml from "../static/index.html?raw";
import { loadCSS, mountAppCSS, ruleContaining } from "./__test-helpers__/css-rules.js";
import type * as Dom from "./dom.js";
import type * as Shell from "./shell.js";

/** Work the doubles here start and no case awaits itself; each case's is awaited after it. */
const started: unknown[] = [];
afterEach(async () => {
  await Promise.all(started.splice(0));
});

/** Cache-buster for the re-imports below. */
let bootSeq = 0;

interface Live {
  createTerminal: (root: HTMLElement, opts: CreateTerminalOptions) => TerminalHandle;
  localScrollbackStorage: (opts: unknown) => unknown;
  clearLocalScrollback: (opts: unknown) => unknown;
  presetSingle: (...args: unknown[]) => unknown;
  mobileToolbar: (...args: unknown[]) => unknown;
  getScrollEl: () => HTMLElement;
  setShellRunCallback: (cb: (cmd: string) => void) => void;
  setShellHeight: (px: number) => void;
  recordShellOpen: (open: boolean) => void;
  shellHeight: () => number;
  storedShellOpen: () => boolean;
  restartDispatch: (...args: unknown[]) => Promise<unknown>;
  confirmMock: (...args: unknown[]) => Promise<boolean>;
  toastError: (...args: unknown[]) => void;
  touchCapable: () => boolean;
  els: Record<string, HTMLElement>;
}
let live: Live;

vi.mock("@cplieger/web-terminal-ui", () => ({
  createTerminal: (root: HTMLElement, opts: CreateTerminalOptions): TerminalHandle =>
    live.createTerminal(root, opts),
  localScrollbackStorage: (opts: unknown): unknown => live.localScrollbackStorage(opts),
  clearLocalScrollback: (opts: unknown): unknown => live.clearLocalScrollback(opts),
}));
// presetTouch is NOT mocked because the panel does not import it: it composes presetSingle with
// its own externally-toggled mobileToolbar, so the key grid's trigger can live in the panel header
// instead of floating over the terminal.
vi.mock("@cplieger/web-terminal-ui/presets/single", () => ({
  presetSingle: (...args: unknown[]): unknown => live.presetSingle(...args),
}));
vi.mock("@cplieger/web-terminal-ui/features/mobile-toolbar", () => ({
  mobileToolbar: (...args: unknown[]): unknown => live.mobileToolbar(...args),
}));
vi.mock("./messages.js", () => ({ getScrollEl: (): HTMLElement => live.getScrollEl() }));
vi.mock("./scroll.js", () => import("./__test-helpers__/scroll-mock.js").then((m) => m.scrollMock));
vi.mock("./code-blocks.js", () => ({
  setShellRunCallback: (cb: (cmd: string) => void): void => live.setShellRunCallback(cb),
}));
// The three per-device fields moved out of the arrangement document into their own module; only the
// two this panel owns are stubbed.
vi.mock("./device-view.js", () => ({
  shellOpen: (): boolean => live.storedShellOpen(),
  shellHeight: (): number => live.shellHeight(),
  setShellHeight: (px: number): void => live.setShellHeight(px),
  setShellOpen: (open: boolean): void => live.recordShellOpen(open),
}));
vi.mock("./pointer-tier.js", () => ({
  touchCapable: (): boolean => live.touchCapable(),
}));
vi.mock("./actions/shell.js", async () => {
  const { restartHandle } = await import("./__test-helpers__/shell-socket.js");
  return {
    restartShell: {
      dispatch: (...args: unknown[]) => restartHandle(live.restartDispatch(...args)),
    },
  };
});
vi.mock("./confirm.js", () => ({
  confirm: (...args: unknown[]): Promise<boolean> => live.confirmMock(...args),
}));
vi.mock("./toast.js", () => ({
  error: (...args: unknown[]): void => live.toastError(...args),
  info: vi.fn(),
  success: vi.fn(),
}));
// The real module under `$`, so toolbar-more.ts's lookup of More finds the page's button.
vi.mock("./dom.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Dom>()),
  $: new Proxy(
    {},
    {
      get: (_t, prop: string) => live.els[prop],
    },
  ),
}));

interface Harness {
  mod: typeof Shell;
  createTerminal: ReturnType<typeof vi.fn>;
  localScrollbackStorage: ReturnType<typeof vi.fn>;
  clearLocalScrollback: ReturnType<typeof vi.fn>;
  saveOutput: ReturnType<typeof vi.fn>;
  mobileToolbar: ReturnType<typeof vi.fn>;
  kbToggleSpy: ReturnType<typeof vi.fn>;
  resetSpy: ReturnType<typeof vi.fn>;
  reattachSpy: ReturnType<typeof vi.fn>;
  termFocus: ReturnType<typeof vi.fn>;
  shellBtn: HTMLButtonElement;
  shellToggleBtn: HTMLButtonElement;
  shellRestartBtn: HTMLButtonElement;
  shellKeysBtn: HTMLButtonElement;
  shellFullscreenBtn: HTMLButtonElement;
  shellPanel: HTMLDivElement;
  shellTerminal: HTMLDivElement;
  shellResize: HTMLDivElement;
  setShellHeight: ReturnType<typeof vi.fn>;
  recordShellOpen: ReturnType<typeof vi.fn>;
  restartDispatch: Mock<(...args: unknown[]) => Promise<unknown>>;
  confirmMock: ReturnType<typeof vi.fn>;
  getRunCb: () => ((cmd: string) => void) | null;
  endSession: () => void;
  /** Report a connection state on the feature bus, as the kernel does. */
  connectionState: (state: string) => void;
  /** The socket's input starts: the pane reads ready, then `input:ready` fires. */
  inputReady: () => void;
  /** A modes frame reaches features, which says nothing about input. */
  modesArrive: () => void;
  /** The socket closes, before the kernel reports any state for it. */
  socketCloses: () => void;
  /** What the panel put on the kernel's input path, in order: a send's bytes as text, or a paste. */
  inputs: ({ send: string } | { paste: string })[];
  /** Input holds taken on the pane and not yet released. */
  holds: () => number;
}

/** The mock features are a string and a bare `{ setup: vi.fn() }`, so the guard reads the shape
 *  rather than trusting the declared type. */
function hasSetup(f: unknown): f is TerminalFeature<unknown> {
  return (
    typeof f === "object" && f !== null && typeof (f as { setup?: unknown }).setup === "function"
  );
}

/** Back the three pointer-capture methods with a Set so the resize handlers' capture-gated
 *  move/up paths run. */
function stubPointerCapture(el: HTMLElement): void {
  const captured = new Set<number>();
  el.setPointerCapture = (id: number): void => {
    captured.add(id);
  };
  el.releasePointerCapture = (id: number): void => {
    captured.delete(id);
  };
  el.hasPointerCapture = (id: number): boolean => captured.has(id);
}

/** Synthetic pointer event: the handlers do not need a real PointerEvent, and the handlers only
 *  read pointerId/isPrimary/clientY, so a plain Event with those fields assigned is sufficient. */
function ptr(
  type: string,
  clientY: number,
  opts: { pointerId?: number; isPrimary?: boolean } = {},
): Event {
  return Object.assign(new Event(type), {
    pointerId: opts.pointerId ?? 1,
    isPrimary: opts.isPrimary ?? true,
    clientY,
  });
}

async function setup(
  uiStateData: { shell_h?: number; shell_open?: boolean } = {},
  device: { touchCapable?: boolean } = {},
): Promise<Harness> {
  vi.resetModules();
  bootSeq++;

  const shellBtn = document.createElement("button");
  const shellToggleBtn = document.createElement("button");
  const shellRestartBtn = document.createElement("button");
  const shellKeysBtn = document.createElement("button");
  shellKeysBtn.setAttribute("aria-pressed", "false");
  // The markup's pre-JS state (static/index.html).
  shellKeysBtn.classList.add("hidden");
  const shellFullscreenBtn = document.createElement("button");
  // The real button ships a glyph in index.html and the toggle swaps its `d`, so the harness
  // carries one too — without it the icon assertions below pass vacuously against a button that has
  // no path to write.
  shellFullscreenBtn.innerHTML = '<svg viewBox="0 0 24 24"><path d="M8 3H5"/></svg>';
  const shellPanel = document.createElement("div");
  shellPanel.classList.add("shell-closed");
  const shellTerminal = document.createElement("div");
  const shellResize = document.createElement("div");
  stubPointerCapture(shellResize);
  shellPanel.append(shellResize, shellTerminal);
  // Panel + toolbar button live in the document so focus()/activeElement and contains() checks
  // behave; replaceChildren drops the previous test's DOM.
  document.body.replaceChildren(shellPanel, shellBtn);

  const resetSpy = vi.fn();
  const termFocus = vi.fn();
  // web-terminal-ui's PaneHandle.inputReady: true from `input:ready` until the socket closes or is
  // replaced (a reattach) or its session ends.
  let ready = false;
  const reattachSpy = vi.fn(() => {
    ready = false;
  });
  // The panel's half of the ended contract is the callback it passes, so the mock captures it.
  // Without that the reattach path would only be reachable through the Restart button, and the
  // `exit` half of the same defect would go untested.
  let endedCb: (() => void) | null = null;
  // The feature context, reduced to what the panel's own features use: bus events, the input path,
  // the keydown hook (shell-app-chords.test.ts drives it through the real kernel) and the pane's
  // input readiness and hold.
  const listeners = new Map<string, ((payload: unknown) => void)[]>();
  const emit = (event: string, payload: unknown): void => {
    for (const fn of listeners.get(event) ?? []) {
      fn(payload);
    }
  };
  const inputs: ({ send: string } | { paste: string })[] = [];
  let holds = 0;
  const pane = {
    inputReady: (): boolean => ready,
    holdInput: (): (() => void) => {
      holds++;
      let released = false;
      return () => {
        if (!released) {
          released = true;
          holds--;
        }
      };
    },
  };
  const fakeCtx = {
    send: (bytes: Uint8Array): void => {
      inputs.push({ send: new TextDecoder().decode(bytes) });
    },
    paste: (text: string): void => {
      inputs.push({ paste: text });
    },
    shell: { selected: () => "left", pane: () => pane },
    registerKeydown: (): (() => void) => () => undefined,
    on: (event: string, fn: (payload: unknown) => void): (() => void) => {
      listeners.set(event, [...(listeners.get(event) ?? []), fn]);
      return () => {
        listeners.set(
          event,
          (listeners.get(event) ?? []).filter((f) => f !== fn),
        );
      };
    },
  } as unknown as TerminalContext;
  const createTerminal = vi.fn(
    (_root: HTMLElement, opts: CreateTerminalOptions): TerminalHandle => {
      endedCb = opts.onSessionEnded ?? null;
      // The kernel resolves the features thunk inside its own try, and the panel mints its key-grid
      // feature there, so a mock that never calls it leaves that feature unbuilt and every trigger
      // assertion vacuous.
      const features: readonly unknown[] = opts.features?.() ?? [];
      for (const f of features) {
        if (hasSetup(f)) {
          started.push(f.setup(fakeCtx));
        }
      }
      return {
        focus: termFocus,
        send: vi.fn(),
        reset: resetSpy,
        reattach: reattachSpy,
        destroy: vi.fn(),
      };
    },
  );
  const presetSingle = vi.fn(() => ["preset-feature"]);
  // The key-grid feature, standing in for what the kernel hands back.
  let kbOpen = false;
  const kbToggleSpy = vi.fn(() => {
    kbOpen = !kbOpen;
  });
  const mobileToolbar = vi.fn((opts: unknown) => ({
    name: "mobileToolbar",
    opts,
    setup: vi.fn(),
    api: {
      toggle: kbToggleSpy,
      isOpen: () => kbOpen,
      isCtrlArmed: () => false,
      onCtrlArmedChange: () => (): void => undefined,
    },
  }));
  // A sentinel, so the assertion below checks the panel hands the LIBRARY's localStorage store
  // through rather than inventing storage of its own.
  const saveOutput = vi.fn();
  const clearLocalScrollback = vi.fn();
  const localScrollbackStorage = vi.fn(() => ({ kind: "scrollback-store", save: saveOutput }));
  const scrollEl = document.createElement("div");
  const getScrollEl = vi.fn(() => scrollEl);
  let runCb: ((cmd: string) => void) | null = null;
  const setShellRunCallback = vi.fn((cb: (cmd: string) => void) => {
    runCb = cb;
  });
  const setShellHeight = vi.fn();
  const recordShellOpen = vi.fn();
  const restartDispatch = vi.fn(() => Promise.resolve({ ok: true }));
  const confirmMock = vi.fn(() => Promise.resolve(true));
  const toastError = vi.fn();
  // initShellPanel reads shellHeight() to restore a persisted height.
  const shellHeight = vi.fn(() => uiStateData.shell_h ?? 0);

  live = {
    createTerminal,
    localScrollbackStorage,
    clearLocalScrollback,
    presetSingle,
    mobileToolbar,
    getScrollEl,
    setShellRunCallback,
    setShellHeight,
    recordShellOpen,
    shellHeight,
    storedShellOpen: () => uiStateData.shell_open ?? false,
    restartDispatch,
    confirmMock,
    toastError,
    touchCapable: () => device.touchCapable ?? false,
    els: {
      shellBtn,
      shellToggleBtn,
      shellRestartBtn,
      shellKeysBtn,
      shellFullscreenBtn,
      shellPanel,
      shellTerminal,
      shellResize,
    },
  };

  const mod = (await import(/* @vite-ignore */ `./shell.ts?boot=${bootSeq}`)) as typeof Shell;
  return {
    mod,
    createTerminal,
    localScrollbackStorage,
    clearLocalScrollback,
    saveOutput,
    mobileToolbar,
    kbToggleSpy,
    resetSpy,
    reattachSpy,
    termFocus,
    shellBtn,
    shellToggleBtn,
    shellRestartBtn,
    shellKeysBtn,
    shellFullscreenBtn,
    shellPanel,
    shellTerminal,
    shellResize,
    setShellHeight,
    recordShellOpen,
    restartDispatch,
    confirmMock,
    getRunCb: () => runCb,
    endSession: () => {
      if (endedCb === null) {
        throw new Error("no onSessionEnded handler; open the panel first");
      }
      ready = false;
      endedCb();
    },
    connectionState: (state: string) => {
      emit("connection:state", state);
    },
    inputReady: () => {
      ready = true;
      emit("input:ready", { cols: 80, rows: 24 });
    },
    modesArrive: () => {
      emit("wire:modes", {});
    },
    socketCloses: () => {
      ready = false;
    },
    inputs,
    holds: () => holds,
  };
}

afterEach(() => {
  // No doUnmock: the mocks above are registered once at module scope and stay, because a mocked
  // module is evaluated once and cached. Each test gets its isolation from a fresh `live` holder
  // plus a busted shell specifier.
  vi.useRealTimers();
  vi.resetModules();
  bootSeq++;
});

describe("shell.ts: lazy terminal creation", () => {
  it("does not create the terminal until the panel is first opened", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    expect(h.createTerminal).not.toHaveBeenCalled();
  });

  it("lights the toolbar button and mirrors it on aria-pressed while the panel is open", async () => {
    const h = await setup();
    h.mod.initShellPanel();

    h.shellBtn.click();
    expect(h.shellBtn.classList.contains("active")).toBe(true);
    expect(h.shellBtn.getAttribute("aria-pressed")).toBe("true");

    h.shellBtn.click();
    expect(h.shellBtn.classList.contains("active")).toBe(false);
    expect(h.shellBtn.getAttribute("aria-pressed")).toBe("false");
  });

  it("builds the terminal on first open with the shell WS path, theme, and container layout", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    h.shellBtn.click();

    expect(h.createTerminal).toHaveBeenCalledTimes(1);
    const call = h.createTerminal.mock.calls.at(0);
    if (!call) {
      throw new Error("createTerminal was not called");
    }
    const [root, opts] = call as [HTMLElement, CreateTerminalOptions];
    expect(root).toBe(h.shellTerminal);
    expect(opts.wsPath).toBe("/api/shell/ws");
    // The companion ALONE, not the theme's two-family stack: naming the overlay first makes WebKit
    // resolve the gate before the text face loads, so the PTY is sized on fallback metrics
    // (`@cplieger/web-terminal-ui`, `fontReady`).
    expect(opts.fontReady).toBe('14px "Monaspace Neon NF"');
    // The glyph family FIRST, ahead of the text face: it carries only the codepoints that have to
    // tile, so dropping it or reordering it takes box drawing and the block elements back to
    // Monaspace's own, which is the row-gap defect this stack exists to fix.
    expect(opts.theme?.["--font-mono"]).toBe(
      '"Web Terminal Glyphs", "Monaspace Neon NF", monospace',
    );
    expect(opts.theme).toMatchObject({ "--bg": "var(--c-term-bg)", "--accent": "var(--c-accent)" });
    expect(opts.theme?.["--touch-target"], "the library's controls follow the tier").toBe(
      "var(--ctl-h)",
    );
    // A THUNK, not a built array (ui v5's lazy `features`), so a throw while composing the list
    // fails inside createTerminal rather than at this call site. Embedded in container layout (the
    // panel is the terminal's boundary; no page-level styling, no bridge feature).
    expect(typeof opts.features).toBe("function");
    expect(opts.features?.()).toContain("preset-feature");
    expect(opts.layout).toBe("container");
  });

  it("composes the key grid with its own toggle hidden, so nothing floats over the terminal", async () => {
    // presetTouch leaves externalToggle off, which parks a 54px pill in the terminal's top-right
    // corner on every coarse-pointer device — iPad desktop mode included — with the panel's own
    // control row 8px above it.
    const h = await setup();
    h.mod.initShellPanel();
    h.shellBtn.click();

    expect(h.mobileToolbar).toHaveBeenCalledWith({ externalToggle: true });
    const [, opts] = h.createTerminal.mock.calls.at(0) as [HTMLElement, CreateTerminalOptions];
    const features = opts.features?.() ?? [];
    expect(features.at(-1)).toMatchObject({ name: "mobileToolbar" });
  });

  it("persists the shell scrollback through the library's store, in marotte's namespace", async () => {
    // The server keeps the PTY across a reload but the client comes back holding nothing, so
    // without this a reopened panel refills its whole buffer over the wire — visible as the history
    // filling in, and routine on a phone where iOS discards the tab.
    const h = await setup();
    h.mod.initShellPanel();
    h.shellBtn.click();

    // Built at MODULE load, not on first open: constructing the store is what runs its orphan
    // sweep, and a user who never opens the shell would otherwise leave old snapshots in this
    // origin's localStorage indefinitely.
    expect(h.localScrollbackStorage).toHaveBeenCalledWith({
      prefix: "marotte.shell-scrollback.",
    });
    const [, opts] = h.createTerminal.mock.calls.at(0) as [HTMLElement, CreateTerminalOptions];
    expect(opts.persistScrollback).toMatchObject({ kind: "scrollback-store" });
  });

  it("keeps none of the shell's output after a sign-out, though the shell stays open", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    h.shellBtn.click();
    const [, opts] = h.createTerminal.mock.calls.at(0) as [HTMLElement, CreateTerminalOptions];
    const entry = { savedAt: 1, snapshot: {} } as unknown as PersistedScrollback;
    opts.persistScrollback?.save("s1", entry);
    expect(h.saveOutput).toHaveBeenCalledExactlyOnceWith("s1", entry);

    h.mod.keepShellOutput(false);
    opts.persistScrollback?.save("s1", entry);
    expect(h.clearLocalScrollback).toHaveBeenCalledExactlyOnceWith({
      prefix: "marotte.shell-scrollback.",
    });
    expect(h.saveOutput).toHaveBeenCalledTimes(1);

    h.mod.keepShellOutput(true);
    opts.persistScrollback?.save("s1", entry);
    expect(h.saveOutput).toHaveBeenCalledTimes(2);
  });

  it("speaks the terminal's announcements through marotte's live region", async () => {
    // web-terminal-ui mounts no live region of its own: without `announce` the panel's
    // connection banner and paste progress say nothing to a screen reader.
    const h = await setup();
    const { mountLiveRegions, _resetForTest } = await import("./legacy-ui/announce.js");
    const release = mountLiveRegions(document.body);
    try {
      h.mod.initShellPanel();
      h.shellBtn.click();
      const [, opts] = h.createTerminal.mock.calls.at(0) as [HTMLElement, CreateTerminalOptions];
      opts.announce?.("Session ended");
      await vi.waitFor(() => {
        expect(document.querySelector('[aria-live="polite"]')?.textContent).toBe("Session ended");
      });
    } finally {
      _resetForTest();
      release();
    }
  });

  it("reuses the same terminal across close/reopen (no second WebSocket)", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    h.shellBtn.click(); // open (creates terminal)
    h.shellToggleBtn.click(); // close
    h.shellBtn.click(); // reopen
    expect(h.createTerminal).toHaveBeenCalledTimes(1);
    expect(h.shellPanel.classList.contains("shell-closed")).toBe(false);
  });
});

describe("shell.ts: host-driven actions", () => {
  // The Restart button replaced a Reset that only cleared the screen. It exists because
  // terminal.Handler is single-use server-side: a child that exits (or a wedged foreground process)
  // leaves a panel that can never start again, and a screen clear cannot help with either.
  it("the Restart button confirms, calls the server, then reattaches to the new PTY", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    h.shellBtn.click(); // open so the terminal (and its handle) exists

    h.shellRestartBtn.click();
    await new Promise((r) => setTimeout(r, 0));

    expect(h.confirmMock).toHaveBeenCalledTimes(1);
    expect(h.restartDispatch).toHaveBeenCalledTimes(1);
    // Reattaching is the half that was missing: the server kills the PTY and installs a fresh one
    // lazily, INSIDE the next connect, so a client that only cleared its screen left the panel
    // reading "Session ended" forever.
    expect(h.reattachSpy).toHaveBeenCalledTimes(1);
    expect(h.resetSpy).not.toHaveBeenCalled();
  });

  it("a declined confirm neither calls the server nor touches the terminal", async () => {
    const h = await setup();
    h.confirmMock.mockResolvedValueOnce(false);
    h.mod.initShellPanel();
    h.shellBtn.click();

    h.shellRestartBtn.click();
    await new Promise((r) => setTimeout(r, 0));

    expect(h.restartDispatch).not.toHaveBeenCalled();
    expect(h.reattachSpy).not.toHaveBeenCalled();
  });

  it("a failed restart leaves the terminal alone", async () => {
    const h = await setup();
    h.restartDispatch.mockResolvedValueOnce(null);
    h.mod.initShellPanel();
    h.shellBtn.click();

    h.shellRestartBtn.click();
    await new Promise((r) => setTimeout(r, 0));

    expect(h.reattachSpy).not.toHaveBeenCalled();
  });

  // The restart's own kill closes this client's socket, so the ended state normally reattaches
  // while the POST is still in flight. The response must not then reconnect a second time over the
  // prompt that reattach just drew.
  it("does not reattach twice when the ended close won the race", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    h.shellBtn.click();

    let releaseDispatch: (value: { ok: boolean }) => void = () => undefined;
    h.restartDispatch.mockImplementationOnce(
      () =>
        new Promise<{ ok: boolean }>((resolve) => {
          releaseDispatch = resolve;
        }),
    );

    h.shellRestartBtn.click();
    await new Promise((r) => setTimeout(r, 0)); // confirm resolves, POST in flight
    expect(h.restartDispatch).toHaveBeenCalledTimes(1);

    h.endSession(); // the server's kill closed the socket
    releaseDispatch({ ok: true });
    await new Promise((r) => setTimeout(r, 0));

    expect(h.reattachSpy).toHaveBeenCalledTimes(1);
  });

  // The restart POST kills the PTY with whatever it was sent, and the library holds what the
  // pane accepts meanwhile until the release.
  it("holds the shell's input for the restart POST and releases it once the POST answers", async () => {
    for (const answer of [{ ok: true }, null]) {
      const h = await setup();
      h.mod.initShellPanel();
      h.shellBtn.click();
      let releaseDispatch: (value: { ok: boolean } | null) => void = () => undefined;
      h.restartDispatch.mockImplementationOnce(
        () =>
          new Promise<{ ok: boolean } | null>((resolve) => {
            releaseDispatch = resolve;
          }),
      );

      h.shellRestartBtn.click();
      await new Promise((r) => setTimeout(r, 0));
      expect(h.holds(), `during the POST, answer ${JSON.stringify(answer)}`).toBe(1);

      releaseDispatch(answer);
      await new Promise((r) => setTimeout(r, 0));
      expect(h.holds(), `after the POST, answer ${JSON.stringify(answer)}`).toBe(0);
    }
  });

  it("takes no hold when the confirm is declined", async () => {
    const h = await setup();
    h.confirmMock.mockResolvedValueOnce(false);
    h.mod.initShellPanel();
    h.shellBtn.click();

    h.shellRestartBtn.click();
    await new Promise((r) => setTimeout(r, 0));

    expect(h.holds()).toBe(0);
  });

  // Enter on a PTY is CR (0x0d), the byte the engine's keyboard module sends for the key, so LF
  // must not appear.
  it("runs a one-line command as typed keys: the text and one CR, in a single send", async () => {
    const h = await setup();
    h.mod.initShellPanel(); // registers the run callback
    h.shellBtn.click(); // open so the terminal (and its handle) exists
    h.inputReady();

    const runCb = h.getRunCb();
    expect(runCb).not.toBeNull();
    runCb?.("echo hi");

    expect(h.inputs).toEqual([{ send: "echo hi\r" }]);
  });

  // The library brackets a paste under DEC mode 2004 and normalises its line ends, so the panel
  // hands it the block as written and submits it with one CR.
  it("runs a multi-line block as one paste and one CR", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    h.shellBtn.click();
    h.inputReady();

    h.getRunCb()?.("cd /tmp\nls -la");

    expect(h.inputs).toEqual([{ paste: "cd /tmp\nls -la" }, { send: "\r" }]);
  });

  // The reader is in the transcript, so the open must not take focus. The first open is also what
  // connects, so the Run waits for that socket's input to start.
  it("opens a closed panel without focusing it and sends once input is ready", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    expect(h.createTerminal).not.toHaveBeenCalled();

    h.getRunCb()?.("echo hi");

    expect(h.createTerminal).toHaveBeenCalledTimes(1);
    expect(h.shellPanel.classList.contains("shell-closed")).toBe(false);
    expect(h.recordShellOpen).toHaveBeenCalledWith(true);
    expect(h.inputs).toEqual([]);

    h.connectionState("open");
    expect(h.inputs, "an open socket has not started sending input").toEqual([]);
    h.inputReady();
    expect(h.inputs).toEqual([{ send: "echo hi\r" }]);

    await nextFrame();
    expect(h.termFocus).not.toHaveBeenCalled();
  });

  it("sends a queued Run once, not again at the next socket's input:ready", async () => {
    const h = await setup();
    h.mod.initShellPanel();

    h.getRunCb()?.("echo hi");
    h.inputReady();
    h.connectionState("reconnecting");
    h.inputReady();

    expect(h.inputs).toEqual([{ send: "echo hi\r" }]);
  });

  // Input queued in the library for a socket that drops is dropped at the resume when the server
  // restarted meanwhile, so the Run waits for the next socket's input to start.
  it("holds a Run through a reported drop and a restarted state until the next socket's input is ready", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    h.shellBtn.click();
    h.inputReady();
    h.socketCloses();
    h.connectionState("reconnecting");

    h.getRunCb()?.("echo hi");
    h.connectionState("restarted");
    expect(h.inputs, "after the restarted state").toEqual([]);

    h.inputReady();
    expect(h.inputs).toEqual([{ send: "echo hi\r" }]);
  });

  // The kernel reports a drop only after a grace period, or not at all when the next socket opens
  // first, so the pane's readiness is what holds the Run.
  it("holds a Run made after an unreported drop until the next socket's input is ready", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    h.shellBtn.click();
    h.inputReady();
    h.socketCloses();

    h.getRunCb()?.("echo hi");
    expect(h.inputs, "on the closed socket").toEqual([]);

    h.inputReady();
    expect(h.inputs).toEqual([{ send: "echo hi\r" }]);
  });

  it("sends a Run made after input:ready at once, with no modes frame yet", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    h.shellBtn.click();
    h.inputReady();

    h.getRunCb()?.("echo hi");
    expect(h.inputs).toEqual([{ send: "echo hi\r" }]);
  });

  // The engine's server can send a new socket its modes before the resume, whose epoch check then
  // drops input sent for a restarted server's old process.
  it("holds a Run whose next socket reports its modes before its input is ready", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    h.shellBtn.click();
    h.inputReady();
    h.socketCloses();
    h.connectionState("open");

    h.getRunCb()?.("echo hi");
    h.modesArrive();
    expect(h.inputs, "before the next socket's input:ready").toEqual([]);

    h.inputReady();
    expect(h.inputs).toEqual([{ send: "echo hi\r" }]);
  });

  it("holds a Run made after the session ended until the reattached socket's input is ready", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    h.shellBtn.click();
    h.inputReady();
    h.endSession();
    expect(h.reattachSpy).toHaveBeenCalledTimes(1);

    h.getRunCb()?.("echo hi");
    expect(h.inputs).toEqual([]);

    h.inputReady();
    expect(h.inputs).toEqual([{ send: "echo hi\r" }]);
  });

  // The server kills the old PTY with whatever it was sent, so a Run between the confirm and the
  // reattach belongs to the replacement.
  it("holds a Run made during a restart until the replacement's input is ready", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    h.shellBtn.click();
    h.inputReady();
    let releaseDispatch: (value: { ok: boolean }) => void = () => undefined;
    h.restartDispatch.mockImplementationOnce(
      () =>
        new Promise<{ ok: boolean }>((resolve) => {
          releaseDispatch = resolve;
        }),
    );
    h.shellRestartBtn.click();
    await new Promise((r) => setTimeout(r, 0)); // confirm resolves, POST in flight

    h.getRunCb()?.("echo hi");
    expect(h.inputs).toEqual([]);

    releaseDispatch({ ok: true });
    await new Promise((r) => setTimeout(r, 0));
    expect(h.reattachSpy).toHaveBeenCalledTimes(1);
    expect(h.inputs, "the old socket's readiness is not the replacement's").toEqual([]);

    h.inputReady();
    expect(h.inputs).toEqual([{ send: "echo hi\r" }]);
  });

  it("sends a Run held by a failed restart to the session that is still live", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    h.shellBtn.click();
    h.inputReady();
    let releaseDispatch: (value: null) => void = () => undefined;
    h.restartDispatch.mockImplementationOnce(
      () =>
        new Promise<null>((resolve) => {
          releaseDispatch = resolve;
        }),
    );
    h.shellRestartBtn.click();
    await new Promise((r) => setTimeout(r, 0));
    h.getRunCb()?.("echo hi");

    releaseDispatch(null);
    await new Promise((r) => setTimeout(r, 0));

    expect(h.reattachSpy).not.toHaveBeenCalled();
    expect(h.inputs).toEqual([{ send: "echo hi\r" }]);
  });

  // The session that outlives a failed restart may have started its input only while the POST was
  // in flight.
  it("sends a Run held by a failed restart when the live socket became ready during it", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    h.shellBtn.click();
    let releaseDispatch: (value: null) => void = () => undefined;
    h.restartDispatch.mockImplementationOnce(
      () =>
        new Promise<null>((resolve) => {
          releaseDispatch = resolve;
        }),
    );
    h.shellRestartBtn.click();
    await new Promise((r) => setTimeout(r, 0));
    h.getRunCb()?.("echo hi");
    h.inputReady();
    expect(h.inputs).toEqual([]);

    releaseDispatch(null);
    await new Promise((r) => setTimeout(r, 0));

    expect(h.reattachSpy).not.toHaveBeenCalled();
    expect(h.inputs).toEqual([{ send: "echo hi\r" }]);
  });

  it("keeps a Run held while a second restart is in flight after the first one fails", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    h.shellBtn.click();
    h.inputReady();
    let failFirst: (value: null) => void = () => undefined;
    let finishSecond: (value: { ok: boolean }) => void = () => undefined;
    h.restartDispatch
      .mockImplementationOnce(
        () =>
          new Promise<null>((resolve) => {
            failFirst = resolve;
          }),
      )
      .mockImplementationOnce(
        () =>
          new Promise<{ ok: boolean }>((resolve) => {
            finishSecond = resolve;
          }),
      );
    h.shellRestartBtn.click();
    await new Promise((r) => setTimeout(r, 0));
    h.shellRestartBtn.click();
    await new Promise((r) => setTimeout(r, 0));
    h.getRunCb()?.("echo hi");

    failFirst(null);
    await new Promise((r) => setTimeout(r, 0));
    expect(h.inputs).toEqual([]);
    expect(h.holds(), "the second restart still holds the input").toBe(1);

    finishSecond({ ok: true });
    await new Promise((r) => setTimeout(r, 0));
    expect(h.reattachSpy).toHaveBeenCalledTimes(1);
    expect(h.inputs).toEqual([]);

    h.inputReady();
    expect(h.inputs).toEqual([{ send: "echo hi\r" }]);
  });

  // Reopening reuses the terminal, whose socket is already sending input, so nothing waits.
  it("reopens a closed panel whose terminal already exists and sends at once", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    h.shellBtn.click(); // open (creates terminal)
    h.inputReady();
    h.shellToggleBtn.click(); // close
    expect(h.shellPanel.classList.contains("shell-closed")).toBe(true);

    h.getRunCb()?.("echo hi");

    expect(h.createTerminal).toHaveBeenCalledTimes(1);
    expect(h.shellPanel.classList.contains("shell-closed")).toBe(false);
    expect(h.inputs).toEqual([{ send: "echo hi\r" }]);
  });
});

describe("shell.ts: reattaching after the session ends", () => {
  // The other half of the same defect, and the more common one: typing `exit` ends the child, the
  // engine's process-exited close suppresses its own backoff reconnect (definitive, not transient),
  // and the server only swaps in a fresh PTY on the next connect.
  it("reattaches with no user gesture when the child exits", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    h.shellBtn.click();

    h.endSession();

    expect(h.reattachSpy).toHaveBeenCalledTimes(1);
  });

  it("passes a handler at all, which is what makes the exit case reachable", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    h.shellBtn.click();

    const [, opts] = h.createTerminal.mock.calls.at(0) as [HTMLElement, CreateTerminalOptions];
    expect(typeof opts.onSessionEnded).toBe("function");
  });

  // A shell that dies as fast as it is spawned (a login file that exits, a missing interpreter)
  // must not be respawned in a loop: the ladder backs off and then stops, leaving the honest
  // "Session ended" banner standing.
  it("gives up after four consecutive respawns", async () => {
    vi.useFakeTimers();
    const h = await setup();
    h.mod.initShellPanel();
    h.shellBtn.click();

    // Six deaths, each one landing while the previous spawn is still fresh, so the ladder never
    // resets: immediate, +250ms, +500ms, +1000ms, then nothing.
    for (let i = 0; i < 6; i++) {
      h.endSession();
      await vi.advanceTimersByTimeAsync(1000);
    }

    expect(h.reattachSpy).toHaveBeenCalledTimes(4);
  });

  // A session that ran for a while ended on its own terms, so its end is a new incident rather than
  // another failure of the spawn that replaced the last one.
  it("starts a fresh ladder once a session has run for a while", async () => {
    vi.useFakeTimers();
    const h = await setup();
    h.mod.initShellPanel();
    h.shellBtn.click();

    for (let i = 0; i < 6; i++) {
      h.endSession();
      await vi.advanceTimersByTimeAsync(1000);
    }
    expect(h.reattachSpy).toHaveBeenCalledTimes(4);

    await vi.advanceTimersByTimeAsync(5000); // the replacement stayed up
    h.endSession();

    expect(h.reattachSpy).toHaveBeenCalledTimes(5);
  });

  it("does nothing before the terminal exists", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    // No open, so no terminal, no feature and no socket. Nothing can emit the state here — which is
    // the assertion: the panel's first open is what connects, so there is no reattach path to take.
    expect(h.createTerminal).not.toHaveBeenCalled();
    expect(h.reattachSpy).not.toHaveBeenCalled();
  });
});

describe("shell.ts: restore", () => {
  it("restoreShell opens the panel and builds the terminal", async () => {
    const h = await setup({ shell_open: true });
    h.mod.initShellPanel();
    h.mod.restoreShell();
    expect(h.createTerminal).toHaveBeenCalledTimes(1);
    expect(h.shellPanel.classList.contains("shell-closed")).toBe(false);
    expect(h.recordShellOpen).toHaveBeenCalledWith(true);
  });

  it("restoreShell leaves a panel this device left closed closed", async () => {
    const h = await setup({ shell_open: false });
    h.mod.initShellPanel();
    h.mod.restoreShell();
    expect(h.createTerminal).not.toHaveBeenCalled();
    expect(h.shellPanel.classList.contains("shell-closed")).toBe(true);
    expect(h.recordShellOpen).not.toHaveBeenCalled();
  });

  it("restoreShell does NOT steal focus at boot; a user open does focus", async () => {
    const h = await setup({ shell_open: true });
    h.mod.initShellPanel();
    h.mod.restoreShell();
    await nextFrame();
    expect(h.termFocus).not.toHaveBeenCalled();

    h.shellToggleBtn.click(); // close
    h.shellBtn.click(); // user-initiated open
    await nextFrame();
    expect(h.termFocus).toHaveBeenCalled();
  });

  it("restores a persisted height (clamped) onto --shell-h at init", async () => {
    const h = await setup({ shell_h: 300 });
    h.mod.initShellPanel();
    expect(h.shellPanel.style.getPropertyValue("--shell-h")).toBe("300px");
  });

  it("leaves --shell-h unset when no height was persisted (CSS default)", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    expect(h.shellPanel.style.getPropertyValue("--shell-h")).toBe("");
  });
});

describe("shell.ts: releasing the pre-paint panel state", () => {
  const root = document.documentElement;
  const prepaint = (): void => {
    root.setAttribute("data-shell-open", "");
    root.style.setProperty("--shell-h", "300px");
  };
  const released = (): boolean =>
    !root.hasAttribute("data-shell-open") && root.style.getPropertyValue("--shell-h") === "";

  afterEach(() => {
    root.removeAttribute("data-shell-open");
    root.style.removeProperty("--shell-h");
  });

  it("restoreShell releases it as it opens the panel", async () => {
    const h = await setup({ shell_open: true });
    h.mod.initShellPanel();
    prepaint();
    h.mod.restoreShell();
    expect(h.shellPanel.classList.contains("shell-closed")).toBe(false);
    expect(released()).toBe(true);
  });

  it("an open from the toolbar button releases it", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    prepaint();
    h.shellBtn.click();
    expect(released()).toBe(true);
  });

  it("a close releases it too, so the panel can collapse", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    h.shellBtn.click();
    prepaint();
    h.shellToggleBtn.click();
    expect(h.shellPanel.classList.contains("shell-closed")).toBe(true);
    expect(released()).toBe(true);
  });
});

function nextFrame(): Promise<void> {
  return new Promise((resolve) => {
    requestAnimationFrame(() => {
      resolve();
    });
  });
}

describe("shell.ts: resize handle", () => {
  it("gets its separator a11y contract from init (markup ships a bare div)", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    expect(h.shellResize.getAttribute("role")).toBe("separator");
    expect(h.shellResize.getAttribute("aria-orientation")).toBe("horizontal");
    expect(h.shellResize.getAttribute("aria-label")).toBe("Resize shell");
    expect(h.shellResize.tabIndex).toBe(0);
  });

  it("seeds the separator's VALUE from the panel's own CSS default height", async () => {
    // TWO facts in one case, deliberately, because they are one fact from two ends.
    const shell = loadCSS("21-shell-panel.css");
    const panel = ruleContaining(shell, ".shell-panel", "top");
    const fallback = /height:\s*var\(--shell-h,\s*([\d.]+rem)\)/u.exec(panel.body);
    expect(fallback, "the panel declares its height with a rem fallback").not.toBeNull();
    // rem to px through the engine rather than a hardcoded 16, so a root font-size does not
    // silently move the expectation.
    const probe = document.createElement("div");
    probe.style.cssText = `position:fixed;width:${fallback?.[1] ?? "0"}`;
    document.body.appendChild(probe);
    const cssDefault = Math.round(probe.getBoundingClientRect().width);
    probe.remove();

    const h = await setup();
    h.mod.initShellPanel();
    const max = Math.round(window.innerHeight * 0.8);
    expect(
      h.shellResize.getAttribute("aria-valuenow"),
      "the seeded value is the CSS default, clamped",
    ).toBe(String(Math.min(cssDefault, max)));
    expect(h.shellResize.getAttribute("aria-valuemin")).toBe("96");
    expect(h.shellResize.getAttribute("aria-valuemax")).toBe(String(max));
    // And the seed does NOT pin the panel's height: writing --shell-h here would take it off CSS
    // for the session.
    expect(h.shellPanel.style.getPropertyValue("--shell-h")).toBe("");
  });

  it("moves the separator's value with every applied height", async () => {
    // One writer, so the value cannot describe a height the panel does not have. Both doors: the
    // drag and the keyboard step.
    const h = await setup();
    h.mod.initShellPanel();

    h.shellResize.dispatchEvent(ptr("pointerdown", 500));
    h.shellResize.dispatchEvent(ptr("pointermove", 300));
    expect(h.shellPanel.style.getPropertyValue("--shell-h")).toBe("200px");
    expect(h.shellResize.getAttribute("aria-valuenow")).toBe("200");
    h.shellResize.dispatchEvent(ptr("pointerup", 300));

    h.shellResize.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowUp" }));
    expect(h.shellPanel.style.getPropertyValue("--shell-h")).toBe("96px");
    expect(h.shellResize.getAttribute("aria-valuenow")).toBe("96");
  });

  it("drag up grows the panel (bottom-docked math) and persists on release", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    // The harness panel is unstyled, so its rect is 0-height and startH = 0; dragging up
    h.shellResize.dispatchEvent(ptr("pointerdown", 500));
    expect(h.shellResize.classList.contains("dragging")).toBe(true);
    expect(h.shellPanel.classList.contains("resizing")).toBe(true);

    h.shellResize.dispatchEvent(ptr("pointermove", 300));
    expect(h.shellPanel.style.getPropertyValue("--shell-h")).toBe("200px");

    h.shellResize.dispatchEvent(ptr("pointerup", 300));
    expect(h.shellResize.classList.contains("dragging")).toBe(false);
    expect(h.shellPanel.classList.contains("resizing")).toBe(false);
    expect(h.setShellHeight).toHaveBeenCalledWith(200);
  });

  it("clamps the drag to [96px, 80% of innerHeight]", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    const max = Math.round(window.innerHeight * 0.8);

    h.shellResize.dispatchEvent(ptr("pointerdown", 500));
    // Tiny drag (below the 96px floor) clamps up to the minimum.
    h.shellResize.dispatchEvent(ptr("pointermove", 490));
    expect(h.shellPanel.style.getPropertyValue("--shell-h")).toBe("96px");
    // Huge drag clamps down to 80% of the viewport.
    h.shellResize.dispatchEvent(ptr("pointermove", 500 - max - 5000));
    expect(h.shellPanel.style.getPropertyValue("--shell-h")).toBe(`${String(max)}px`);

    h.shellResize.dispatchEvent(ptr("pointerup", 0));
    expect(h.setShellHeight).toHaveBeenCalledWith(max);
  });

  it("ignores pointermove without capture and non-primary pointerdown", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    h.shellResize.dispatchEvent(ptr("pointermove", 100));
    expect(h.shellPanel.style.getPropertyValue("--shell-h")).toBe("");
    h.shellResize.dispatchEvent(ptr("pointerdown", 500, { isPrimary: false }));
    expect(h.shellResize.classList.contains("dragging")).toBe(false);
  });

  it("ArrowUp/ArrowDown resize from the keyboard and persist each step", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    h.shellResize.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowUp" }));
    expect(h.shellPanel.style.getPropertyValue("--shell-h")).toBe("96px");
    expect(h.setShellHeight).toHaveBeenCalledWith(96);
  });
});

describe("shell.ts: key-toolbar trigger", () => {
  it("is shown at init on a touch-capable device", async () => {
    const h = await setup({}, { touchCapable: true });
    h.mod.initShellPanel();
    expect(h.shellKeysBtn.classList.contains("hidden")).toBe(false);
  });

  it("stays hidden at init on a device with no touch input", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    expect(h.shellKeysBtn.classList.contains("hidden")).toBe(true);
  });

  it("is revealed when the first coarse pointer arrives", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    h.mod.revealShellKeys();
    expect(h.shellKeysBtn.classList.contains("hidden")).toBe(false);
  });

  it("drives the grid and mirrors its state on aria-pressed", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    h.shellBtn.click();
    expect(h.shellKeysBtn.getAttribute("aria-pressed")).toBe("false");

    h.shellKeysBtn.click();
    expect(h.kbToggleSpy).toHaveBeenCalledTimes(1);
    expect(h.shellKeysBtn.getAttribute("aria-pressed")).toBe("true");

    h.shellKeysBtn.click();
    expect(h.kbToggleSpy).toHaveBeenCalledTimes(2);
    expect(h.shellKeysBtn.getAttribute("aria-pressed")).toBe("false");
  });

  it("is inert before the panel's first open, when no terminal exists", async () => {
    // The button lives in the header, which only exists while the panel is open, but nothing stops
    // a boot-time click reaching it — and the feature has no api until the kernel has run its
    // setup.
    const h = await setup();
    h.mod.initShellPanel();
    const errors: string[] = [];
    const onError = (e: ErrorEvent): void => {
      errors.push(e.message);
    };
    window.addEventListener("error", onError);
    try {
      h.shellKeysBtn.click();
    } finally {
      window.removeEventListener("error", onError);
    }

    expect(errors).toEqual([]);
    expect(h.kbToggleSpy).not.toHaveBeenCalled();
    expect(h.shellKeysBtn.getAttribute("aria-pressed")).toBe("false");
  });
});

describe("shell.ts: fullscreen toggle", () => {
  // Nothing else wires this button, and the panel's CLOSE path clears the class, so a missing
  // wire shows only as a header button that does nothing.
  const face = (btn: HTMLButtonElement): string =>
    btn.querySelector("path")?.getAttribute("d") ?? "";
  /** How many of the glyph's four corner arcs sweep the given way. Sweep is the ONLY difference
   *  between the two faces — the corner set is rotationally symmetric, so this is the assertion
   *  that "the corners point the other way", and a rotated copy of one face would fail it. */
  const sweeps = (d: string, flag: "0" | "1"): number => d.split(`a2 2 0 0 ${flag}`).length - 1;

  it("enters fullscreen and mirrors the state on aria-pressed", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    expect(h.shellFullscreenBtn.getAttribute("aria-pressed")).toBe("false");

    h.shellFullscreenBtn.click();
    expect(h.shellPanel.classList.contains("shell-fullscreen")).toBe(true);
    expect(h.shellFullscreenBtn.getAttribute("aria-pressed")).toBe("true");
  });

  it("turns the glyph's corners inward while fullscreen, and back on exit", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    // Boot: corners point outward (enter), all four arcs sweeping one way.
    expect(face(h.shellFullscreenBtn)).toMatch(/^M8 3H5/);
    expect(sweeps(face(h.shellFullscreenBtn), "0")).toBe(4);

    h.shellFullscreenBtn.click();
    expect(face(h.shellFullscreenBtn)).toMatch(/^M8 3v3/);
    expect(sweeps(face(h.shellFullscreenBtn), "1")).toBe(4);

    // Restored with aria-pressed, on the CLICK rather than at animationend: the button already
    // reads as off, so its face has to agree immediately.
    h.shellFullscreenBtn.click();
    expect(face(h.shellFullscreenBtn)).toMatch(/^M8 3H5/);
    expect(h.shellPanel.classList.contains("shell-fullscreen")).toBe(true);
  });

  it("labels what the click will do, in both directions", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    expect(h.shellFullscreenBtn.getAttribute("data-tooltip")).toBe("Full screen");
    expect(h.shellFullscreenBtn.getAttribute("aria-label")).toBe("Full screen");

    h.shellFullscreenBtn.click();
    expect(h.shellFullscreenBtn.getAttribute("data-tooltip")).toBe("Exit full screen");
    expect(h.shellFullscreenBtn.getAttribute("aria-label")).toBe("Exit full screen");
  });

  it("leaves through the transient class so the exit has something to animate", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    h.shellFullscreenBtn.click();

    h.shellFullscreenBtn.click();
    // aria-pressed flips immediately; the class is held for one animation.
    expect(h.shellFullscreenBtn.getAttribute("aria-pressed")).toBe("false");
    expect(h.shellPanel.classList.contains("shell-fullscreen-leaving")).toBe(true);

    h.shellPanel.dispatchEvent(new Event("animationend"));
    expect(h.shellPanel.classList.contains("shell-fullscreen")).toBe(false);
    expect(h.shellPanel.classList.contains("shell-fullscreen-leaving")).toBe(false);
  });
});

describe("shell.ts: close behavior", () => {
  it("clears fullscreen (class + aria-pressed) when closing", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    h.shellBtn.click(); // open
    h.shellFullscreenBtn.click();
    expect(h.shellPanel.classList.contains("shell-fullscreen")).toBe(true);

    h.shellToggleBtn.click(); // close
    expect(h.shellPanel.classList.contains("shell-fullscreen")).toBe(false);
    expect(h.shellFullscreenBtn.getAttribute("aria-pressed")).toBe("false");
    // The close path is the third writer of this state; it must reset the face too, or the next
    // open shows a docked panel offering to shrink itself.
    expect(h.shellFullscreenBtn.querySelector("path")?.getAttribute("d")).toMatch(/^M8 3H5/);
    expect(h.shellPanel.classList.contains("shell-closed")).toBe(true);
  });

  it("returns focus to the toolbar button when the panel held it", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    h.shellBtn.click(); // open

    const inner = document.createElement("input");
    h.shellPanel.appendChild(inner);
    inner.focus();
    expect(document.activeElement).toBe(inner);

    h.shellToggleBtn.click(); // close
    expect(document.activeElement).toBe(h.shellBtn);
  });

  it("returns focus to More while the toolbar button is in More's menu", async () => {
    const h = await setup();
    const css = mountAppCSS();
    try {
      // The shipped toolbar in a 390px chat area, a phone's, where the Shell button is in More's menu.
      const bar = new DOMParser()
        .parseFromString(indexHtml, "text/html")
        .querySelector(".chat-toolbar");
      const area = document.createElement("main");
      area.id = "chat-area";
      area.style.setProperty("inline-size", "390px");
      area.append(document.importNode(bar!, true));
      const app = document.createElement("div");
      app.id = "app";
      app.append(area);
      document.body.append(app);
      const shellBtn = area.querySelector<HTMLButtonElement>("#shell-btn")!;
      live.els["shellBtn"] = shellBtn;
      h.mod.initShellPanel();
      shellBtn.click(); // open, as More's Shell row does
      expect(shellBtn.checkVisibility(), "the Shell button is in More's menu").toBe(false);

      const inner = document.createElement("input");
      h.shellPanel.appendChild(inner);
      inner.focus();

      h.shellToggleBtn.click(); // close
      expect(document.activeElement).toBe(document.getElementById("toolbar-more"));
    } finally {
      css.remove();
    }
  });

  it("leaves focus alone when it was outside the panel", async () => {
    const h = await setup();
    h.mod.initShellPanel();
    h.shellBtn.click(); // open

    const outside = document.createElement("input");
    document.body.appendChild(outside);
    outside.focus();

    h.shellToggleBtn.click(); // close
    expect(document.activeElement).toBe(outside);
  });
});
