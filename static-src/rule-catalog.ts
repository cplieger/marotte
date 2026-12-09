// The rule catalogue (triggers/design.md §4): the kinds, states, phrases and bounds every rule screen draws from,
// read once and shared by the simple setup and the Advanced page.
import { signal } from "@cplieger/reactive";
import { loadRuleCatalog } from "./actions/bots.js";
import type { RuleCatalog } from "./wire/types.gen.js";

const catalog = signal<RuleCatalog | null>(null);
let loading = false;

/** The catalogue once read, else null; tracked. */
export function watchRuleCatalog(): RuleCatalog | null {
  return catalog.value;
}

/** Read the catalogue unless it is read or being read; a failed read is tried again on the next call. */
export function ensureRuleCatalog(): void {
  if (catalog.value !== null || loading) {
    return;
  }
  loading = true;
  void loadRuleCatalog.dispatch().then((c) => {
    loading = false;
    if (c !== null) {
      catalog.value = c;
    }
  });
}

// deadset:ignore DS1001 -- test seam: the shared catalogue read, reached only through _resetBotSetupForTest and _resetBotAdvancedForTest
export function _resetRuleCatalogForTest(): void {
  catalog.value = null;
  loading = false;
}
