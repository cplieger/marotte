// The client's copy of the workspace model catalog, and the one statement of what to show while
// it holds no models. Written by session-catalog.ts, read by every model surface.

import { signal, touch } from "@cplieger/reactive";
import { announce } from "./legacy-ui/announce.js";
import type { ModelInfo } from "./types.js";

/** Where the catalog's fetch has got to, which an empty list alone cannot say: loading, settled
 *  empty and failed all hold no models. */
export type CatalogPhase = "unknown" | "ready" | "unavailable";

/** The line to show where a model list would be, and whether an answer is still coming. */
interface CatalogNotice {
  readonly text: string;
  readonly busy: boolean;
  /** Whether asking again can change the answer, which is what offers the Retry. True for a
   *  settled empty catalog too: the server reports a cold KAS cache as `empty`, so a re-read can
   *  differ. */
  readonly retry: boolean;
}

/** The Retry's accessible name. `Retry` alone names no subject, and a keyboard user hears the
 *  name without the notice beside it. */
export const RETRY_LABEL = "Retry loading the model list";
export const MODEL_AUTO = "auto";
const RETRY_STARTED = "Reloading the model list…";
const RETRY_LOADED = "Model list loaded.";

let models: ModelInfo[] = [];
let phase: CatalogPhase = "unknown";

const revision = signal(0);

function bump(): void {
  revision.value = revision.peek() + 1;
}

export function getCachedModels(): ModelInfo[] {
  return models;
}

/** The `catalog` stamp the list came with, epoch and version, "" when none. It moves when the account's served
 *  models do, hidden ones included, so a verdict judged on hidden models knows to ask again when the list alone does
 *  not move. */
let modelsVersion = "";

/** Adopts `next` with each model id once, at its first entry: a grouped template can list a model
 *  twice, and every picker keys its rows by model id. */
export function setCatalogModels(next: ModelInfo[], version = ""): void {
  const seen = new Set<string>();
  models = next.filter((m) => {
    if (seen.has(m.model_id)) {
      return false;
    }
    seen.add(m.model_id);
    return true;
  });
  modelsVersion = version;
  bump();
}

export function getCatalogModelsVersion(): string {
  return modelsVersion;
}

export function setCatalogPhase(next: CatalogPhase): void {
  if (next === phase) {
    return;
  }
  phase = next;
  bump();
}

/** A tracked read: an effect calling it re-runs when the models or the phase change. */
export function watchCatalog(): void {
  touch(revision);
}

/** The notice standing in for a model list, or null when there is a list to show. */
export function catalogNotice(): CatalogNotice | null {
  if (models.length > 0) {
    return null;
  }
  switch (phase) {
    case "unknown":
      return { text: "Loading models…", busy: true, retry: false };
    case "ready":
      return { text: "No models available yet.", busy: false, retry: true };
    case "unavailable":
      return { text: "Could not load the model list.", busy: false, retry: true };
  }
}

/** Run `reread` for the Retry and announce the start and the verdict; `reread` settles once the
 *  read has. */
export function retryCatalog(reread: () => Promise<void>): void {
  announce(RETRY_STARTED);
  void reread().then(() => {
    const settled = catalogNotice();
    announce(settled === null ? RETRY_LOADED : settled.text);
  });
}
