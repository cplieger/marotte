// vitest bounds a browser file's tests and hooks with timers inside its page, so a Chromium page that
// stops running tasks (seen during `page.viewport()`) leaves the file, and the run, waiting forever:
// once the page acks a file, nothing on the Node side bounds its answer.
import { execFileSync } from "node:child_process";
import type {
  ReportedHookContext,
  Reporter,
  TestCase,
  TestModule,
  TestSuite,
  Vite,
} from "vitest/node";

/** The longest a running file, or a run with no file running, may send no event. 30 s above the suite's
 *  longest hook timeout (120 s, in `frame-dispatch.test.ts`) and a cold module import; a hook gets no
 *  allowance of its own, so a hook timeout above this needs it raised. */
export const SILENCE_FLOOR_MS = 150_000;

/** Time for a timed-out test's result to reach Node: its afterEach hooks and the runner's batched update. */
export const RESULT_SLACK_MS = 30_000;

export const CHECK_EVERY_MS = 5_000;

/** The exit code of a run whose browser stopped: its processes used no processor time, so no test and no code of ours
 *  was at work, and `scripts/test.ts` runs the suite once more. A page that is busy, or a test that waits, exits 1. */
export const BROWSER_STOPPED = 75;

/** Processor seconds over the snapshot's 5 s from which a process counts as at work. */
const BUSY_SECONDS = 2;

interface Snapshot {
  readonly text: string;
  readonly busy: boolean;
}

/** Marks an instance across module copies: each project with its own Vite server (every browser project)
 *  evaluates the config, and so this module, again. */
const BRAND = Symbol.for("marotte.stall-watchdog");

interface Running {
  readonly module: TestModule;
  last: number;
  doing: string;
  /** The silence each running test may keep, by test id. */
  readonly tests: Map<string, number>;
}

/** The silence a running test may keep: every attempt running to its timeout, plus the slack. */
export function testSilenceMs(test: TestCase): number {
  const { timeout, retry, repeats } = test.options;
  const retries = typeof retry === "number" ? retry : (retry?.count ?? 0);
  const attempts = (1 + retries) * (1 + (repeats ?? 0));
  return (timeout ?? test.project.config.testTimeout) * attempts + RESULT_SLACK_MS;
}

/** Fails a `--run` whose running file sends no event for longer than it may stay silent, or that sends
 *  none at all for the floor while no file runs, naming what it last did, instead of leaving the run to
 *  the CI job's timeout. */
export class StallWatchdog implements Reporter {
  readonly [BRAND] = true;
  private readonly running = new Map<string, Running>();
  private timer: ReturnType<typeof setInterval> | undefined;
  private open = false;
  private last = 0;
  private doing = "";
  private readonly now: () => number;
  private readonly snapshot: () => Snapshot;

  constructor({
    now = () => performance.now(),
    snapshot = processSnapshot,
  }: { now?: () => number; snapshot?: () => Snapshot } = {}) {
    this.now = now;
    this.snapshot = snapshot;
  }

  onTestRunStart(): void {
    this.open = true;
    this.last = this.now();
    this.doing = "the run started";
    this.timer ??= setInterval(() => {
      const stall = this.check(this.now());
      if (stall !== undefined) {
        this.stop();
        const { text, busy } = this.snapshot();
        fail(`${stall}\n${text}`, busy ? 1 : BROWSER_STOPPED);
      }
    }, CHECK_EVERY_MS).unref();
  }

  onTestRunEnd(): void {
    this.stop();
  }

  onTestModuleQueued(module: TestModule): void {
    this.running.set(module.id, { module, last: 0, doing: "", tests: new Map() });
    this.touch(module, "its import started");
  }

  onTestModuleCollected(module: TestModule): void {
    this.touch(module, "its import ended");
  }

  onTestModuleStart(module: TestModule): void {
    this.touch(module, "its tests started");
  }

  onTestModuleEnd(module: TestModule): void {
    this.touch(module, "it ended");
    this.running.delete(module.id);
  }

  onTestSuiteReady(suite: TestSuite): void {
    this.touch(suite.module, `suite "${suite.fullName}" started`);
  }

  onTestSuiteResult(suite: TestSuite): void {
    this.touch(suite.module, `suite "${suite.fullName}" ended`);
  }

  onHookStart(hook: ReportedHookContext): void {
    this.touch(moduleOf(hook), `${hook.name} hook started`);
  }

  onHookEnd(hook: ReportedHookContext): void {
    this.touch(moduleOf(hook), `${hook.name} hook ended`);
  }

  onTestCaseReady(test: TestCase): void {
    this.touch(test.module, `test "${test.fullName}" started`)?.tests.set(
      test.id,
      testSilenceMs(test),
    );
  }

  onTestCaseResult(test: TestCase): void {
    this.touch(test.module, `test "${test.fullName}" ended`)?.tests.delete(test.id);
  }

  /** What stalled at `now`, or undefined while every running file, and an open run with none, is inside its silence. */
  check(now: number): string | undefined {
    const secs = (since: number): string => String(Math.round((now - since) / 1000));
    const lines = [...this.running.values()]
      .filter((r) => now - r.last > Math.max(SILENCE_FLOOR_MS, ...r.tests.values()))
      .map((r) => `  ${label(r.module)}: silent ${secs(r.last)}s since ${r.doing}`);
    if (this.open && this.running.size === 0 && now - this.last > SILENCE_FLOOR_MS) {
      lines.push(
        `  no file running: the run sent no event for ${secs(this.last)}s since ${this.doing}`,
      );
    }
    if (lines.length === 0) {
      return undefined;
    }
    return [
      "Stall watchdog: the run sent no event for longer than its tests and hooks may take,",
      "so a page or worker stopped answering. Failing the run instead of waiting for the job timeout.",
      ...lines,
    ].join("\n");
  }

  private stop(): void {
    clearInterval(this.timer);
    this.timer = undefined;
    this.open = false;
    this.running.clear();
  }

  private touch(module: TestModule, doing: string): Running | undefined {
    this.last = this.now();
    this.doing = `${label(module)} ${doing}`;
    const r = this.running.get(module.id);
    if (r !== undefined) {
      r.last = this.last;
      r.doing = doing;
    }
    return r;
  }
}

function label(module: TestModule): string {
  return `${module.project.name} ${module.relativeModuleId}`;
}

function moduleOf(hook: ReportedHookContext): TestModule {
  return hook.entity.type === "module" ? hook.entity : hook.entity.module;
}

/** This process's descendants (the browsers) twice, 5 s apart: a renderer whose processor seconds grow between
 *  the two is busy, one whose seconds hold is blocked. */
function processSnapshot(): Snapshot {
  const take = (): { text: string; seconds: Map<number, number> } => {
    try {
      const [header = "", ...rows] = execFileSync(
        "ps",
        ["-eo", "pid,ppid,stat,cputimes,etime,args"],
        { encoding: "utf8" },
      ).split("\n");
      const procs = rows.map((row) => {
        const [pid = "0", ppid = "0", , cpu = "0", , ...args] = row.trim().split(/\s+/);
        return {
          row,
          pid: Number(pid),
          ppid: Number(ppid),
          cpu: Number(cpu),
          args: args.join(" "),
        };
      });
      const ours = new Set([process.pid]);
      for (let size = 0; size !== ours.size;) {
        size = ours.size;
        for (const p of procs) if (ours.has(p.ppid)) ours.add(p.pid);
      }
      const isThisPs = (p: (typeof procs)[number]): boolean =>
        p.ppid === process.pid && p.args.startsWith("ps -eo");
      const tree = procs.filter((p) => p.pid !== process.pid && ours.has(p.pid) && !isThisPs(p));
      return {
        text: [header, ...tree.map((p) => p.row.slice(0, 200))].join("\n"),
        seconds: new Map(tree.map((p) => [p.pid, p.cpu])),
      };
    } catch (e) {
      return { text: `ps failed: ${String(e)}`, seconds: new Map() };
    }
  };
  const first = take();
  Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, 5_000);
  const second = take();
  return {
    text: `${first.text}\n-- 5 s later --\n${second.text}`,
    busy: atWork(first.seconds, second.seconds),
  };
}

/** Whether a process used the processor between two looks at their seconds by pid. Without a process to look at,
 *  nothing says that the browser stopped, which counts as at work. */
export function atWork(
  first: ReadonlyMap<number, number>,
  second: ReadonlyMap<number, number>,
): boolean {
  return (
    first.size === 0 ||
    second.size === 0 ||
    [...second].some(([pid, s]) => s - (first.get(pid) ?? 0) >= BUSY_SECONDS)
  );
}

/** Exits with `code` once the report has reached stderr: a pipe write is asynchronous on POSIX, so exiting at once
 *  can cut it off (https://nodejs.org/api/process.html#a-note-on-process-io). */
function fail(report: string, code: number): void {
  process.exitCode = code;
  process.stderr.write(`\n${report}\n`, () => process.exit(code));
}

/** Installs one {@link StallWatchdog} in a `--run` with no inspector, whichever `--reporter` the command
 *  line names (a CLI reporter list replaces the config's). */
export function stallWatchdog(): Vite.Plugin {
  return {
    name: "marotte:stall-watchdog",
    configureVitest({ vitest }) {
      const { config } = vitest;
      // The hook runs once per project.
      if (
        config.watch ||
        config.inspector.enabled === true ||
        config.reporters.some((r) => BRAND in r)
      ) {
        return;
      }
      config.reporters.push(new StallWatchdog());
    },
  };
}
