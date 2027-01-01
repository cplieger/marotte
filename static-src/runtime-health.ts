// Degraded-runtime banner (degraded-not-dead start).

import { apiGetOrError } from "./api-client.js";
import { showBanner, clearBannerCodes, GLOBAL_BANNER } from "./banner-stack.js";
import { onBus, onSSE, BUS_RECONCILE } from "./bus.js";
import { checkConditions } from "./conditions.js";
import { showKeyFile } from "./key-file.js";
import { LOST_TEXT, lostWays, storeLost } from "./lost-store.js";
import { openSetting } from "./settings-highlight.js";
import { getVersions } from "./versions.js";
import type { BannerLevel } from "./types.js";

const CODE = "runtime_degraded";

/** The reason prefix every kiro-cli readiness verdict shares. It is what separates a kiro-cli
 *  verdict from the server's own startup/shutdown 503 (`starting up or shutting down`), which
 *  must NOT raise this banner. */
const KIRO_REASON_PREFIX = "kiro-cli";

/** The sign-in family's prefix (internal/server/authready.go `reasonSignIn`). */
const AUTH_REASON_PREFIX = "sign-in required";

/** The server could not open the database of the chats (internal/server/authready.go `reasonChats`). */
const CHATS_REASON = "chats cannot be opened";

/** Before the server serves, and once it stops (internal/server/server.go). */
const STARTING_REASON = "starting up or shutting down";

/** The code of data that is gone, while nobody has chosen between a backup and a fresh start. */
const LOST = "store_lost";

/** The code of one of marotte's own jobs that hangs. Its sentence names the job. */
const STALLED = "loop_stalled";

/** A reason that is "code: sentence" (internal/conditions). */
const CODED = /^([a-z][a-z0-9_]*): (.*)$/u;

interface RuntimeState {
  readonly message: string;
  readonly level: BannerLevel;
}

// Installing and retrying are expected states with nothing for the user to do, so they are
// informational; the two dead ends are errors.
const STATES: Record<string, RuntimeState> = {
  "kiro-cli installing": {
    message:
      "The kiro-cli agent runtime is downloading, so chats cannot start yet. " +
      "This is normal on a first boot. It's a few hundred megabytes, and this banner clears itself.",
    level: "info",
  },
  "kiro-cli install retrying": {
    message:
      "The kiro-cli agent runtime failed to install and is being retried, so chats cannot start yet. " +
      "No action is needed unless it keeps failing. If it does, check the container logs.",
    level: "info",
  },
  "kiro-cli required settings not enforced": {
    message:
      "The kiro-cli agent runtime is installed, but its auto-update could not be switched off, " +
      "so chats stay blocked. A self-replacing binary would break the pinned version. Check the container logs.",
    level: "error",
  },
};

const CHATS: RuntimeState = {
  message:
    "marotte cannot open its chats, so it shows none and none can start. It deleted nothing. " +
    "Check the container logs for the reason, then restart the container.",
  level: "error",
};

const FALLBACK: RuntimeState = {
  message:
    "The kiro-cli agent runtime is not installed, so chats cannot start. " +
    "The install failed and its retries are exhausted. Check the container logs, then restart the container to try again.",
  level: "error",
};

/** Shape of /healthz's JSON body (both 200 and 503). */
interface HealthBody {
  reasons?: unknown;
}

// The sidebar status card reads connection / agent runtime / account, and the middle line had no
// writer from the first commit — it showed a literal "-" forever, because the readiness verdict it
// wanted did not exist until the install moved into the server.

const LINE_READY = "kiro-cli ready";
const LINE_SIGNED_OUT = "kiro-cli signed out";

/** Neither ready nor degraded: the server is starting up or shutting down, or the probe never
 *  reached it. The connection line above carries that story. */
const LINE_UNKNOWN = "kiro-cli unknown";

let runtimeLine = LINE_UNKNOWN;

/** The agent-runtime line as of the last probe. Painted by status.ts. The READY line names the
 *  version, because "which kiro-cli am I talking to" is the question this line gets asked and
 *  the answer was two clicks away in own wording rendered verbatim (see the header), and a
 *  version appended to `kiro-cli installing` would name the pin rather than anything running. */
export function runtimeStatusLine(): string {
  if (runtimeLine !== LINE_READY) {
    return runtimeLine;
  }
  const build = getVersions().kiroCli;
  return build === "" ? LINE_READY : `kiro-cli ${build} ready`;
}

function reasonsOf(body: unknown): string[] {
  if (typeof body === "object" && body !== null) {
    const reasons = (body as HealthBody).reasons;
    if (Array.isArray(reasons)) {
      return reasons.filter((r) => typeof r === "string");
    }
  }
  return [];
}

/** The status card's line. What is wrong with marotte itself says nothing against the runtime. */
function lineOf(ok: boolean, reasons: readonly string[]): string {
  const kiro = reasons.find((r) => r.startsWith(KIRO_REASON_PREFIX));
  if (kiro !== undefined) {
    return kiro;
  }
  if (reasons.some((r) => r.startsWith(AUTH_REASON_PREFIX))) {
    return LINE_SIGNED_OUT;
  }
  return ok || (reasons.length > 0 && !reasons.includes(STARTING_REASON))
    ? LINE_READY
    : LINE_UNKNOWN;
}

/** The banner over what blocks every chat, if something does. */
function degraded(reasons: readonly string[]): RuntimeState | undefined {
  if (reasons.includes(CHATS_REASON)) {
    return CHATS;
  }
  const kiro = reasons.find((r) => r.startsWith(KIRO_REASON_PREFIX));
  // An unknown kiro-cli reason falls back to the terminal wording rather than being ignored: a
  // state the server can report and the client cannot name still blocks chats, and saying so is
  // better than silence.
  return kiro === undefined ? undefined : (STATES[kiro] ?? FALLBACK);
}

/** Banners a fault that blocks every chat. Not dismissible: it clears itself on the next check after recovery. */
function showDegraded(state: RuntimeState): void {
  showBanner(GLOBAL_BANNER, CODE, state.message, state.level, false, {
    label: "Run diagnostics",
    onClick: () => {
      openSetting("general", "diagnostics-run");
    },
  });
}

/** How long to wait before the FIRST re-probe of an unready runtime. A kiro-cli install is
 *  minutes of work, so this is about how fast the banner should disappear once it finishes
 *  rather than about catching a transition. */
const UNREADY_POLL_MS = 10_000;

/** The steady-state interval the re-probe backs off to, and the reason there is one: an install
 *  converges in minutes, while a page left open against a stopped server never does — at a flat
 *  10s that tab issues one /healthz every 10s for as long as it is open. */
const UNREADY_POLL_MAX_MS = 120_000;

/** A single slot rather than a repeating interval, so a slow probe can never overlap the next one
 *  and a ready answer ends the chain by simply not re-arming. */
let unreadyTimer: ReturnType<typeof setTimeout> | undefined;

/** Consecutive unready answers, which is what the backoff is a function of. Reset by any ok
 *  answer, so a runtime that recovers and degrades again gets the fast interval back rather than
 *  inheriting the previous outage's ceiling. */
let unreadyStreak = 0;

/** Re-arm (or cancel) the unready re-probe. Always cancels first, so the boot probe, a transport
 *  gap and a poll tick all converge on one timer. */
function armUnreadyPoll(unready: boolean): void {
  if (unreadyTimer !== undefined) {
    clearTimeout(unreadyTimer);
    unreadyTimer = undefined;
  }
  if (!unready) {
    unreadyStreak = 0;
    return;
  }
  const delay = Math.min(UNREADY_POLL_MS * 2 ** unreadyStreak, UNREADY_POLL_MAX_MS);
  unreadyStreak += 1;
  unreadyTimer = setTimeout(() => {
    unreadyTimer = undefined;
    void checkRuntimeHealth();
  }, delay);
}

/** Probe /healthz once and reconcile the degraded banner. */
export async function checkRuntimeHealth(): Promise<void> {
  const res = await apiGetOrError<HealthBody>("/healthz");
  // Re-armed before the branching, because every non-ok answer wants another look: the two named
  // families below AND a startup/shutdown 503, which raises no banner and is exactly the window an
  // install begins in.
  armUnreadyPoll(!res.ok);
  const reasons = reasonsOf(res.body);
  const codes = new Set<string>();
  const stalled: string[] = [];
  for (const reason of reasons) {
    const [, code, sentence = ""] = CODED.exec(reason) ?? [];
    if (code !== undefined) {
      codes.add(code);
    }
    if (code === STALLED) {
      stalled.push(sentence);
    }
  }
  void showKeyFile([...codes], () => void checkRuntimeHealth());
  storeLost.value = codes.has(LOST);
  if (storeLost.peek()) {
    showBanner(GLOBAL_BANNER, LOST, LOST_TEXT, "error", false, undefined, lostWays());
  } else {
    clearBannerCodes(GLOBAL_BANNER, [LOST]);
  }
  if (stalled.length > 0) {
    showBanner(GLOBAL_BANNER, STALLED, stalled.join(" "), "error", false);
  } else {
    clearBannerCodes(GLOBAL_BANNER, [STALLED]);
  }
  runtimeLine = lineOf(res.ok, reasons);
  // Healthy, a network failure and a startup or shutdown 503 show none. The transient cases re-assert on the next gap
  // check if still degraded; a stale banner over a working runtime is the worse failure mode. signin-health.ts owns the
  // sign-in's, and behind a loss nothing else helps.
  const state = storeLost.peek() ? undefined : degraded(reasons);
  if (state === undefined) {
    clearBannerCodes(GLOBAL_BANNER, [CODE]);
  } else {
    showDegraded(state);
  }
  if (codes.size > 0) {
    void checkConditions();
  }
}

/** Wire the boot probe + the re-probe on a whole reconcile. Called once from app.ts. */
export function initRuntimeHealth(): void {
  void checkRuntimeHealth();
  onBus(BUS_RECONCILE, () => {
    void checkRuntimeHealth();
  });
  onSSE("conditions_changed", () => {
    void checkRuntimeHealth();
  });
}
