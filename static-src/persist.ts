// Settings persistence. Debounces PATCHes to coalesce rapid writes (e.g. theme toggle +
// notification toggle changes into one round-trip), and owns the settings reads and the fallback
// and Memory answers laid over the shown settings. The settings state and every other rule over it are
// settings-state.ts's, which this module runs.

import { signal, type Signal } from "@cplieger/reactive";
import { showSaving, showSaved, showError } from "./save-indicator.js";
import { patchAppSettings, loadSettings as loadSettingsAction } from "./actions/settings.js";
import { registerCleanup } from "./actions/index.js";
import { onFlushWrites } from "./pending-writes.js";
import { paintSettingLocks, writeSwitch } from "./governance.js";
import {
  accepts,
  changes,
  initialSettingsState,
  isCurrent,
  ownKeys,
  reduce,
  shownSettings,
  switchShown,
  type Payload,
  type SettingsEvent,
  type SettingsState,
  type Source,
  type Stamp,
} from "./settings-state.js";
import type {
  DeviceMemory,
  EffectiveSettings,
  ModelFallback,
  ModelPicker,
} from "./wire/types.gen.js";

// The GET /api/settings payload. GENERATED from the Go struct marotte.EffectiveSettings (see
// internal/wirespec), so it is not maintained here and cannot drift from what the server sends.
export type { EffectiveSettings } from "./wire/types.gen.js";

/** A write's answer: "committed" with the settings it committed; "unchanged" when
 *  settings-state.changes found nothing to send; "superseded" when it landed but the page already
 *  holds newer settings, which the caller must not overwrite with its own; "failed" otherwise. */
export type PatchAnswer =
  | { readonly outcome: "committed"; readonly settings: EffectiveSettings }
  | { readonly outcome: "unchanged" | "superseded" | "failed" };

/** A switch a write moves: checked exactly when key holds on. Each settle repaints it from the
 *  settings state. */
export interface SettingsSwitch {
  readonly el: HTMLInputElement;
  readonly key: string;
  readonly on: unknown;
}

let state: SettingsState = initialSettingsState;
let writeSeq = 0;
let patchTimer: ReturnType<typeof setTimeout> | undefined;
let patchResolvers: ((r: PatchAnswer) => void)[] = [];
/** The switches of the edit, and of each write in flight by id. */
let editSwitches: SettingsSwitch[] = [];
const writeSwitches = new Map<number, readonly SettingsSwitch[]>();
/** What each switch showed before its first unsettled write: a settle puts it back when nothing
 *  was adopted yet to say what the server holds. */
const bases = new Map<HTMLInputElement, boolean>();
/** The settings events this page took. */
let eventsNoted = 0;
/** The settings reads this page sent. */
let readsSent = 0;
/** Each model's answered fallback write, with readsSent when it was answered: shown until a read sent
 *  after it is adopted, so the write's own announce does not show the target it replaced. */
const fallbackAnswers = new Map<
  string,
  { readonly row: ModelFallback; readonly afterReads: number }
>();

/** The answered PUT /api/memory/mode, held like a fallback answer. */
let memoryAnswer: { readonly row: DeviceMemory; readonly afterReads: number } | null = null;
/** The answered PUT /api/model-picker, held like a fallback answer. */
let pickerAnswer: { readonly row: ModelPicker; readonly afterReads: number } | null = null;
/** The newest Memory the shown settings carried, kept while the server answers memory null (its engine has not
 *  reported a view yet), so the row keeps showing the choice it last painted. */
let lastShownMemory: DeviceMemory | null = null;

/** settingsAsShown as a signal, written on every settings-state step, for a surface that repaints when
 *  shown settings change outside the Settings panel. */
export const shownSettingsSignal: Signal<EffectiveSettings | null> = signal(null);

function step(event: SettingsEvent): void {
  state = reduce(state, event);
  publishShown();
}

function publishShown(): void {
  const shown = settingsAsShown();
  if (shown?.memory != null) {
    lastShownMemory = shown.memory;
  }
  shownSettingsSignal.value = shown;
}

function asPayload(s: EffectiveSettings): Payload {
  return s as unknown as Payload;
}

/** The adopted settings with this page's edit and writes in flight laid over them
 *  (settings-state.shownSettings), and each fallback, Memory or model picker answer held, or null before
 *  any. For painting controls only: a consumer that acts on a setting takes a read's answer, which is
 *  what the server holds. */
export function settingsAsShown(): EffectiveSettings | null {
  const shown = shownSettings(state) as unknown as EffectiveSettings | null;
  if (
    shown === null ||
    (fallbackAnswers.size === 0 && memoryAnswer === null && pickerAnswer === null)
  ) {
    return shown;
  }
  const rows = shown.model_fallbacks.map((f) => fallbackAnswers.get(f.model)?.row ?? f);
  for (const { row } of fallbackAnswers.values()) {
    if (!rows.some((f) => f.model === row.model)) {
      rows.push(row);
    }
  }
  const answered = { ...shown, model_fallbacks: rows };
  if (memoryAnswer !== null) {
    answered.memory = memoryAnswer.row;
  }
  if (pickerAnswer !== null) {
    answered.model_picker = pickerAnswer.row;
  }
  return answered;
}

/** The Memory choice to paint: the shown settings', else the last one they carried, else null when this page has
 *  never been told one. */
export function memoryAsShown(): DeviceMemory | null {
  return settingsAsShown()?.memory ?? lastShownMemory;
}

/** Shows an answered PUT /api/model-fallback in the shown settings until a settings read sent after
 *  it is adopted, and sends that read. */
export function showFallbackAnswer(row: ModelFallback): void {
  fallbackAnswers.set(row.model, { row, afterReads: readsSent });
  publishShown();
  // The write's own announce read can go out before this answer arrives, and ends nothing.
  void (reading === null ? startRead() : readAfter(reading));
}

/** showFallbackAnswer for an answered PUT /api/model-picker. */
export function showModelPickerAnswer(row: ModelPicker): void {
  pickerAnswer = { row, afterReads: readsSent };
  publishShown();
  void (reading === null ? startRead() : readAfter(reading));
}

/** showFallbackAnswer for an answered PUT /api/memory/mode. */
export function showMemoryAnswer(row: DeviceMemory): void {
  memoryAnswer = { row, afterReads: readsSent };
  publishShown();
  void (reading === null ? startRead() : readAfter(reading));
}

function unsettled(el: HTMLInputElement): boolean {
  return (
    editSwitches.some((s) => s.el === el) ||
    [...writeSwitches.values()].some((list) => list.some((s) => s.el === el))
  );
}

function repaint(switches: readonly SettingsSwitch[]): void {
  for (const { el, key, on } of switches) {
    const checked = switchShown(state, key, on) ?? bases.get(el);
    if (checked !== undefined) {
      writeSwitch(el, checked);
    }
  }
  for (const { el } of switches) {
    if (!unsettled(el)) {
      bases.delete(el);
    }
  }
  if (switches.length > 0) {
    paintSettingLocks();
  }
}

/** @internal Reset module state for tests. An edit still in the debounce is dropped unsent and, once the state is
 *  reset, each of its callers is answered "failed": the dropped edit never reached the server. Requests already
 *  dispatched still settle into the reset state, so a test drains them before it resets. */
// deadset:ignore DS1102 -- test seam: resets the settings state, the queue (answering its callers), its switches, the debounce timer and the event count
export function __testResetTracking(): void {
  const dropped = patchResolvers;
  state = initialSettingsState;
  writeSeq = 0;
  patchResolvers = [];
  editSwitches = [];
  writeSwitches.clear();
  bases.clear();
  fallbackAnswers.clear();
  memoryAnswer = null;
  pickerAnswer = null;
  lastShownMemory = null;
  readsSent = 0;
  reading = null;
  rereading = null;
  eventsNoted = 0;
  if (patchTimer !== undefined) {
    clearTimeout(patchTimer);
    patchTimer = undefined;
  }
  shownSettingsSignal.value = null;
  for (const resolve of dropped) {
    resolve({ outcome: "failed" });
  }
}

/** Shared dispatch body: sends the edit as one PATCH and resolves its callers. Called by the
 *  debounce timer and, for a still-debounced write, by flushPatch below. */
function executePatch(): void {
  const id = ++writeSeq;
  const resolvers = patchResolvers;
  patchResolvers = [];
  writeSwitches.set(id, editSwitches);
  editSwitches = [];
  step({ type: "send", id });
  const body = state.pending.find((w) => w.id === id)?.body ?? {};
  let answer: EffectiveSettings | null = null;
  void patchAppSettings.dispatch(
    {
      body: { ...body },
      onStart: () => {
        step({ type: "start", id });
      },
    },
    {
      silent: true,
      onSuccess: (a) => {
        answer = a;
        const mine = ownKeys(state, id);
        if (mine.length > 0) {
          showSaved(mine);
        }
      },
      onError: () => {
        const mine = ownKeys(state, id);
        if (mine.length > 0) {
          showError(mine);
        }
      },
      onSettled: () => {
        const settled: EffectiveSettings | null = answer;
        const current = settled !== null && accepts(state, settled, "write");
        step({ type: "settle", id, answer: settled === null ? null : asPayload(settled) });
        const switches = writeSwitches.get(id) ?? [];
        writeSwitches.delete(id);
        repaint(switches);
        const result: PatchAnswer =
          settled === null
            ? { outcome: "failed" }
            : current
              ? { outcome: "committed", settings: settled }
              : { outcome: "superseded" };
        for (const resolve of resolvers) {
          resolve(result);
        }
      },
    },
  );
}

/** Send a still-debounced edit now. An armed debounce timer means there is an edit to send, so this
 *  needs no emptiness test of its own: `patchSettings` fills the edit before it arms the timer, and the
 *  timer is disarmed before the edit is sent or dropped. */
function flushPatch(): void {
  if (patchTimer !== undefined) {
    clearTimeout(patchTimer);
    patchTimer = undefined;
    executePatch();
  }
}

registerCleanup(flushPatch);
onFlushWrites(flushPatch);

/** Queue what a click sends (settings-state.changes). Each switch is one this click flipped, painted
 *  from the settings state at once and again when the write settles, so a failed write leaves it at
 *  what the server holds. */
export function patchSettings(
  patch: Partial<EffectiveSettings>,
  ...switches: SettingsSwitch[]
): Promise<PatchAnswer> {
  const changed = changes(state, patch);
  if (Object.keys(changed).length === 0) {
    return Promise.resolve({ outcome: "unchanged" });
  }
  for (const { el } of switches) {
    if (!unsettled(el)) {
      bases.set(el, !el.checked);
    }
  }
  step({ type: "click", patch });
  for (const { el, key, on } of switches) {
    const checked = switchShown(state, key, on);
    if (checked !== undefined) {
      writeSwitch(el, checked);
    }
  }
  editSwitches.push(...switches);
  const p = new Promise<PatchAnswer>((resolve) => {
    patchResolvers.push(resolve);
  });
  // Announced per call rather than per batch: each changed key has its own slot, so a setting
  // flipped while an earlier one is still inside the debounce window has to raise its own spinner.
  showSaving(Object.keys(changed));
  if (patchTimer !== undefined) {
    return p;
  }
  patchTimer = setTimeout(() => {
    patchTimer = undefined;
    executePatch();
  }, 300);
  return p;
}

function adopt(s: EffectiveSettings, from: Source): boolean {
  const current = accepts(state, s, from);
  step({ type: "adopt", payload: asPayload(s), from });
  return current;
}

/** Take a settings read's payload. True when settings-state.accepts adopts it, so the caller may
 *  apply it; false when it is older than settings this page holds. A deleted or restored
 *  config.json serves a lower version, refused here until the write after it starts a later epoch. */
export function adoptSettings(s: EffectiveSettings): boolean {
  return adopt(s, "read");
}

/** adoptSettings for the answer of a settings write sent outside patchSettings. */
export function adoptWriteAnswer(s: EffectiveSettings): boolean {
  return adopt(s, "write");
}

/** The settings GET in flight: its raw answer, that answer once checked, and eventsNoted when it was sent. */
let reading: {
  sent: Promise<EffectiveSettings | null>;
  answer: Promise<EffectiveSettings | null>;
  afterEvents: number;
} | null = null;
/** The GET every refresh made while `reading` predates the newest event shares, sent once it settles. */
let rereading: Promise<EffectiveSettings | null> | null = null;

function startRead(): Promise<EffectiveSettings | null> {
  const afterEvents = eventsNoted;
  const readNo = ++readsSent;
  const sent = loadSettingsAction.dispatch(undefined);
  const answer = sent.then((s) => {
    if (s === null) {
      return null;
    }
    if (accepts(state, s, "read")) {
      for (const [model, { afterReads }] of fallbackAnswers) {
        if (afterReads < readNo) {
          fallbackAnswers.delete(model);
        }
      }
      if (memoryAnswer !== null && memoryAnswer.afterReads < readNo) {
        memoryAnswer = null;
      }
      if (pickerAnswer !== null && pickerAnswer.afterReads < readNo) {
        pickerAnswer = null;
      }
    }
    if (adoptSettings(s)) {
      return s;
    }
    // Older than an event taken since this read was sent: the read sent after that event answers.
    return afterEvents < eventsNoted ? refreshSettings() : null;
  });
  const read = { sent, answer, afterEvents };
  reading = read;
  void sent.then(() => {
    if (reading === read) {
      reading = null;
    }
  });
  return answer;
}

/** Load the settings the server holds, or null when the fetch failed or answered settings older
 *  than ones this page holds. A read in flight is shared; one a
 *  newer settings event made stale is answered by a read sent after that event. */
export function loadSettings(): Promise<EffectiveSettings | null> {
  return reading?.answer ?? rereading ?? startRead();
}

/** loadSettings from a GET sent after the newest event noteSettingsEvent took. Calls made while an
 *  older read is in flight share one more, sent once it settles, so answers arrive in send order. */
export function refreshSettings(): Promise<EffectiveSettings | null> {
  if (reading === null) {
    return rereading ?? startRead();
  }
  if (reading.afterEvents === eventsNoted) {
    return reading.answer;
  }
  return readAfter(reading);
}

/** The read sent once `read` settles, shared by every caller until it is sent. */
function readAfter(read: {
  sent: Promise<EffectiveSettings | null>;
}): Promise<EffectiveSettings | null> {
  // On the raw answer: the checked one can wait for this very read.
  rereading ??= read.sent.then(() => {
    rereading = null;
    return startRead();
  });
  return rereading;
}

/** The adopted settings when nothing newer was announced since, else refreshSettings. */
export function newestSettings(): Promise<EffectiveSettings | null> {
  const adopted = state.adopted;
  return adopted !== null && isCurrent(state, adopted.at)
    ? Promise.resolve(adopted.value as unknown as EffectiveSettings)
    : refreshSettings();
}

/** Take a settings_updated event's version. An older one changes nothing held, but still counts as
 *  an event, so a read sent before it is followed by one sent after. */
export function noteSettingsEvent(version: Stamp): void {
  eventsNoted++;
  step({ type: "announce", at: version });
}
