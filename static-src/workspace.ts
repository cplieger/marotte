// The workspace root (stated by the server on the SSE `connected` handshake; never hardcoded) and
// the ONE conversion between agent-RELATIVE paths and the file surface's ABSOLUTE ones. A copied
// rule once keyed git-status letters in the wrong space, so they silently never matched.

import { UPLOADS_DIR } from "./upload-policy.js";

/** Absolute workspace root, or "" until the handshake arrives. */
let root = "";

let additional: readonly string[] = [];

/** The global steering folder the file API reads (`connected.kiro_steering`), or "" when unstated. */
let kiroSteering = "";

/** The container's default work dir (`KIRO_WORK_DIR` unset). */
const DEFAULT_ROOT = "/workspace";

/** Consumers that derive something from the root and must recompute when it
 *  lands. See onWorkspaceRoot for why this exists at all. */
const listeners = new Set<() => void>();

/** A rendered surface that decided something from the root, held weakly and re-decided at every root change. */
interface RootDependent {
  readonly target: WeakRef<object>;
  /** Answers false once the surface no longer needs following. */
  readonly redo: (target: object) => boolean;
}

let dependents: RootDependent[] = [];

/** The live count a sweep last left, so pruning dead entries costs amortised O(1) per registration. */
let sweptLength = 0;

/** Record the workspace root from the `connected` handshake; a no-op when unchanged (every
 *  reconnect), so index-rebuilding listeners are not woken. */
export function setWorkspaceRoot(abs: string): void {
  const next = cleanRoot(abs);
  if (next === root) {
    return;
  }
  root = next;
  for (const fn of [...listeners]) {
    fn();
  }
  redecideFollowed();
}

/** Record the additional directories from the settings payload; a change re-decides every followed surface, as
 *  a root change does, since each one is a file-browser mount. */
export function setAdditionalDirectories(dirs: readonly string[]): void {
  const next = dirs.map(cleanRoot).filter((d) => d !== "" && d !== "/");
  if (next.length === additional.length && next.every((d, i) => d === additional[i])) {
    return;
  }
  additional = next;
  redecideFollowed();
}

/** Record the global steering folder from the `connected` handshake; "" when the server states none. */
export function setKiroSteeringDir(abs: string): void {
  kiroSteering = abs === "" ? "" : cleanRoot(abs);
}

/** The global steering folder, or "" when the server stated none. */
export function kiroSteeringDir(): string {
  return kiroSteering;
}

/** Whether the clean absolute `abs` is a global steering document the file API serves read-only:
 *  a `.md` file at any depth under `dir`. Mirrors the server's `kiroSteeringRel`
 *  (internal/filebrowse); `testdata/kiro-steering-shapes.json` holds both to the same answers. */
export function isKiroSteeringDoc(abs: string, dir: string = kiroSteering): boolean {
  const rel = dir === "" ? null : relBeneath(dir, abs);
  return rel !== null && rel.endsWith(".md") && rel.slice(rel.lastIndexOf("/") + 1).length > 3;
}

/** The roots the file browser mounts in full: the workspace `root` (never `/`, which is no mount),
 *  the uploads folder and the additional directories. The config mount is left out, because the
 *  server's deny list carves it and the client holds no copy of that list. */
export function fileMounts(root: string = workspaceRoot()): readonly string[] {
  return [...(root === "" || root === "/" ? [] : [root]), UPLOADS_DIR, ...additional];
}

/** `abs` with Go's `filepath.Clean("/" + abs)` semantics, the spelling the file API checks: runs
 *  of slashes, `.` and `..` resolved, never above `/`. */
export function cleanAbsPath(abs: string): string {
  const out: string[] = [];
  for (const seg of abs.split("/")) {
    if (seg === "..") {
      out.pop();
    } else if (seg !== "" && seg !== ".") {
      out.push(seg);
    }
  }
  return `/${out.join("/")}`;
}

/** The additional directories agents may reach, each clean and absolute. */
export function additionalDirectories(): readonly string[] {
  return additional;
}

function redecideFollowed(): void {
  // A snapshot: a redo that re-renders registers its replacement, which already decided against this root.
  const current = dependents;
  dependents = [];
  for (const dep of current) {
    const target = dep.target.deref();
    if (target !== undefined && dep.redo(target)) {
      dependents.push(dep);
    }
  }
  sweptLength = dependents.length;
}

/** The configured root may carry trailing slashes; "/" is the one clean root
 *  that ends in one. */
function cleanRoot(abs: string): string {
  const trimmed = abs.replace(/\/+$/, "");
  return trimmed === "" && abs !== "" ? "/" : trimmed;
}

/** `abs` relative to the clean root `base`, or null when it is not beneath it. */
export function relBeneath(base: string, abs: string): string | null {
  const prefix = base === "/" ? "/" : `${base}/`;
  return abs.startsWith(prefix) ? abs.slice(prefix.length) : null;
}

/** The absolute workspace root, or "" when the handshake has not landed. */
export function workspaceRoot(): string {
  return root;
}

/** The workspace root, or the container's default work dir before the handshake names it. */
export function workspaceRootOrDefault(): string {
  return root || DEFAULT_ROOT;
}

/** Re-decide `target` at every later root change by `redo(target)`, which answers whether to keep following it.
 *  `target` is held weakly and `redo` must not capture it: an element a re-render dropped is then collected and its
 *  entry pruned. A surface rendered before the handshake is the common case, since the handshake and the first
 *  paint race; a server restarted under another work dir is the rest. */
export function followRoot<T extends object>(target: T, redo: (target: T) => boolean): void {
  if (dependents.length >= 2 * Math.max(sweptLength, 128)) {
    dependents = dependents.filter((dep) => dep.target.deref() !== undefined);
    sweptLength = dependents.length;
  }
  dependents.push({ target: new WeakRef(target), redo: redo as (target: object) => boolean });
}

/** Subscribe to the root becoming known; returns an unsubscribe. The handshake and consumers race
 *  (`pollAction` ticks synchronously on start), and an index built before the root is keyed in the
 *  wrong space until the next poll. */
export function onWorkspaceRoot(fn: () => void): () => void {
  listeners.add(fn);
  return () => listeners.delete(fn);
}

/** Resolve a path into the ABSOLUTE space: absolute input is returned unchanged, relative is joined
 *  onto the root. Before the handshake the input is returned as-is, never rewritten. */
export function absPath(path: string): string {
  if (path === "" || path.startsWith("/") || root === "") {
    return path;
  }
  return root === "/" ? `/${path}` : `${root}/${path}`;
}

/** Strip the workspace root from an absolute path, giving the agent's RELATIVE form; unchanged when
 *  not under it (another mount, or root unknown). The separator test stops "/workspace-old/x". */
export function relToWorkspace(abs: string): string {
  if (root === "") {
    return abs;
  }
  return relBeneath(root, abs) ?? abs;
}

/** @internal Test seam: how many surfaces are followed, collected ones included until a sweep drops them. */
// deadset:ignore DS1102 -- test seam: observes the followed surface list
export function _followedCountForTest(): number {
  return dependents.length;
}

/** @internal Test seam: reset the root, the additional directories and the steering folder between cases. Listeners are neither cleared (module wiring
 *  a test may assert) nor notified (the workspace did not move); followed surfaces are dropped with
 *  the case that rendered them. */
// deadset:ignore DS1102 -- test seam: resets the workspace root and followed surfaces
export function _resetForTest(): void {
  root = "";
  additional = [];
  kiroSteering = "";
  dependents = [];
  sweptLength = 0;
}
