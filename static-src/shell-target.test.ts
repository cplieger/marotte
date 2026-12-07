// The Shell panel's target choice, driven over the bus as Settings drives it: a sandbox's shell connects with ?target=<id>, its Restart is a fresh session from
// the sandbox route rather than the local PTY's restart, and dropping it returns the panel to the local shell.
import { afterAll, describe, expect, it, vi } from "vitest";
import {
  FakeShellSocket,
  buildShellPanel,
  mountShellCSS,
  resumedSocket,
} from "./__test-helpers__/shell-socket.js";
import { BUS_SHELL_TARGET, emitBus } from "./bus.js";
import type * as Dom from "./dom.js";
import type * as Messages from "./messages.js";
import type * as Scroll from "./scroll.js";

const live = vi.hoisted(() => ({
  els: {} as Record<string, HTMLElement>,
  restarts: 0,
  reopened: [] as string[],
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
  getScrollEl: (): HTMLElement => document.createElement("div"),
}));
vi.mock("./scroll.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Scroll>()),
  shiftScroll: (): void => undefined,
}));
vi.mock("./confirm.js", () => ({ confirm: (): Promise<boolean> => Promise.resolve(true) }));
vi.mock("./actions/shell.js", () => ({
  restartShell: {
    dispatch: (): Promise<{ ok: boolean }> => {
      live.restarts++;
      return Promise.resolve({ ok: true });
    },
  },
}));
vi.mock("./actions/environments.js", () => ({
  openEnvironmentShell: {
    dispatch: ({ id }: { id: string }): Promise<{ target: string }> => {
      live.reopened.push(id);
      return Promise.resolve({ target: id });
    },
  },
}));

const styles = mountShellCSS();
afterAll(() => {
  for (const s of styles) {
    s.remove();
  }
  document.body.replaceChildren();
});

describe("the Shell panel's target", () => {
  it("names the target in the socket path only for a sandbox", async () => {
    const { shellWsPath, LOCAL_SHELL } = await import("./shell.js");
    expect(shellWsPath(LOCAL_SHELL)).toBe("/api/shell/ws");
    expect(shellWsPath("env 1")).toBe("/api/shell/ws?target=env%201");
  });

  it("connects a sandbox's shell, restarts it from the sandbox route, and returns to the local shell", async () => {
    vi.stubGlobal("WebSocket", FakeShellSocket);
    live.els = buildShellPanel();
    const header = document.createElement("div");
    header.append(live.els["shellKeysBtn"]!);
    document.body.append(header);
    const select = (): HTMLSelectElement | null => header.querySelector("select");
    expect(select(), "no target choice before a sandbox shell opens").toBeNull();
    const shell = await import("./shell.js");
    shell.initShellPanel();
    live.els["shellBtn"]?.click();
    const local = await resumedSocket();
    expect(new URL(local.url).search).toBe("");

    emitBus(BUS_SHELL_TARGET, { id: "env-1", label: "dev box" });
    const remote = await resumedSocket(local);
    expect(new URL(remote.url).searchParams.get("target")).toBe("env-1");
    expect(select()?.value).toBe("env-1");
    expect([...(select()?.options ?? [])].map((o) => o.textContent)).toEqual(["Local", "dev box"]);

    live.els["shellRestartBtn"]?.click();
    await vi.waitFor(() => expect(live.reopened).toEqual(["env-1"]));
    const reopened = await resumedSocket(remote);
    expect(new URL(reopened.url).searchParams.get("target")).toBe("env-1");
    expect(live.restarts).toBe(0);

    emitBus(BUS_SHELL_TARGET, { id: "env-1", label: null });
    const back = await resumedSocket(reopened);
    expect(new URL(back.url).search).toBe("");
    expect(select(), "the choice leaves with the last sandbox shell").toBeNull();
  });
});
