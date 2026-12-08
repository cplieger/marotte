// What started an agent-initiated turn, read off its `turn_wake` entry: the header's one-line label
// and the message under it, and which workflow-message rows the wake draws in place of their own
// cards. Pure and DOM-free.

import { payloadOf } from "./turns.js";
import type { Turn } from "./turns.js";
import type { TurnState } from "./types.js";
import { touchTurn } from "./turn-revision.js";
import { isWakingRow, setWakingRow } from "./waking-rows.js";
import type { EntryTurnWake, WakeSteer } from "./wire/types.gen.js";

/** The line of a wake that names nothing marotte can show (`marotte.WakeFallbackLine`). */
export const WAKE_FALLBACK_LINE = "Agent-initiated turn";

/** What a wake calls a run whose name is not known yet (`marotte.wakeRunPlaceholder`). */
const WAKE_RUN_PLACEHOLDER = "A workflow";

const SEP = " \u00b7 ";

/** A run a wake names: the label's or a re-delivered row's. `name` is what the wake shows, the
 *  placeholder (`marotte.wakeRunName`) while `named` is false. */
export interface WakeRun {
  id: string;
  name: string;
  named: boolean;
}

function wakeRun(id: string | undefined, name: string | undefined): WakeRun {
  const named = name !== undefined && name !== "";
  return { id: id ?? "", name: named ? name : WAKE_RUN_PLACEHOLDER, named };
}

/** One re-delivered message: its run's name, then `rest`, then its text. */
export interface WakeRow {
  run: WakeRun;
  rest: string;
  text: string;
}

export interface WakeLine {
  /** The run the label opens with, when it names one; `rest` follows its name. */
  run?: WakeRun;
  rest: string;
  /** The whole one-line label: the run's name, then `rest`. */
  label: string;
  /** The message under the label, "" when the wake has none. */
  body: string;
  /** A re-delivery's messages, which `body` joins one per line. */
  rows?: WakeRow[];
  /** The wake names nothing marotte can show, so the header keeps the typed system line. */
  fallback: boolean;
  /** A workflow message started the turn, delivered or re-delivered; the header draws its glyph. */
  message: boolean;
}

/** The wake's label and message. The twin of `marotte.WakeLine`; `internal/chat/testdata/wake_line.json`
 *  pins both. */
export function wakeLine(w: EntryTurnWake): WakeLine {
  switch (w.reason) {
    case "step_message":
      return stepWakeLine(w);
    case "run_finished":
      return runFinishedLine(w);
    case "rewake":
      return rewakeLine(w.steers ?? []);
    case "job_ended":
      return JOB_ENDED;
    case "job_check_in":
      return JOB_CHECK_IN;
    case "unknown":
      return FALLBACK;
    default:
      w.reason satisfies never;
      return FALLBACK;
  }
}

const FALLBACK: WakeLine = {
  rest: WAKE_FALLBACK_LINE,
  label: WAKE_FALLBACK_LINE,
  body: "",
  fallback: true,
  message: false,
};

/** The twin of the Go `wakeJobEndedLine`: it names no job, which the job-ended row above it does. */
const JOB_ENDED_LINE = "A background job ended";

const JOB_ENDED: WakeLine = {
  rest: JOB_ENDED_LINE,
  label: JOB_ENDED_LINE,
  body: "",
  fallback: false,
  message: false,
};

/** The twin of the Go `wakeJobCheckInLine`. */
const JOB_CHECK_IN_LINE = "A background job is still running";

const JOB_CHECK_IN: WakeLine = {
  rest: JOB_CHECK_IN_LINE,
  label: JOB_CHECK_IN_LINE,
  body: "",
  fallback: false,
  message: false,
};

function named(run: WakeRun, rest: string, body: string, message: boolean): WakeLine {
  return { run, rest, label: run.name + rest, body, fallback: false, message };
}

function stepWakeLine(w: EntryTurnWake): WakeLine {
  const s = w.steers?.[0];
  if (s === undefined) {
    return FALLBACK;
  }
  const run = wakeRun(s.run, s.run_name);
  const loop = w.loop ?? "";
  const max = w.max_iterations ?? 0;
  if (w.note === "repeat_cap" && loop !== "" && max > 0) {
    return named(run, ` paused: ${loop} reached its round limit (${String(max)})`, "", true);
  }
  const from = SEP + (s.step ?? "");
  if (w.note === "network") {
    return named(run, `${from} is waiting for the network`, s.text, true);
  }
  if (w.note === "network_lost") {
    return named(run, `${from} lost the network`, s.text, true);
  }
  if (s.severity === "warning") {
    return named(run, `${from} asks you`, s.text, true);
  }
  if (s.severity === "error") {
    return named(run, `${from} reports an error`, s.text, true);
  }
  return named(run, `${from} to you`, s.text, true);
}

function runFinishedLine(w: EntryTurnWake): WakeLine {
  const id = w.run ?? "";
  if (id === "") {
    return FALLBACK;
  }
  const run = wakeRun(id, w.run_name);
  const byUser = w.initiator === "user";
  let rest: string;
  switch (w.run_status) {
    case "completed":
      if (byUser && (w.stop_node ?? "") !== "") {
        return named(run, ` completed after you marked step ${w.stop_node ?? ""} done`, "", false);
      }
      if (byUser) {
        return named(run, " marked complete by you", "", false);
      }
      rest = " completed";
      break;
    case "failed":
      rest = " failed";
      break;
    case "aborted":
    case "cancelled":
      rest = byUser ? " stopped by you" : " stopped";
      break;
    default:
      return FALLBACK;
  }
  const reason = (w.stop_reason ?? "").replace(LABEL_SPACE, " ").replace(/^ | $/gu, "");
  return named(run, reason === "" ? rest : `${rest}: ${reason}`, "", false);
}

/** Go's unicode.IsSpace set, the twin's strings.Fields: JS `\s` adds U+FEFF and lacks U+0085. */
const LABEL_SPACE = /[\t\n\v\f\r \u0085\u00a0\u1680\u2000-\u200a\u2028\u2029\u202f\u205f\u3000]+/gu;

function rewakeLine(steers: readonly WakeSteer[]): WakeLine {
  if (steers.length === 0) {
    return FALLBACK;
  }
  const label =
    steers.length === 1
      ? "Resumed with 1 workflow message you stopped before it was read"
      : `Resumed with ${String(steers.length)} workflow messages you stopped before they were read`;
  const rows = steers.map((s): WakeRow => {
    return {
      run: wakeRun(s.run, s.run_name),
      rest: `${SEP}${s.step ?? ""}: `,
      text: s.text,
    };
  });
  const body = rows.map((r) => r.run.name + r.rest + r.text).join("\n");
  return { rest: label, label, body, rows, fallback: false, message: true };
}

/** What the wake says as one string, label then message, for the rail and Copy as text; "" for a
 *  turn whose wake names nothing. */
export function wakeText(t: Turn): string {
  if (t.wake === undefined) {
    return "";
  }
  const line = wakeLine(t.wake);
  if (line.fallback) {
    return "";
  }
  return line.body === "" ? line.label : `${line.label}\n${line.body}`;
}

/** The rows a wake draws in its header in place of their own cards (`marotte.WakeDrawnSteers`). */
function drawnSteers(w: EntryTurnWake): readonly WakeSteer[] {
  return w.reason === "step_message" || w.reason === "rewake" ? (w.steers ?? []) : [];
}

/** Mark every held `steer` row a held wake draws (`isWakingRow`), and unmark the rest, so a rewound
 *  wake's row draws again. Idempotent; the ids marked now. */
export function markWakingRows(turns: Iterable<TurnState>): ReadonlySet<string> {
  const held = [...turns];
  const ids = new Set<string>();
  for (const t of held) {
    for (const e of t.entries) {
      const w = payloadOf(e, "turn_wake");
      if (w !== undefined) {
        for (const s of drawnSteers(w)) {
          ids.add(s.id);
        }
      }
    }
  }
  for (const t of held) {
    for (const e of t.entries) {
      if (e.kind === "steer" && isWakingRow(e) !== ids.has(e.id)) {
        setWakingRow(e, ids.has(e.id));
        touchTurn(t);
      }
    }
  }
  return ids;
}
