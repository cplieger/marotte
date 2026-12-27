// The holds the page keeps for its life (app.ts holds `runs`, initMCP the two MCP kinds), for a
// suite that drives a store without booting the page: the store's mirror exists only while held.
import { signal } from "@cplieger/reactive";

import { holdSubject } from "../subjects/hold.js";
import type { SubjectKind } from "../wire/types.gen.js";

const held = new Set<SubjectKind>();

/** Hold `kind` for the rest of the file, once. A first hold reads a kind no frame carries. */
export function holdForPage(kind: SubjectKind): void {
  if (!held.has(kind)) {
    held.add(kind);
    holdSubject(kind, "", signal(true));
  }
}
