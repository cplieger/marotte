// Which loaded items of the workspace's composed configuration kiro-cli does not use (another layer replaced or
// switched them off), which skill and agent files it did not load at all, and the agent load errors it reported: one
// store, read by the Docs rows and the MCP cards.

import { el, signal, type ReadonlySignal } from "@cplieger/reactive";
import { apiGetTyped } from "./api-client.js";
import { BUS_PAGE_RESUMED, BUS_RECONCILE, onBus, onSSE } from "./bus.js";
import { decodeConfigStandingResponse } from "./wire/decoders.gen.js";
import type {
  AgentLoadError,
  ConfigStanding,
  ConfigStandingResponse,
  KiroDoc,
} from "./wire/types.gen.js";

interface StandingView {
  /** File-backed items, by the Docs row's `path`. */
  readonly files: ReadonlyMap<string, ConfigStanding>;
  /** MCP servers, by server name. */
  readonly servers: ReadonlyMap<string, ConfigStanding>;
  /** Agent load errors, by the Docs row's `path`, whatever that row's standing. */
  readonly loadErrors: ReadonlyMap<string, AgentLoadError>;
  /** The skill and agent files kiro-cli's last read loaded under `scope`; null before the first read. */
  readonly loaded: LoadedView | null;
}

interface LoadedView {
  readonly scope: string;
  readonly keys: ReadonlySet<string>;
  readonly readAtMs: number;
}

const MCP_SERVER_TYPE = "mcp-server";

const view = signal<StandingView>({
  files: new Map(),
  servers: new Map(),
  loadErrors: new Map(),
  loaded: null,
});

export const configStanding: ReadonlySignal<StandingView> = view;

let following = false;
/** Numbers each read so only the newest answer lands. */
let reads = 0;

/** The first and the longest wait before a failed newest read is retried, doubling between them. */
export const STANDING_RETRY_MIN_MS = 2_000;
export const STANDING_RETRY_MAX_MS = 60_000;
/** The wait before the next retry, 0 while the newest read landed. */
let retryMs = 0;
let retryTimer: ReturnType<typeof setTimeout> | undefined;

/** Re-read GET /api/config/standing. The first call also follows `config_standing_changed`, every stream gap and a
 *  page resume. A failed newest read keeps the last answer and is retried with a bounded backoff, and at once on a
 *  resume: the change it was sent for announces nothing again. */
export function refreshConfigStanding(): void {
  if (!following) {
    following = true;
    onSSE("config_standing_changed", refreshConfigStanding);
    // A gap may have swallowed the change signal, and the next one comes only on a change.
    onBus(BUS_RECONCILE, refreshConfigStanding);
    onBus(BUS_PAGE_RESUMED, () => {
      if (retryMs > 0) {
        refreshConfigStanding();
      }
    });
  }
  clearTimeout(retryTimer);
  retryTimer = undefined;
  const read = ++reads;
  void apiGetTyped("/api/config/standing", decodeConfigStandingResponse).then((d) => {
    if (read !== reads) {
      return;
    }
    if (d === null) {
      retryMs = Math.min(Math.max(2 * retryMs, STANDING_RETRY_MIN_MS), STANDING_RETRY_MAX_MS);
      retryTimer = setTimeout(refreshConfigStanding, retryMs);
      return;
    }
    retryMs = 0;
    view.value = toView(d);
  });
}

function toView(d: ConfigStandingResponse): StandingView {
  const files = new Map<string, ConfigStanding>();
  const servers = new Map<string, ConfigStanding>();
  for (const s of d.standing) {
    const into = s.type === MCP_SERVER_TYPE ? servers : files;
    if (!into.has(s.key)) {
      into.set(s.key, s);
    }
  }
  const loaded =
    d.loaded === undefined
      ? null
      : {
          scope: d.loaded.scope,
          keys: new Set(d.loaded.keys),
          readAtMs: Date.parse(d.loaded.read_at),
        };
  return { files, servers, loadErrors: new Map(Object.entries(d.load_errors)), loaded };
}

function layerName(s: ConfigStanding): string {
  if (s.decided_by_name !== "") {
    return s.decided_by_name;
  }
  return s.decided_by !== "" ? s.decided_by : "another layer";
}

/** The badge text: what became of the item, and the layer that decided it. */
export function standingLabel(s: ConfigStanding): string {
  switch (s.kind) {
    case "displaced":
      return `Replaced by ${layerName(s)}`;
    case "disabled":
      return `Off by ${layerName(s)}`;
    default:
      return "Not in use";
  }
}

/** The badge tooltip: the layer, and for a displaced item the compose rule that replaced it. */
export function standingDetail(s: ConfigStanding): string {
  const layer = layerName(s);
  switch (s.kind) {
    case "displaced": {
      const rule = s.compose ?? "";
      return rule === ""
        ? `${layer} has an item that replaces this one.`
        : `${layer} has an item that replaces this one (compose rule: ${rule}).`;
    }
    case "disabled":
      return `A ${layer} setting switched this off.`;
    default:
      return `kiro-cli loaded this but does not use it (${s.kind}, decided by ${layer}).`;
  }
}

export function standingBadge(s: ConfigStanding): HTMLElement {
  const badge = el("span", { className: "docs-badge docs-badge-standing" }, standingLabel(s));
  badge.setAttribute("data-tooltip", standingDetail(s));
  return badge;
}

/** The line a row shows under its badges for an agent file kiro-cli could not load. */
function loadErrorText(e: AgentLoadError): string {
  return `kiro-cli could not load this agent: ${e.error}`;
}

export const NOT_LOADED_LABEL = "Not loaded";

type JudgedDoc = Pick<KiroDoc, "category" | "path" | "modified_at" | "kas_refusal">;

/** Whether kiro-cli's last read left this skill or agent file unloaded. Only a row under the read's scope is judged,
 *  and only once its file predates the read, so a file written since waits for the next read. */
export function notLoaded(doc: JudgedDoc): boolean {
  const loaded = view.peek().loaded;
  if (
    loaded === null ||
    loaded.scope === "" ||
    (doc.category !== "skill" && doc.category !== "agent")
  ) {
    return false;
  }
  if (
    !doc.path.startsWith(`${loaded.scope}/`) ||
    loaded.keys.has(doc.path) ||
    doc.modified_at === undefined
  ) {
    return false;
  }
  const modifiedMs = Date.parse(doc.modified_at);
  return (
    !Number.isNaN(modifiedMs) && !Number.isNaN(loaded.readAtMs) && modifiedMs < loaded.readAtMs
  );
}

/** Each kas_refusal code's reason, worded for the row; the server's docs scan names the codes. */
const REFUSAL_TEXT = new Map<string, string>([
  ["skill_manifest_missing", "kiro-cli did not load this skill: its folder has no SKILL.md"],
  ["skill_front_matter_missing", "kiro-cli did not load this skill: SKILL.md has no front matter"],
  [
    "skill_fields_missing",
    "kiro-cli did not load this skill: its front matter needs a name and a description",
  ],
  [
    "skill_name_invalid",
    "kiro-cli did not load this skill: its name must be 1 to 64 lowercase letters, digits and single inner hyphens",
  ],
  [
    "skill_description_too_long",
    "kiro-cli did not load this skill: its description is over 1,024 characters",
  ],
  [
    "agent_cli_only",
    "kiro-cli did not load this agent: a .json agent with allowedTools or toolsSettings also needs a permissions block",
  ],
]);

/** Why a file did not load: kiro-cli's own load error when it sent one, else the rule the file breaks as marotte
 *  reads it, else a generic sentence. */
export function notLoadedText(doc: JudgedDoc, err?: AgentLoadError): string {
  if (err !== undefined) {
    return loadErrorText(err);
  }
  return REFUSAL_TEXT.get(doc.kas_refusal ?? "") ?? "kiro-cli did not load this file";
}
