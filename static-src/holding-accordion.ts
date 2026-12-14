// The holding area above a composer as one accordion: at most one of its sections shows its body (the run list, the
// jobs list, one job's output, the steer stack's folded messages), and every closed one keeps its one-line header.

import { signal, touch } from "@cplieger/reactive";
import { clearHoldOpen, holdOpen, setHoldOpen } from "./device-view.js";

/** A section's key: `runs`, `jobs`, `steer`, or `job:<id>` for one job's output, which lies inside the jobs list. */
export type HoldSection = "runs" | "jobs" | "steer" | `job:${string}`;

/** The sections that may open by default, in the order they claim it, each answering whether it would. */
const defaults: { readonly key: HoldSection; readonly opens: () => boolean }[] = [];

/** Whether a stored `job:<id>` is on screen; one that is not leaves the defaults deciding. */
let jobShown: (key: `job:${string}`) => boolean = () => false;

/** Counts the reader's choices: storage is read on every call, and this is what a reader of it tracks. */
const choices = signal(0);

/** Register `key`'s default, replacing an earlier one: with no choice stored, the first registered section whose
 *  `opens` holds is the open one. */
export function defaultOpen(key: HoldSection, opens: () => boolean): void {
  const at = defaults.findIndex((d) => d.key === key);
  if (at === -1) {
    defaults.push({ key, opens });
  } else {
    defaults[at] = { key, opens };
  }
}

/** Set what says whether a job's output section is on screen, tracked where its state is a signal. */
export function jobSectionShown(shown: (key: `job:${string}`) => boolean): void {
  jobShown = shown;
}

/** The section open now, or `""` for none; tracked. A stored job output that is off screen (its job ended, or it
 *  runs in another chat) stays stored, so coming back to its chat opens it again. */
export function openSection(): string {
  touch(choices);
  const held = holdOpen();
  if (held !== null && !(held.startsWith("job:") && !jobShown(held as `job:${string}`))) {
    return held;
  }
  return defaults.find((d) => d.opens())?.key ?? "";
}

/** Whether `key` is the open section; tracked. */
export function sectionOpen(key: HoldSection): boolean {
  return openSection() === key;
}

/** Open `key`, closing whichever section was open, or close every section with `""`; stored for this device. */
export function chooseSection(key: HoldSection | ""): void {
  setHoldOpen(key);
  choices.value += 1;
}

/** Forget the stored choice, so the defaults decide again: what the reader chose no longer exists. */
export function forgetSection(): void {
  clearHoldOpen();
  choices.value += 1;
}

/** How many choices the reader made; tracked. A fold whose state moved with one slides, any other change flips. */
export function sectionChoices(): number {
  return choices.value;
}
