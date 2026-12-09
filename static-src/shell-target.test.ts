// The Shell panel's target, through the real terminal library against a fake shell server on the WebSocket seam: a
// code-block Run reaches only the target shown when it was clicked, a sandbox's ended session never takes a Run, and
// Restart restarts the shown target. One panel serves every case in order, and each case ends back on Local.

import { afterAll, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import {
  FakeShellSocket,
  buildShellPanel,
  inputAt,
  isResize,
  mountShellCSS,
  resumedSocket,
} from "./__test-helpers__/shell-socket.js";
import { BUS_SHELL_OPEN, dispatch, emitBus } from "./bus.js";
import type * as ShellActions from "./actions/shell.js";
import type * as CodeBlocks from "./code-blocks.js";
import type * as Confirm from "./confirm.js";
import type * as Dom from "./dom.js";
import type * as Messages from "./messages.js";
import type * as Scroll from "./scroll.js";
import type * as Shell from "./shell.js";
import type * as Toast from "./toast.js";
import type { EnvironmentsView } from "./wire/types.gen.js";

type RestartAnswer =
  | { status: "success"; value: undefined }
  | { status: "error"; error: { message: string; code?: string } };

const live = vi.hoisted(() => ({
  els: {} as Record<string, HTMLElement>,
  runCb: null as ((cmd: string) => void) | null,
  scrollEl: null as HTMLElement | null,
  toasts: [] as string[],
  restarts: [] as string[],
  restartAnswer: null as unknown,
  questions: [] as { title: string; body?: string }[],
  /** Set, the confirmation stays open until the test resolves it; else it confirms at once. */
  answerConfirm: null as ((yes: boolean) => void) | null,
  holdConfirm: false,
  /** Set, the restart POST stays out until the test resolves it. */
  answerRestart: null as (() => void) | null,
  holdRestart: false,
}));

vi.mock("./dom.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Dom>()),
  $: new Proxy(
    {},
    { get: (_t, prop: string) => (live.els[prop] ??= document.createElement("div")) },
  ),
}));
vi.mock("./messages.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Messages>()),
  getScrollEl: (): HTMLElement => {
    live.scrollEl ??= document.createElement("div");
    return live.scrollEl;
  },
}));
vi.mock("./scroll.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Scroll>()),
  shiftScroll: (): void => undefined,
}));
vi.mock("./code-blocks.js", async (importOriginal) => ({
  ...(await importOriginal<typeof CodeBlocks>()),
  setShellRunCallback: (cb: (cmd: string) => void): void => {
    live.runCb = cb;
  },
}));
vi.mock("./toast.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Toast>()),
  showToast: (msg: string): (() => void) => {
    live.toasts.push(msg);
    return () => undefined;
  },
}));
vi.mock("./confirm.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Confirm>()),
  confirm: (q: { title: string; body?: string }): Promise<boolean> => {
    live.questions.push(q);
    if (!live.holdConfirm) {
      return Promise.resolve(true);
    }
    return new Promise<boolean>((resolve) => {
      live.answerConfirm = resolve;
    });
  },
}));
vi.mock("./actions/shell.js", async (importOriginal) => ({
  ...(await importOriginal<typeof ShellActions>()),
  restartShell: {
    dispatch: ({ target }: { target: string }) => {
      live.restarts.push(target);
      const answer = live.restartAnswer as RestartAnswer;
      if (!live.holdRestart) {
        return { outcome: Promise.resolve(answer) };
      }
      return {
        outcome: new Promise<RestartAnswer>((resolve) => {
          live.answerRestart = () => {
            resolve(answer);
          };
        }),
      };
    },
  },
}));

const styles = mountShellCSS();

afterAll(() => {
  for (const s of styles) {
    s.remove();
  }
  document.body.replaceChildren();
  FakeShellSocket.reset();
});

const frame = (): Promise<void> =>
  new Promise((resolve) => {
    requestAnimationFrame(() => {
      resolve();
    });
  });

const settle = async (): Promise<void> => {
  await frame();
  await frame();
};

const DROPPED = "Run not sent: the dev box shell closed.";

const view = (availability: string, ids: string[], reason?: string): EnvironmentsView => ({
  boot: "b",
  seq: 1,
  availability,
  ...(reason !== undefined && { reason }),
  sandboxes: ids.map((id) => ({ id, display_name: id, status: "RUNNING", created_at: "" })),
});

const push = (v: EnvironmentsView): void => {
  dispatch({ type: "environments_changed", payload: v });
};

const targetOf = (sock: FakeShellSocket): string | null =>
  new URL(sock.url, location.href).searchParams.get("target");

const select = (): HTMLSelectElement | null =>
  document.querySelector<HTMLSelectElement>("#shell-target");

function choose(value: string): void {
  const s = select();
  if (s === null) {
    throw new Error("no target select");
  }
  s.value = value;
  s.dispatchEvent(new Event("change"));
}

let shell: typeof Shell;
/** The Local shell's socket the current case starts on. */
let local: FakeShellSocket;

beforeAll(async () => {
  vi.stubGlobal("WebSocket", FakeShellSocket);
  live.els = buildShellPanel();
  const header = document.createElement("div");
  header.append(live.els["shellKeysBtn"] as HTMLElement);
  document.body.append(header);
  shell = await import("./shell.js");
  shell.initShellPanel();
  live.els["shellBtn"]?.click();
  local = await resumedSocket();
});

beforeEach(() => {
  // The config unstubs globals after every case.
  vi.stubGlobal("WebSocket", FakeShellSocket);
  live.toasts = [];
  live.restarts = [];
  live.restartAnswer = { status: "success", value: undefined };
  live.questions = [];
  live.holdConfirm = false;
  live.answerConfirm = null;
  live.holdRestart = false;
  live.answerRestart = null;
  FakeShellSocket.silent = false;
  FakeShellSocket.gone = false;
});

/** The socket opened after `prev` that the server closed as a shell it does not hold. */
async function goneSocket(prev: FakeShellSocket): Promise<FakeShellSocket> {
  return vi.waitUntil(
    () => {
      const sock = FakeShellSocket.last;
      return sock !== prev && sock?.gone === true ? sock : null;
    },
    { timeout: 5000 },
  );
}

/** Forget every sandbox, as a push listing none does, and wait for the panel's Local socket. */
async function backToLocal(from: FakeShellSocket): Promise<void> {
  FakeShellSocket.silent = false;
  push(view("available", []));
  local = await resumedSocket(from);
  expect(targetOf(local)).toBeNull();
  expect(select(), "the choice leaves with the last sandbox shell").toBeNull();
}

describe("the Shell panel's target", () => {
  it("names the target in the socket path only for a sandbox", () => {
    expect(shell.shellWsPath("local")).toBe("/api/shell/ws");
    expect(shell.shellWsPath("env 1")).toBe("/api/shell/ws?target=env%201");
  });

  it("drops a Run queued for a connecting sandbox when the user switches to Local", async () => {
    FakeShellSocket.silent = true;
    shell.showShellTarget("env-1", "dev box");
    const remote = await resumedSocket(local);
    expect(targetOf(remote)).toBe("env-1");
    expect(select()?.value).toBe("env-1");
    expect([...(select()?.options ?? [])].map((o) => o.textContent)).toEqual(["Local", "dev box"]);
    live.runCb?.("rm -rf build");
    FakeShellSocket.silent = false;
    choose("local");
    const back = await resumedSocket(remote);
    expect(targetOf(back)).toBeNull();
    await settle();
    expect(back.hasInput(), "the sandbox's Run reached Local").toBe(false);
    expect(live.toasts).toEqual([DROPPED]);
    push(view("available", []));
    expect(select(), "the choice leaves with the last sandbox shell").toBeNull();
    local = back;
  });

  it("sends a Run to a target Settings opened", async () => {
    emitBus(BUS_SHELL_OPEN, { id: "env-1", label: "dev box", focus: true });
    const remote = await resumedSocket(local);
    const before = local;
    live.runCb?.("uname -a");
    await inputAt(remote, "uname -a");
    expect(before.hasInput()).toBe(false);
    await backToLocal(remote);
  });

  it("drops a sandbox's Runs when it is lost, and falls back to Local", async () => {
    FakeShellSocket.silent = true;
    shell.showShellTarget("env-1", "dev box");
    const remote = await resumedSocket(local);
    live.runCb?.("make");
    push(view("unavailable", [], "loading"));
    await settle();
    expect(select()?.value, "a loading push forgets nothing").toBe("env-1");
    expect(live.toasts).toEqual([]);
    FakeShellSocket.silent = false;
    push(view("available", ["env-2"]));
    const back = await resumedSocket(remote);
    expect(targetOf(back)).toBeNull();
    await settle();
    expect(back.hasInput()).toBe(false);
    expect(select()).toBeNull();
    expect(live.toasts).toEqual([DROPPED]);
    local = back;
  });

  it("forgets every sandbox when the section becomes unavailable", async () => {
    shell.showShellTarget("env-1", "dev box");
    const remote = await resumedSocket(local);
    push(view("unavailable", [], "signedOut"));
    local = await resumedSocket(remote);
    expect(targetOf(local)).toBeNull();
    expect(select()).toBeNull();
  });

  it("drops a Run queued against a sandbox whose session ends, and refuses one while it shows ended", async () => {
    FakeShellSocket.silent = true;
    shell.showShellTarget("env-1", "dev box");
    const remote = await resumedSocket(local);
    live.runCb?.("deploy");
    remote.end();
    await settle();
    expect(live.toasts).toEqual([DROPPED]);

    live.runCb?.("deploy again");
    expect(live.toasts).toEqual([DROPPED, DROPPED]);

    FakeShellSocket.silent = false;
    live.els["shellRestartBtn"]?.click();
    const restarted = await resumedSocket(remote);
    expect(live.restarts).toEqual(["env-1"]);
    expect(targetOf(restarted)).toBe("env-1");
    await settle();
    expect(restarted.hasInput(), "a Run from before the end reached the restarted shell").toBe(
      false,
    );
    live.runCb?.("after restart");
    await inputAt(restarted, "after restart");
    await backToLocal(restarted);
  });

  it("refuses a Run on a sandbox shell the server no longer holds, and Open shell brings it back", async () => {
    shell.showShellTarget("env-1", "dev box");
    const remote = await resumedSocket(local);
    remote.end();
    await settle();
    choose("local");
    const back = await resumedSocket(remote);
    FakeShellSocket.gone = true;
    choose("env-1");
    const refused = await goneSocket(back);
    await settle();
    live.runCb?.("deploy");
    expect(live.toasts).toEqual([DROPPED]);

    FakeShellSocket.gone = false;
    shell.showShellTarget("env-1", "dev box");
    const revived = await resumedSocket(refused);
    expect(targetOf(revived)).toBe("env-1");
    await settle();
    expect(revived.hasInput(), "the refused Run reached the new session").toBe(false);
    await backToLocal(revived);
  });

  it("ends a sandbox shell a marotte restart lost, and Open shell rejoins the new one", async () => {
    shell.showShellTarget("env-1", "dev box");
    const remote = await resumedSocket(local);
    FakeShellSocket.gone = true;
    remote.drop();
    const refused = await goneSocket(remote);
    await settle();
    live.runCb?.("make");
    expect(live.toasts).toEqual([DROPPED]);

    FakeShellSocket.gone = false;
    shell.showShellTarget("env-1", "dev box");
    const rejoined = await resumedSocket(refused);
    expect(targetOf(rejoined)).toBe("env-1");
    live.runCb?.("after restart");
    await inputAt(rejoined, "after restart");
    expect(rejoined.inputIncludes("make"), "the refused Run reached the new session").toBe(false);
    await backToLocal(rejoined);
  });

  it("restarts the shown target, and forgets a sandbox the server no longer lists", async () => {
    live.els["shellRestartBtn"]?.click();
    await vi.waitUntil(() => live.restarts.length === 1);
    expect(live.restarts).toEqual(["local"]);
    local = await resumedSocket(local);

    shell.showShellTarget("env-1", "dev box");
    const remote = await resumedSocket(local);
    live.restartAnswer = {
      status: "error",
      error: { message: "gone", code: "environment_not_found" },
    };
    live.els["shellRestartBtn"]?.click();
    const back = await resumedSocket(remote);
    expect(live.restarts).toEqual(["local", "env-1"]);
    expect(targetOf(back)).toBeNull();
    expect(select()).toBeNull();
    local = back;
  });

  it("names the target in the Restart confirmation, and says a sandbox's programs may keep running", async () => {
    live.els["shellRestartBtn"]?.click();
    await vi.waitUntil(() => live.restarts.length === 1);
    expect(live.questions[0]?.title).toBe("Restart the Local shell?");
    expect(live.questions[0]?.body).toBe("Anything running in it is killed.");
    local = await resumedSocket(local);

    shell.showShellTarget("env-1", "dev box");
    const remote = await resumedSocket(local);
    live.els["shellRestartBtn"]?.click();
    const restarted = await resumedSocket(remote);
    expect(live.restarts).toEqual(["local", "env-1"]);
    expect(live.questions[1]?.title).toBe("Restart the dev box shell?");
    expect(live.questions[1]?.body).toMatch(/may keep running: Stop the sandbox to end them\.$/);
    expect(live.questions[1]?.body).not.toMatch(/killed/);
    await backToLocal(restarted);
  });

  it("restarts nothing when the panel falls back to Local while the confirmation is open", async () => {
    shell.showShellTarget("env-1", "dev box");
    const remote = await resumedSocket(local);
    live.holdConfirm = true;
    live.els["shellRestartBtn"]?.click();
    await vi.waitUntil(() => live.answerConfirm !== null);
    push(view("available", []));
    const back = await resumedSocket(remote);
    expect(targetOf(back)).toBeNull();
    live.answerConfirm?.(true);
    await settle();
    expect(live.restarts, "the confirmed Restart reached Local").toEqual([]);
    local = back;
  });

  it("sends a Run clicked on another target while a sandbox Restart is out", async () => {
    shell.showShellTarget("env-1", "dev box");
    const remote = await resumedSocket(local);
    live.holdRestart = true;
    live.els["shellRestartBtn"]?.click();
    await vi.waitUntil(() => live.answerRestart !== null);
    choose("local");
    const back = await resumedSocket(remote);
    await vi.waitUntil(() => back.frames.some(isResize));
    await settle();
    live.runCb?.("ls");
    await settle();
    expect(back.hasInput(), "the Run went before the Restart answered").toBe(false);
    live.answerRestart?.();
    await settle();
    expect(back.inputIncludes("ls"), "the Run waits past the Restart's answer").toBe(true);
    push(view("available", []));
    expect(select()).toBeNull();
    local = back;
  });
});
