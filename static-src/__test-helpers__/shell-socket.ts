// The shell panel over the real terminal library, against a fake shell server on the WebSocket
// seam: the page markup the panel needs, the library's shipped stylesheet, and a socket that
// answers as the engine's server does and records every client frame.

import { expect, vi } from "vitest";
import { mountAppCSS } from "./css-rules.js";
import wtuiManifest from "../node_modules/@cplieger/web-terminal-ui/css/MANIFEST.touch?raw";

const wtuiSheets = import.meta.glob<string>("../node_modules/@cplieger/web-terminal-ui/css/*.css", {
  query: "?raw",
  import: "default",
  eager: true,
});

type ClientFrame =
  { kind: "input"; text: string } | { kind: "control"; msg: Record<string, unknown> };

const decoder = new TextDecoder();
const encoder = new TextEncoder();

function u64(view: DataView, off: number, v: number): void {
  view.setBigUint64(off, BigInt(v), true);
}

/** A resumeAck carrying the received count and a server epoch (the engine's binary layout). */
function resumeAck(epoch: number): ArrayBuffer {
  const buf = new ArrayBuffer(17);
  const view = new DataView(buf);
  view.setUint8(0, 2);
  u64(view, 1, 0);
  u64(view, 9, epoch);
  return buf;
}

/** A modes frame with only DEC 2004 (bracketed paste) varying (the engine's binary layout). */
function modes(bracketedPaste: boolean): ArrayBuffer {
  const buf = new ArrayBuffer(13);
  const view = new DataView(buf);
  view.setUint8(0, 3);
  u64(view, 1, 0);
  view.setUint8(9, bracketedPaste ? 1 : 0);
  view.setUint16(10, 0, true);
  view.setUint8(12, 0);
  return buf;
}

/** A full screen frame of `height` rows with a prompt on the first, as an attach sends at the
 *  server's default size before any resize. */
function screen(height: number): ArrayBuffer {
  const text = encoder.encode("$ ");
  const parts: number[] = [];
  const push16 = (v: number): void => {
    parts.push(v & 0xff, v >> 8);
  };
  const push32 = (v: number): void => {
    for (let i = 0; i < 4; i++) {
      parts.push((v >>> (8 * i)) & 0xff);
    }
  };
  parts.push(0);
  for (let i = 0; i < 16; i++) {
    parts.push(0); // inputAck, base
  }
  push16(0); // cursor row
  push16(2); // cursor col
  push16(height);
  push16(1); // one changed row
  parts.push(0, 0); // cursor style, flags
  push16(0); // row index
  push16(1); // one run
  push16(text.length);
  parts.push(...text);
  push32(-1); // fg default
  push32(-1); // bg default
  push16(0); // attrs
  push32(-1); // underline colour
  push16(0); // no hyperlink
  return new Uint8Array(parts).buffer;
}

function classify(text: boolean, bytes: Uint8Array): ClientFrame {
  const json = text
    ? decoder.decode(bytes)
    : bytes[0] === 0
      ? decoder.decode(bytes.subarray(1))
      : null;
  if (json !== null && json !== "") {
    try {
      const msg: unknown = JSON.parse(json);
      if (typeof msg === "object" && msg !== null && "type" in msg) {
        return { kind: "control", msg: msg as Record<string, unknown> };
      }
    } catch {
      // literal input
    }
  }
  return { kind: "input", text: decoder.decode(bytes) };
}

export const isResize = (f: ClientFrame): f is { kind: "control"; msg: Record<string, unknown> } =>
  f.kind === "control" && f.msg["type"] === "resize";

/** The shell server's side of one socket: it answers the resume as the engine's server does, with
 *  the ack, the modes when `bracketedPaste` is set, and a default-sized screen, and records every
 *  client frame in order. */
export class FakeShellSocket extends EventTarget {
  static last: FakeShellSocket | null = null;
  /** The server's boot epoch in every resumeAck; a new value is a server restart. */
  static epoch = 1;
  /** DEC 2004 as the modes frame reports it; null sends no modes frame. */
  static bracketedPaste: boolean | null = null;
  /** While true a new socket is refused, as by a server that is down. */
  static refuse = false;
  /** While true a socket answers a resize sent before its resume with a modes frame, as the
   *  engine's server can when its connect flush wins the race with the resume. */
  static modesBeforeResume = false;
  /** While true a new socket opens and never answers its resume, as a session still connecting. */
  static silent = false;
  /** While true a new socket opens and is closed 4004, as the server closes a socket on a sandbox shell it does not
   *  hold. */
  static gone = false;
  readyState = 0;
  binaryType = "blob";
  readonly frames: ClientFrame[] = [];
  private readonly silent = FakeShellSocket.silent;
  /** This socket was opened while `gone` was set. */
  readonly gone = FakeShellSocket.gone;
  /** True once the default-sized screen answering the resume was delivered. */
  drawn = false;

  /** Put the statics back to a live server on epoch 1 that answers every resume and sends no modes frame. */
  static reset(): void {
    FakeShellSocket.last = null;
    FakeShellSocket.epoch = 1;
    FakeShellSocket.bracketedPaste = null;
    FakeShellSocket.refuse = false;
    FakeShellSocket.modesBeforeResume = false;
    FakeShellSocket.silent = false;
    FakeShellSocket.gone = false;
  }

  constructor(readonly url: string) {
    super();
    FakeShellSocket.last = this;
    const refused = FakeShellSocket.refuse;
    setTimeout(() => {
      if (refused) {
        this.readyState = 3;
        this.dispatchEvent(new CloseEvent("close", { code: 1006, wasClean: false }));
        return;
      }
      this.readyState = 1;
      this.dispatchEvent(new Event("open"));
      if (this.gone) {
        this.readyState = 3;
        this.dispatchEvent(new CloseEvent("close", { code: 4004, wasClean: true }));
      }
    }, 0);
  }

  send(data: string | ArrayBuffer | ArrayBufferView): void {
    const bytes =
      typeof data === "string"
        ? encoder.encode(data)
        : data instanceof ArrayBuffer
          ? new Uint8Array(data)
          : new Uint8Array(data.buffer, data.byteOffset, data.byteLength);
    const frame = classify(typeof data === "string", bytes);
    const resumed = this.frames.some((f) => f.kind === "control" && f.msg["type"] === "resume");
    this.frames.push(frame);
    if (FakeShellSocket.modesBeforeResume && !resumed && isResize(frame)) {
      const bracketedPaste = FakeShellSocket.bracketedPaste ?? false;
      setTimeout(() => {
        this.deliver(modes(bracketedPaste));
      }, 0);
    }
    if (frame.kind === "control" && frame.msg["type"] === "resume" && !this.silent) {
      const { epoch, bracketedPaste } = FakeShellSocket;
      setTimeout(() => {
        this.deliver(resumeAck(epoch));
        if (bracketedPaste !== null) {
          this.deliver(modes(bracketedPaste));
        }
        this.deliver(screen(30));
        this.drawn = true;
      }, 0);
    }
  }

  close(): void {
    this.readyState = 3;
  }

  /** Close as the engine's server does when the shell process exits (4001). */
  end(): void {
    this.readyState = 3;
    this.dispatchEvent(new CloseEvent("close", { code: 4001, wasClean: true }));
  }

  /** Close as a lost network or a stopping server does (1006), which the library reconnects. */
  drop(): void {
    this.readyState = 3;
    this.dispatchEvent(new CloseEvent("close", { code: 1006, wasClean: false }));
  }

  /** Whether any input frame reached this socket. */
  hasInput(): boolean {
    return this.frames.some((f) => f.kind === "input");
  }

  /** Every input frame this socket received, joined in order. */
  input(): string {
    return this.frames.flatMap((f) => (f.kind === "input" ? [f.text] : [])).join("");
  }

  /** Whether the input frames this socket received, in order, spell `text`. */
  inputIncludes(text: string): boolean {
    return this.input().includes(text);
  }

  private deliver(data: ArrayBuffer): void {
    this.dispatchEvent(new MessageEvent("message", { data }));
  }
}

/** Mount the library's shipped stylesheet and the app's; returns the elements to remove. */
export function mountShellCSS(): HTMLStyleElement[] {
  const library = document.createElement("style");
  library.textContent = wtuiManifest
    .split("\n")
    .map((l) => l.trim())
    .filter((l) => l !== "" && !l.startsWith("#"))
    .map((name) => wtuiSheets[`../node_modules/@cplieger/web-terminal-ui/css/${name}`] ?? "")
    .join("\n");
  document.head.appendChild(library);
  return [library, mountAppCSS()];
}

/** A closed shell panel docked under a spacer, and the `$` elements shell.ts reads. */
export function buildShellPanel(): Record<string, HTMLElement> {
  const page = document.createElement("div");
  page.style.cssText = "display:flex;flex-direction:column;width:1200px;height:700px";
  const spacer = document.createElement("div");
  spacer.style.flex = "1";
  const shellPanel = document.createElement("div");
  shellPanel.id = "shell-panel";
  shellPanel.className = "shell-panel shell-closed";
  const shellResize = document.createElement("div");
  shellResize.className = "shell-resize";
  const shellTerminal = document.createElement("div");
  shellTerminal.className = "shell-terminal";
  shellPanel.append(shellResize, shellTerminal);
  page.append(spacer, shellPanel);
  const button = (): HTMLButtonElement => document.createElement("button");
  const shellBtn = button();
  document.body.replaceChildren(page, shellBtn);
  return {
    shellBtn,
    shellToggleBtn: button(),
    shellRestartBtn: button(),
    shellKeysBtn: button(),
    shellFullscreenBtn: button(),
    shellPanel,
    shellTerminal,
    shellResize,
  };
}

function surface(root: HTMLElement): HTMLElement {
  const term = root.querySelector<HTMLElement>(".term");
  if (!term) {
    throw new Error("no terminal surface");
  }
  return term;
}

/** The columns the panel's grid holds: the `.term` content box over the cell its font draws now,
 *  measured here rather than read from the `--char-w` the library publishes, which can be stale. */
function panelCols(root: HTMLElement): number {
  const term = surface(root);
  const cs = getComputedStyle(term);
  const contentW = term.clientWidth - parseFloat(cs.paddingLeft) - parseFloat(cs.paddingRight);
  const span = document.createElement("span");
  span.style.cssText = "position:absolute;visibility:hidden;white-space:pre";
  span.textContent = "MMMMMMMMMM";
  term.append(span);
  const cell = Math.round(span.getBoundingClientRect().width / 10);
  span.remove();
  return Math.floor(contentW / cell);
}

/** The rows the panel's grid holds once open: the `.term` content box over its line height. */
function panelRows(root: HTMLElement): number {
  const term = surface(root);
  const cs = getComputedStyle(term);
  const contentH = term.clientHeight - parseFloat(cs.paddingTop) - parseFloat(cs.paddingBottom);
  return Math.floor(contentH / parseFloat(cs.lineHeight));
}

/** Hold the web font until the returned call: it lands after the socket has drawn, with a wider
 *  cell than the fallback the terminal measured at build, as Monaspace does over the browser's
 *  default monospace. Returns the style it adds when it lands, for the caller to remove. */
export function holdWebFont(): { fontLands: () => HTMLStyleElement } {
  let resolveFont: () => void = () => undefined;
  const landed = new Promise<FontFace[]>((resolve) => {
    resolveFont = () => {
      resolve([]);
    };
  });
  vi.spyOn(document.fonts, "load").mockReturnValue(landed);
  return {
    fontLands: () => {
      const wideFont = document.createElement("style");
      wideFont.textContent = ".shell-terminal .term { font-size: 18px !important; }";
      document.head.appendChild(wideFont);
      resolveFont();
      return wideFont;
    },
  };
}

/** The newest socket the terminal opened after `prev` (any, by default), once it has sent its
 *  resume; a refused socket never does, so the wait passes over it. */
export async function resumedSocket(
  prev: FakeShellSocket | null = null,
  timeout = 2000,
): Promise<FakeShellSocket> {
  return vi.waitUntil(
    () => {
      const sock = FakeShellSocket.last;
      const resumed =
        sock?.frames.some((f) => f.kind === "control" && f.msg["type"] === "resume") === true;
      return sock !== prev && resumed ? sock : null;
    },
    { timeout },
  );
}

/** Index of the first input frame carrying `text`. */
export async function inputAt(
  sock: FakeShellSocket,
  text: string,
  timeout = 5000,
): Promise<number> {
  return vi.waitUntil(
    () => {
      const i = sock.frames.findIndex((f) => f.kind === "input" && f.text.includes(text));
      return i >= 0 ? i : false;
    },
    { timeout },
  );
}

/** Wait until the library has announced the grid the panel now holds, then assert that the last
 *  resize before frame `at` already carried that grid. */
export async function expectSizedBefore(
  root: HTMLElement,
  sock: FakeShellSocket,
  at: number,
  what: string,
): Promise<void> {
  await vi.waitUntil(
    () => {
      const last = sock.frames.filter(isResize).at(-1);
      return last?.msg["cols"] === panelCols(root) && last.msg["rows"] === panelRows(root);
    },
    { timeout: 5000 },
  );
  const sizedBefore = sock.frames.slice(0, at).filter(isResize);
  expect(sizedBefore.length, `a resize precedes ${what}`).toBeGreaterThan(0);
  expect(sizedBefore.at(-1)?.msg).toMatchObject({ cols: panelCols(root), rows: panelRows(root) });
}

/** A restartShell dispatch handle over the answer `answer` resolves to, as the action settles it: null is a failed
 *  restart, anything else a success. */
export function restartHandle<T>(answer: Promise<T | null>): Promise<T | null> & {
  outcome: Promise<
    { status: "success"; value: T } | { status: "error"; error: { message: string } }
  >;
  abort: () => void;
} {
  return Object.assign(answer, {
    outcome: answer.then((value) =>
      value === null
        ? { status: "error" as const, error: { message: "restart failed" } }
        : { status: "success" as const, value },
    ),
    abort: () => undefined,
  });
}
