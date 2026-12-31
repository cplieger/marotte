// What this page reads of the calls below /api/settings/ (storewire/settingsapi), checked by hand: their types are the
// library's, not marotte's wire.

import { apiGet, apiPostTypedOrError } from "./api-client.js";
import { seg } from "./path-segment.js";

export type Values = Readonly<Record<string, unknown>>;

/** What marotte holds back until a person has confirmed the settings, by its cause. */
export type Effect = "deletes" | "trusts" | "shares" | "starts";

export interface SectionList {
  /** What a yes is about. The values are read after it. */
  readonly tag: string;
  readonly waits: readonly Effect[];
  /** What each setting deletes once somebody has said yes. */
  readonly losses: ReadonlyMap<string, Loss>;
  /** The settings behind each effect. */
  readonly rests: readonly { effect: Effect; section: string; fields: readonly string[] }[];
}

const EFFECTS: readonly Effect[] = ["deletes", "trusts", "shares", "starts"];

export function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

function listOf(v: unknown): readonly unknown[] {
  return Array.isArray(v) ? v : [];
}

function textsOf(v: unknown): string[] {
  return listOf(v).filter((x) => typeof x === "string");
}

export function decodeSections(data: unknown): SectionList {
  if (!isRecord(data) || typeof data["tag"] !== "string") {
    throw new Error("no list of sections");
  }
  const waits = textsOf(data["waits"]);
  const rests = listOf(data["sections"])
    .filter(isRecord)
    .flatMap((s) =>
      listOf(s["effects"])
        .filter(isRecord)
        .map((e) => ({
          effect: EFFECTS.find((known) => known === e["effect"]),
          section: String(s["name"]),
          fields: textsOf(e["fields"]),
        })),
    )
    .flatMap((r) => (r.effect === undefined ? [] : [{ ...r, effect: r.effect }]));
  const losses = listOf(data["sections"])
    .filter(isRecord)
    .flatMap((s) => listOf(s["deletes"]).filter(isRecord))
    .map((l): [string, Loss] => [String(l["field"]), lossIn(l)]);
  return {
    tag: data["tag"],
    waits: EFFECTS.filter((e) => waits.includes(e)),
    losses: new Map(losses),
    rests,
  };
}

/** The values of a section, and what a save of it goes by. */
export interface Section {
  readonly value: Values;
  readonly tag: string;
}

export function decodeSection(data: unknown): Section {
  if (!isRecord(data) || !isRecord(data["value"]) || typeof data["tag"] !== "string") {
    throw new Error("no section");
  }
  return { value: data["value"], tag: data["tag"] };
}

/** What a save deletes a day after it: how many, null when nobody could count them, and since when the oldest is
 *  unused. */
export interface Loss {
  readonly count: number | null;
  readonly oldestAt: number | null;
}

/** What saving `value` as `section` would delete, count 0 for nothing. */
export async function lossOf(section: string, value: Values): Promise<Loss> {
  // The server reads each chat for it.
  const r = await apiPostTypedOrError(
    `/api/settings/${seg(section)}/check`,
    { value },
    decodeLoss,
    undefined,
    60_000,
  );
  return r.data ?? { count: null, oldestAt: null };
}

function decodeLoss(data: unknown): Loss {
  const lost = listOf(isRecord(data) ? data["warnings"] : null)
    .filter(isRecord)
    .find((w) => w["code"] === "save_deletes");
  if (lost === undefined) {
    return { count: 0, oldestAt: null };
  }
  return lossIn(lost);
}

/** The count in the list of the sections where the server could not count (internal/settings uncounted). */
const UNCOUNTED = 2_147_483_647;

function lossIn(l: Record<string, unknown>): Loss {
  const count = l["count"];
  const at = Date.parse(String(l["oldest_at"]));
  if (typeof count !== "number") {
    throw new Error("a loss without a number");
  }
  return { count: count === UNCOUNTED ? null : count, oldestAt: Number.isNaN(at) ? null : at };
}

/** What a file of settings would change. */
export interface CheckedFile {
  readonly changed: readonly { section: string; fields: readonly string[]; after: Values }[];
  /** The tables beside the settings that would change. */
  readonly tables: readonly string[];
  /** What the new values delete, by "section.field". */
  readonly losses: ReadonlyMap<string, Loss>;
  /** The paths of the values that marotte does not take. */
  readonly refused: readonly string[];
  /** How many settings and tables this version does not know. */
  readonly unknown: number;
  readonly tag: string;
}

export function decodeCheckedFile(data: unknown): CheckedFile {
  if (!isRecord(data) || typeof data["tag"] !== "string") {
    throw new Error("no answer to a file of settings");
  }
  const { changed, after, fields, unknown } = data;
  return {
    changed: Object.entries(isRecord(changed) ? changed : {})
      .map(([section, names]) => {
        const values = isRecord(after) ? after[section] : null;
        return { section, fields: textsOf(names), after: isRecord(values) ? values : {} };
      })
      .filter((c) => c.fields.length > 0),
    tables: listOf(data["tables"])
      .filter(isRecord)
      .map((t) => String(t["name"])),
    losses: new Map(
      listOf(data["warnings"])
        .filter(isRecord)
        .filter((w) => w["code"] === "save_deletes" && typeof w["count"] === "number")
        .map((w) => [String(w["field"]), lossIn(w)]),
    ),
    refused: Object.keys(isRecord(fields) ? fields : {}),
    unknown: Object.values(isRecord(unknown) ? unknown : {}).reduce<number>(
      (n, x) => n + Number(x),
      0,
    ),
    tag: data["tag"],
  };
}

export interface Change {
  readonly at: number;
  readonly by: string;
  readonly fields: readonly string[];
}

/** Some of the last changes, the newest first. */
export interface Changes {
  readonly items: readonly Change[];
  /** What the read of the ones before them goes by, "" for none. */
  readonly next: string;
}

/** The last changes, or those before `cursor`, or null when they cannot be read. */
export async function readChanges(cursor = ""): Promise<Changes | null> {
  const from = cursor === "" ? "" : `&cursor=${encodeURIComponent(cursor)}`;
  const answer: unknown = await apiGet(`/api/settings/changes?limit=50${from}`);
  if (!isRecord(answer)) {
    return null;
  }
  const next = answer["next_cursor"];
  return {
    items: listOf(answer["items"])
      .filter(isRecord)
      .map((c) => ({
        at: Date.parse(String(c["at"])),
        by: String(c["by"]),
        fields: textsOf(c["fields"]),
      })),
    next: typeof next === "string" ? next : "",
  };
}
