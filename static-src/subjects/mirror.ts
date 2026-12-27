// The ordered client copy of a server inventory that both row frames and a whole-inventory read
// write. A mirror never applies information older than what it holds: each key and the snapshot
// floor carry the subject version they were set at, and the server mints that version from a
// counter, so within an epoch the versions compare as numbers. A LEAF: the stores that own an
// inventory import it.
import { batch, signal, touch, type ReadonlySignal, type Signal } from "@cplieger/reactive";

import { BUS_RECONCILE, onBus } from "../bus.js";
import { observeStamp, versionMap } from "../subject-versions.js";
import type { SubjectStamp } from "../wire/types.gen.js";

/** One read of the whole inventory and the stamp it was read at. */
interface MirrorSnapshot<K, V> {
  readonly rows: ReadonlyMap<K, V>;
  readonly stamp: SubjectStamp;
}

/** One `?since=` answer: the rows changed after the asked version, the keys removed, and the
 *  version answered; `whole` when the server could not answer past it, so `rows` is every row. */
export interface MirrorSince<K, V> {
  readonly rows: ReadonlyMap<K, V>;
  readonly removed: readonly K[];
  readonly whole: boolean;
  readonly stamp: SubjectStamp;
}

/** One key the mirror moved; `undefined` is absent. */
export interface MirrorChange<K, V> {
  readonly key: K;
  readonly prev: V | undefined;
  readonly next: V | undefined;
}

export interface MirrorOptions<K, V> {
  /** The digest subject kind. */
  readonly kind: string;
  /** The subject's ref, "" for a workspace-wide kind. One mirror per kind and ref: the last one
   *  created for a pair is the one the reconcile reaches. */
  readonly ref?: string;
  /** One read of the whole inventory; null when the read failed. */
  readonly fetch: (signal?: AbortSignal) => Promise<MirrorSnapshot<K, V> | null>;
  /** One read of what changed after `version`; null when the read failed. Absent, `readSince`
   *  reads the whole inventory. */
  readonly fetchSince?: (
    version: string,
    signal?: AbortSignal,
  ) => Promise<MirrorSince<K, V> | null>;
  /** Every change the mirror applied, in order, before its stamp is observed. */
  readonly onChange?: (changes: readonly MirrorChange<K, V>[]) => void;
  /** Once after a read's answer (whole or since) applied, after its `onChange` and its stamp;
   *  never for a frame, `adopt` or `applySince`, nor for a read that failed, was refused or was
   *  dropped. */
  readonly onFetched?: () => void;
}

export interface Mirror<K, V> {
  /** Apply one row frame (`undefined` value: the key left the inventory). Answers the change, or
   *  `undefined` when the frame is not newer than what the mirror holds for its key. */
  applyFrame(
    key: K,
    value: V | undefined,
    stamp: SubjectStamp | undefined,
  ): MirrorChange<K, V> | undefined;
  /** Apply a snapshot another reader already read, ordered like a fetched one. */
  adopt(rows: ReadonlyMap<K, V>, version: string): void;
  /** Apply a `since` answer; answers whether it applied (not at or below the version every row is
   *  held to, not from another server process). */
  applySince(answer: MirrorSince<K, V>): boolean;
  /** Read what changed past the version every row is held to (a frame moves only its own key) and
   *  apply it; a whole read when nothing is held or the subject has no `fetchSince`. Never rejects. */
  readSince(signal?: AbortSignal): Promise<void>;
  /** The newest version applied, "" when none. */
  version(): string;
  /** Leave the reconcile registry; the mirror's rows stay readable. */
  release(): void;
  /** Start a read of the inventory and apply its answer; a read already out is not joined, so
   *  the answer was read after the call. Never rejects for a refused or dropped answer. */
  refetch(signal?: AbortSignal): Promise<void>;
  /** Untracked. */
  get(key: K): V | undefined;
  /** Tracked per key: a reader re-runs only when this key moves. */
  watch(key: K): ReadonlySignal<V | undefined>;
  /** Tracked on the whole inventory, in insertion order. */
  entries(): readonly (readonly [K, V])[];
}

interface Resettable {
  reconcile(signal: AbortSignal): void;
}

const registry = new Map<string, Resettable>();

function registryKey(kind: string, ref: string): string {
  return `${kind}\u0000${ref}`;
}

/** Whether the subject at `kind` and `ref` is a mirror's, whose stamps only the mirror observes. */
export function isMirrorSubject(kind: string, ref: string): boolean {
  return registry.has(registryKey(kind, ref));
}

/** Subscribe every mirror to the transport reconcile: a gap or a new server process may have
 *  moved any row, so each forgets its versions and reads again. Returns the unsubscribe. */
export function installMirrors(): () => void {
  return onBus(BUS_RECONCILE, ({ signal: abort }) => {
    for (const m of registry.values()) {
      m.reconcile(abort);
    }
  });
}

/** Rows compare by `rv`, the version a row last changed at, where both carry one; any other value
 *  by reference. An `rv` is a counter's, so it compares only within one server process. */
function sameRow<V>(a: V | undefined, b: V | undefined): boolean {
  if (a === b) {
    return true;
  }
  if (typeof a !== "object" || a === null || typeof b !== "object" || b === null) {
    return false;
  }
  const ra = (a as { readonly rv?: unknown }).rv;
  return typeof ra === "string" && ra === (b as { readonly rv?: unknown }).rv;
}

/** A subject version as a number, or null for anything the server's counter cannot mint. */
function parseVersion(version: string): bigint | null {
  return /^\d{1,20}$/u.test(version) ? BigInt(version) : null;
}

export function createMirror<K, V>(o: MirrorOptions<K, V>): Mirror<K, V> {
  const ref = o.ref ?? "";
  const regKey = registryKey(o.kind, ref);
  const rows = new Map<K, V>();
  const keyVersions = new Map<K, bigint>();
  // Keys whose held row was written or matched since the last reset: a restarted server's counter
  // reuses `rv`s, so a row kept from before the reset is never `sameRow` to a new one.
  const current = new Set<K>();
  const keySignals = new Map<K, Signal<V | undefined>>();
  const changed = signal(0);
  // null is below every version, so a snapshot at "0" applies to an empty mirror.
  let floor: bigint | null = null;
  let observed: bigint | null = null;
  // The map epoch the held versions were set under, and whether anything was applied under it:
  // a mirror that applied nothing since its creation or reset adopts the current epoch instead
  // of resetting, so a reconcile's read is not dropped by the new process's first frame.
  let epoch: string | null = versionMap().epoch();
  let applied = false;
  let generation = 0;
  // The newest read still out, compared by identity.
  let inflight: object | null = null;
  let warned = false;

  function warnOnce(what: string): void {
    if (!warned) {
      warned = true;
      console.warn(`mirror ${ref === "" ? o.kind : `${o.kind}:${ref}`}: ${what}`);
    }
  }

  function reset(): void {
    floor = null;
    observed = null;
    keyVersions.clear();
    current.clear();
    generation++;
    epoch = versionMap().epoch();
    applied = false;
  }

  /** Reset when the map was rebound since this mirror last applied. A read the reset retires
   *  would be dropped with nothing replacing it, so one is started in its place. */
  function followEpoch(): void {
    const now = versionMap().epoch();
    if (!applied) {
      epoch = now;
      return;
    }
    if (epoch === now) {
      return;
    }
    reset();
    if (inflight !== null) {
      void refetch();
    }
  }

  function heldVersion(key: K): bigint | null {
    const v = keyVersions.get(key);
    if (v === undefined) {
      return floor;
    }
    return floor !== null && floor > v ? floor : v;
  }

  /** Whether `next` is the row held at `key`, so writing it would move nothing. */
  function holds(key: K, next: V | undefined): boolean {
    const prev = rows.get(key);
    if (prev === next) {
      return true;
    }
    if (current.has(key) && sameRow(prev, next)) {
      return true;
    }
    current.add(key);
    return false;
  }

  function write(key: K, next: V | undefined): MirrorChange<K, V> {
    const prev = rows.get(key);
    if (next === undefined) {
      rows.delete(key);
    } else {
      rows.set(key, next);
    }
    const sig = keySignals.get(key);
    if (sig !== undefined) {
      sig.value = next;
    }
    return { key, prev, next };
  }

  /** After the state is applied: record the stamp (only above the highest recorded, so the digest
   *  map never moves back) and the epoch the map now holds. */
  function settle(version: bigint, stamp: SubjectStamp): void {
    if (observed === null || version > observed) {
      observed = version;
      observeStamp(stamp);
    }
    epoch = versionMap().epoch();
    applied = true;
  }

  function bump(): void {
    changed.value = changed.peek() + 1;
  }

  function applyFrame(
    key: K,
    value: V | undefined,
    stamp: SubjectStamp | undefined,
  ): MirrorChange<K, V> | undefined {
    // Another ref of this kind is another mirror's subject, not an unusable stamp.
    if (stamp?.kind === o.kind && stamp.ref !== ref) {
      return undefined;
    }
    const version = stamp?.kind === o.kind ? parseVersion(stamp.version) : null;
    if (stamp === undefined || version === null) {
      warnOnce("a frame with no usable stamp; reading the inventory again");
      void refetch();
      return undefined;
    }
    followEpoch();
    const held = heldVersion(key);
    if (held !== null && version <= held) {
      return undefined;
    }
    const changes: MirrorChange<K, V>[] = [];
    batch(() => {
      // The version is recorded even when the row does not move: a removal frame for a key the
      // mirror never held still has to stop an older read from adding it.
      keyVersions.set(key, version);
      if (!holds(key, value)) {
        changes.push(write(key, value));
        bump();
      }
    });
    if (changes.length > 0) {
      o.onChange?.(changes);
    }
    settle(version, stamp);
    return changes[0];
  }

  /** Answers whether the snapshot applied. A snapshot AT the floor still applies, so a read of an
   *  unchanged inventory reaches `onFetched`, and rewrites each key without its own version whose
   *  value is a different reference. */
  function applySnapshot(answer: ReadonlyMap<K, V>, version: bigint, stamp: SubjectStamp): boolean {
    followEpoch();
    if (floor !== null && version < floor) {
      return false;
    }
    const changes: MirrorChange<K, V>[] = [];
    batch(() => {
      const keys = new Set<K>([...rows.keys(), ...answer.keys()]);
      for (const key of keys) {
        const kv = keyVersions.get(key);
        if (kv !== undefined && kv >= version) {
          continue;
        }
        keyVersions.delete(key);
        const next = answer.get(key);
        if (!holds(key, next)) {
          changes.push(write(key, next));
        }
      }
      floor = version;
      if (changes.length > 0) {
        bump();
      }
    });
    if (changes.length > 0) {
      o.onChange?.(changes);
    }
    settle(version, stamp);
    return true;
  }

  /** The answer's version, or null for a stamp from another process or with no usable version. */
  function answerVersion(stamp: SubjectStamp): bigint | null {
    const stampEpoch = stamp.epoch ?? "";
    const bound = versionMap().epoch();
    if (stampEpoch !== "" && bound !== null && stampEpoch !== bound) {
      warnOnce("refused a read from another server process");
      return null;
    }
    const version = stamp.kind === o.kind && stamp.ref === ref ? parseVersion(stamp.version) : null;
    if (version === null) {
      warnOnce("a read with no usable stamp");
    }
    return version;
  }

  function applySince(answer: MirrorSince<K, V>): boolean {
    const version = answerVersion(answer.stamp);
    if (version === null) {
      return false;
    }
    if (answer.whole) {
      return applySnapshot(answer.rows, version, answer.stamp);
    }
    followEpoch();
    // Against the floor, not the newest frame: an answer past a frame that already applied still
    // carries the rows minted before that frame's offset, and each key keeps its own version check.
    if (floor !== null && version <= floor) {
      return false;
    }
    const changes: MirrorChange<K, V>[] = [];
    batch(() => {
      const moved: [K, V | undefined][] = [...answer.rows.entries()];
      for (const k of answer.removed) {
        moved.push([k, undefined]);
      }
      for (const [k, next] of moved) {
        const kv = keyVersions.get(k);
        if (kv !== undefined && kv >= version) {
          continue;
        }
        keyVersions.set(k, version);
        if (!holds(k, next)) {
          changes.push(write(k, next));
        }
      }
      // Every row the answer does not name is unchanged up to its version.
      floor = version;
      if (changes.length > 0) {
        bump();
      }
    });
    if (changes.length > 0) {
      o.onChange?.(changes);
    }
    settle(version, answer.stamp);
    return true;
  }

  /** Run one read, holding it as the newest read out; `apply` runs only for an answer read under
   *  the generation the read started in. */
  function track<A>(
    read: (abort?: AbortSignal) => Promise<A | null>,
    apply: (answer: A) => boolean,
    abort?: AbortSignal,
  ): Promise<void> {
    const readGeneration = generation;
    // Held before the fetch starts: a fetch that throws synchronously reaches `finally` at once.
    const token = {};
    inflight = token;
    return (async (): Promise<void> => {
      let answer: A | null = null;
      try {
        answer = await read(abort);
      } catch (e) {
        // Callers fire and forget, so a throwing fetch is reported here as a failed read.
        warnOnce(`a read threw: ${String(e)}`);
      } finally {
        if (inflight === token) {
          inflight = null;
        }
      }
      if (readGeneration === generation && answer !== null && apply(answer)) {
        o.onFetched?.();
      }
    })();
  }

  function refetch(abort?: AbortSignal): Promise<void> {
    return track(
      o.fetch,
      (answer) => {
        const version = answerVersion(answer.stamp);
        return version !== null && applySnapshot(answer.rows, version, answer.stamp);
      },
      abort,
    );
  }

  function readSince(abort?: AbortSignal): Promise<void> {
    const fetchSince = o.fetchSince;
    if (fetchSince === undefined || floor === null) {
      return refetch(abort);
    }
    const from = String(floor);
    return track((s) => fetchSince(from, s), applySince, abort);
  }

  function adopt(answer: ReadonlyMap<K, V>, version: string): void {
    const v = parseVersion(version);
    if (v === null) {
      warnOnce("an adopted snapshot with no usable version; reading the inventory again");
      void refetch();
      return;
    }
    applySnapshot(answer, v, { kind: o.kind, ref, version });
  }

  const entry: Resettable = {
    reconcile(abort) {
      reset();
      void refetch(abort);
    },
  };
  registry.set(regKey, entry);

  return {
    applyFrame,
    adopt,
    applySince,
    readSince,
    refetch,
    version: () => (observed === null ? "" : String(observed)),
    release() {
      if (registry.get(regKey) === entry) {
        registry.delete(regKey);
      }
    },
    get: (key) => rows.get(key),
    watch(key) {
      let sig = keySignals.get(key);
      if (sig === undefined) {
        sig = signal<V | undefined>(rows.get(key));
        keySignals.set(key, sig);
      }
      return sig;
    },
    entries() {
      touch(changed);
      return [...rows.entries()];
    },
  };
}
