// The library guarantee the own-turn void line rests on (redesign note "Bot turn liveness"): a connection's
// non-resumed `hello` lifecycle record reaches the application before that connection's frames and before every
// revalidation run that starts after it, a queued run whose cause a later wake replaced included, on the per-tab
// stream and on the SharedWorker path alike. Driven against `@cplieger/sse`'s own stream, host and tab.

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import {
  type Frame,
  type LifecycleEvent,
  type RevalidateContext,
  type Stream,
  type TabAttachment,
  type VisibilityEvent,
  type WorkerHost,
  attachToWorker,
  createStream,
  createVersionMap,
  createVisibilityManager,
  createWorkerHost,
} from "@cplieger/sse";

import { EPOCH_A, createScriptedFetch, type ScriptedFetch } from "./__test-helpers__/sse-fetch.js";
import { until } from "./__test-helpers__/until.js";

let scripted: ScriptedFetch;
let log: string[];
let release: () => void;
let gate: Promise<void>;
let show: (ev: VisibilityEvent) => void;
let cleanup: (() => void)[];

/** A visibility source the case drives: always visible, and `show` emits an event. */
function drivenVisibility() {
  const listeners = new Set<(ev: VisibilityEvent) => void>();
  show = (ev) => {
    for (const l of listeners) {
      l(ev);
    }
  };
  return createVisibilityManager({
    visible: () => true,
    listen(cb) {
      listeners.add(cb);
      return () => listeners.delete(cb);
    },
  });
}

function onLifecycle(ev: LifecycleEvent): void {
  if (ev.kind === "hello") {
    log.push(`hello resumed=${String(ev.resumed)} head=${ev.head}`);
  }
}

function onFrame(frame: Frame): void {
  log.push(`frame ${frame.data}`);
}

/** The first run is held at `gate`, so the next connection's hello run queues behind it. */
async function revalidate(ctx: Pick<RevalidateContext, "cause" | "generation">): Promise<void> {
  const first = !log.some((l) => l.startsWith("run "));
  log.push(`run ${ctx.cause} g${String(ctx.generation)}`);
  if (first) {
    await gate;
  }
}

function at(entry: string): number {
  const i = log.indexOf(entry);
  expect(i, `${entry} in ${JSON.stringify(log)}`).toBeGreaterThanOrEqual(0);
  return i;
}

beforeEach(() => {
  scripted = createScriptedFetch();
  vi.stubGlobal("fetch", scripted.fetch);
  log = [];
  cleanup = [];
  gate = new Promise((resolve) => {
    release = resolve;
  });
});

afterEach(() => {
  release();
  for (const c of cleanup) {
    c();
  }
  vi.unstubAllGlobals();
});

/** Connection 1 opens and its hello run is held; connection 2 opens with a fresh hello, a pageshow replaces its
 *  queued run's cause, and a frame arrives while the first run is still held. `reconnect` opens connection 2. */
async function queuedSequence(reconnect: () => void): Promise<void> {
  await until(() => scripted.connections.length === 1, "the first connection");
  scripted.connections[0]?.hello({ head: "1" });
  await until(() => log.includes("run hello g1"), "the first hello run");
  reconnect();
  await until(() => scripted.connections.length === 2, "the second connection");
  const second = scripted.connections[1];
  second?.hello({ head: "2" });
  await until(() => log.includes("hello resumed=false head=2"), "the second hello record");
  show("pageshow");
  second?.frame({ n: 2 }, `${EPOCH_A}:3`);
  await new Promise((r) => setTimeout(r, 20));
  expect(
    log.filter((l) => l.startsWith("run ")),
    "the second run is queued behind the first",
  ).toEqual(["run hello g1"]);
  release();
  await until(() => log.includes('frame {"n":2}'), "the second connection's frame");
  await until(() => log.filter((l) => l.startsWith("run ")).length === 2, "the queued run");
}

describe("a non-resumed hello record precedes that connection's runs and frames", () => {
  it("on the per-tab stream, a queued run whose cause a wake replaced included", async () => {
    const stream: Stream = createStream({
      url: "/api/events",
      versions: createVersionMap(),
      onFrame,
      onLifecycle,
      revalidate,
      visibility: drivenVisibility(),
    });
    cleanup.push(() => stream.stop());
    stream.start();
    await queuedSequence(() => stream.reconnect());

    const hello = at("hello resumed=false head=2");
    expect(at('frame {"n":2}')).toBeGreaterThan(hello);
    expect(log.at(-1), "the queued hello run carries the wake's cause").toBe("run pageshow g2");
    expect(log.length - 1).toBeGreaterThan(hello);
  });

  it("on the SharedWorker path, the host's queued run reaching the tab after the record", async () => {
    const host: WorkerHost = createWorkerHost({
      url: "/api/events",
      versions: createVersionMap(),
      revalidate: (ctx, tabs) => tabs.run(ctx),
    });
    const tab: TabAttachment = attachToWorker({
      supported: true,
      spawn: () => {
        const channel = new MessageChannel();
        host.attach(channel.port2);
        return { port: channel.port1, addEventListener: () => undefined };
      },
      fallback: () => {
        throw new Error("the worker path is under test");
      },
      onFrame,
      onLifecycle,
      revalidate,
      visibility: drivenVisibility(),
      scope: null,
    });
    cleanup.push(() => tab.detach());
    cleanup.push(() => host.close());
    await queuedSequence(() => host.stream().reconnect());

    const hello = at("hello resumed=false head=2");
    expect(at('frame {"n":2}')).toBeGreaterThan(hello);
    expect(log.at(-1), "the queued hello run carries the wake's cause").toBe("run pageshow g2");
    expect(log.length - 1).toBeGreaterThan(hello);
  });
});
