// Each subject kind's mirror, named by the module that owns the kind's store and created by the
// kind's first shown hold (`hold.ts`). A LEAF: hold.ts imports the run store, so the run store
// defining its kind through hold.ts would close a cycle.
import { signal, touch, type Signal } from "@cplieger/reactive";

import type { SubjectKind } from "../wire/types.gen.js";
import type { Mirror } from "./mirror.js";

/** A frame that carries a kind's whole inventory: the connect handshake states the live runs. */
export type Carrier = "connected";

export interface SubjectOptions {
  /** The frame that reads the kind: a first hold before that frame has arrived once reads
   *  nothing, and the frame's inventory lands in the held mirror. */
  readonly carriedBy?: Carrier;
}

interface Definition {
  readonly create: (ref: string) => Mirror<unknown, unknown>;
  readonly carriedBy: Carrier | undefined;
  readonly mirrors: Map<string, Mirror<unknown, unknown>>;
  /** Moves when a ref's mirror is created or dropped, so an owner's readers follow the hold. */
  readonly moved: Signal<number>;
}

const definitions = new Map<SubjectKind, Definition>();
const arrived = new Set<Carrier>();

/** Name the mirror a kind's first holder of a ref creates. Answers the ref's mirror while a hold
 *  holds it and undefined otherwise, tracked, so a reader re-runs when the mirror comes or goes. */
export function defineSubject<K, V>(
  kind: SubjectKind,
  create: (ref: string) => Mirror<K, V>,
  options: SubjectOptions = {},
): (ref: string) => Mirror<K, V> | undefined {
  const d: Definition = {
    create,
    carriedBy: options.carriedBy,
    mirrors: new Map(),
    moved: signal(0),
  };
  definitions.set(kind, d);
  return (ref) => {
    touch(d.moved);
    // The one mirror under this ref came from `create`, which answers Mirror<K, V>.
    return d.mirrors.get(ref) as Mirror<K, V> | undefined;
  };
}

/** Create the ref's mirror for its first hold; undefined for a kind no module defined. */
export function createSubjectMirror(
  kind: SubjectKind,
  ref: string,
): Mirror<unknown, unknown> | undefined {
  const d = definitions.get(kind);
  if (d === undefined) {
    return undefined;
  }
  const m = d.create(ref);
  d.mirrors.set(ref, m);
  d.moved.value = d.moved.peek() + 1;
  return m;
}

/** Drop the ref's mirror at its last hold's release: it leaves the reconcile and its owner's
 *  readers see nothing. */
export function dropSubjectMirror(kind: SubjectKind, ref: string): void {
  const d = definitions.get(kind);
  const m = d?.mirrors.get(ref);
  if (d === undefined || m === undefined) {
    return;
  }
  m.release();
  d.mirrors.delete(ref);
  d.moved.value = d.moved.peek() + 1;
}

/** Whether a first hold of the kind reads: false while its carrier has not arrived yet. */
export function firstHoldReads(kind: SubjectKind): boolean {
  const c = definitions.get(kind)?.carriedBy;
  return c === undefined || arrived.has(c);
}

/** Record that a carrier frame arrived; a later first hold of a kind it carries reads, since
 *  the frame landed in no mirror. */
export function noteCarrierArrived(c: Carrier): void {
  arrived.add(c);
}
