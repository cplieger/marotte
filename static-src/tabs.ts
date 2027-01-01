// The tab strip as a PROJECTION of the server-owned tab set (internal/tabs): no membership, no
// derived order, no persistence; a gesture DISPATCHES and the `tabs_changed` frame paints.
// `TabSubject` is the shared half, `TabViewSpec` (tab-view.ts, via tab-materialize.ts) the local
// half, and `tabs-sync.ts` decides which frames arrive (this file implements its `TabsTarget`).
// Removal is STATED per id in `removed_ids`; `order` never implies closure. Ids are opaque.
// Local by design: the ACTIVE tab (device-view.ts), the live DOT, the NAME override, the
// SECTION partition, and the DOM.

import { pushRoute, replaceRoute } from "./router.js";
import { parseRoute } from "./route-path.js";
import type {
  Route,
  SettingsTab,
  GitTab,
  DocsTab,
  HistoryTab,
  SubTabRoute,
  TabRoute,
} from "./route-path.js";
// The kinds' one definition is the Go const block (internal/marotte/domain_tabs.go), emitted as a
// registered enum, so per-kind handling is TOTAL.
import type { TabKind, TabSubject, TabsChangedPayload } from "./types.js";
// The DOM-free per-kind tables live in tab-view.ts; this file owns the STORE and the DOM.
import {
  TAB_ICONS,
  TAB_VIEWS,
  SWITCH_LOAD_MS,
  type TabDotStatus,
  type TabViewSpec,
} from "./tab-view.js";
import { materializeTab, subagentRef, subjectForRoute } from "./tab-materialize.js";
import { viewStale } from "./view-freshness.js";
import { clearViewLoadError, showViewLoadError } from "./lazy-view.js";
// A PATH-SPACE normaliser rather than a feature behaviour. router.ts refuses the same
// import because a route table sits UNDER the feature line and this file does not.
// Acyclic: files-shared.ts imports only @cplieger/reactive and locale-time.ts.
import { normalizeDirPath } from "./files-shared.js";
import {
  registerTabsTarget,
  permute,
  listTabs,
  markLocalOp,
  beginAdopt,
  adoptCommitted,
  beginRemove,
  removeCommitted,
  opFailed,
  opTimedOut,
  removesPending,
  setOnRemovesSettled,
  beginReorder,
  reorderCommitted,
  overlayOrder,
  type TabsTarget,
} from "./tabs-sync.js";
import {
  openTabCommand,
  openTabQuietCommand,
  openTabRefusal,
  closeTabCommand,
  pinTabCommand,
  reparentTabCommand,
  reorderTabsCommand,
  REORDER_STALE,
  defineSwitchCommand,
  switchRetryable,
  type SwitchArgs,
  type SwitchHooks,
  type SwitchOp,
  type SwitchVerdict,
} from "./actions/tabs.js";
import {
  coverHeld,
  coverShown,
  deferReveal,
  dropCover,
  dropParkReads,
  hideTranscript,
  holdCover,
  moveFocusOffTranscript,
  releaseCover,
  showTranscript,
  swapDeferred,
  takeParkReads,
  transcriptHidden,
  transcriptPainted,
} from "./transcript-cover.js";
import { afterNextPaint } from "./next-paint.js";
import { ActionError, retryNetwork, type ActionErrorLike } from "./actions/index.js";
import { CLOSE_IMPACT_CHANGED, serverImpactOf } from "./actions/close-impact.js";
import { newOpID } from "./transport.js";
import { join as joinKey } from "@cplieger/keyenc";
import { ICON_CLOSE, ICON_MODEL_UI, ICON_PIN_FILLED, ICON_TAB_SUBTAB } from "./icons.js";
import { iconEl } from "./icon-el.js";
import { activeView, setActiveView } from "./device-view.js";
import { isSliding } from "./disclosure-row.js";
import { $, maybeEl, queryEl, setAttr, setText } from "./dom.js";
import { historyLoadError } from "./history-note.js";
import {
  bindSectionToggle,
  foldRows,
  isSectionFolded,
  paintSectionHeader,
  sectionToggle,
  type SectionHeaderView,
  type SidebarSection,
} from "./section-header.js";
import { otherViewShown, showOnlyView } from "./view-swap.js";
import { signal, effect, el, touch } from "@cplieger/reactive";
import {
  attachDrag,
  dragOwnsStrip,
  exceedsSlop,
  pointerDragActivation,
  setCloseCallback,
  setMoveCallback,
  setReorderCallback,
  setReprojectCallback,
  yieldDragToMenu,
  draggedRow,
} from "./tabs-drag.js";
import { announce } from "./legacy-ui/announce.js";
import type { ViewportBox } from "./viewport-frame.js";
import { viewportBox, viewportMoved } from "./viewport-frame.js";
import { showContextMenu } from "./context-menu.js";
import { bindContextPress } from "./context-hold.js";
import { isContextPressRelease } from "./legacy-ui/context-press.js";
import { type Press, focusAs } from "./legacy-ui/scripted-focus.js";
import type { ContextMenuItem } from "./context-menu.js";
import { downloadChatExport } from "./chat-export.js";
import { MAX_CHAT_NAME_UNITS, downloadKiroSession, renameChat } from "./actions/chat.js";
import { exportBot } from "./actions/bots.js";
import {
  get,
  getActiveId,
  getPaintedId,
  isEmptyChat,
  removeChat,
  setActive,
  watchSession,
  botTurnLive,
  messagesVersionOf,
  turnLive,
} from "./store.js";
import { isRetentionEnabled, onRetentionChange } from "./retention.js";
import { closeWords } from "./tab-close-words.js";
import { botRowMeta, botRowTooltip } from "./bot-row-meta.js";
import { holdMinuteTick } from "./minute-tick.js";
import { watchClock } from "./locale-time.js";
import { relativeTime } from "./relative-time.js";
import { adoptUnownedComposer, retargetComposer } from "./composer-state.js";
import { info, error as toastError } from "./toast.js";
import { BUS_TAB_CHANGED, emitBus } from "./bus.js";
import { setPageSubtitle, setPageTitle, clearPageTitle } from "./page-title.js";
import type { ClosingChat } from "./close-busy.js";
import type { BotSummary, CloseImpact, RecentClose } from "./wire/types.gen.js";
import { holdFields } from "./unsaved.js";

// --- Types ---

/** Re-exported so the consumers that read a tab's kind keep importing it from
 *  the tab module, while the DEFINITION stays single and server-side. */
export type { TabKind };

/** Re-exported for the same reason: the definition lives in tab-view.ts with the
 *  rest of the view contract. */
export type { TabDotStatus };

/** One row: the shared half, the local half, and the device-local facts. `subject` is replaced
 *  wholesale by each frame. `spec` is a SNAPSHOT (`owns` is immutable; the parent and `pinned` are
 *  read from the subject). `name`, `dotStatus` and `runDot` are the mutable local fields; the dot is
 *  parked here so a rebuild repaints it. The tooltip IS `name`. */
interface TabRow {
  subject: TabSubject;
  spec: TabViewSpec;
  name: string;
  dotStatus?: TabDotStatus | undefined;
  /** When the dot's OUTCOME became true (`ChatHeader.updated_at`). A sibling field, because
   *  `recordDotStatus` compares states by value. */
  dotSince?: number | undefined;
  /** The WORKFLOW mark's state and the breakdown its phrase needs, parked as ONE
   *  field so a rebuilt row cannot repaint the state without the count that
   *  qualifies it. A third mutable local field, live like the dot beside it. */
  runDot?: { status: TabRunDotStatus; tally: TabRunTally } | undefined;
}

/** The workflow mark's states, NARROWED from the dot's with `Extract`. No `done`/`failed`: the live
 *  inventory deletes a terminal run, so the mark WITHDRAWS (as `run-bar.ts` does). No `idle`: no
 *  live run means nothing to report. */
export type TabRunDotStatus = Extract<TabDotStatus, "working" | "waiting" | "input">;

/** How many live runs the ONE mark stands for and their split (the fold is `chat-run-dots.ts`'s),
 *  shown in the tooltip and the announced phrase. */
export interface TabRunTally {
  readonly total: number;
  readonly working: number;
  readonly waiting: number;
  readonly input: number;
}

/** A named constant rather than an inline literal because it is the value a REBUILT row paints from
 *  before its producer next churns. */
const NO_RUNS: TabRunTally = { total: 0, working: 0, waiting: 0, input: 0 };

/** What `openTab` needs. `kind` plus `ref` names the subject; everything else is
 *  a choice about this particular open. */
interface OpenTabFields {
  /** A chat id, an absolute path, a run id. Empty (or absent) for a singleton,
   *  the one kind whose identity is its kind. */
  ref?: string;
  /** An open tab to nest under (a SUB-TAB). A parent that is not open promotes the tab to top level,
   *  as the server's rule does. */
  parent?: string;
  /** Whether closing this tab tears down what it shows (default true); `owns: false` makes a VIEW.
   *  Not derivable from the kind. */
  owns?: boolean;
  /** A label this caller knows and a subject cannot carry. */
  name?: string;
  /** Whether to activate once the tab exists. Default true; a bulk restore passes
   *  false, because the strip is the reader's. */
  activate?: boolean;
  /** Raise no toast for a 404, for a caller that falls back on `not-found`. Default false. */
  quietNotFound?: boolean;
}

type SubTabKind = SubTabRoute["kind"];

/** `route`, a sub-tab singleton's only, names the sub-tab: an open row is pointed at it and a new
 *  row is born on it. Absent, a new row takes the factory's default and an open row keeps its own. */
export type OpenTabArgs =
  | (OpenTabFields & { kind: Exclude<TabKind, SubTabKind>; route?: never })
  | {
      [K in SubTabKind]: OpenTabFields & { kind: K; route?: Extract<SubTabRoute, { kind: K }> };
    }[SubTabKind];

// --- Store ---

interface Callbacks {
  onEmpty: (() => void) | null;
}

interface Internal {
  emptyTimer: ReturnType<typeof setTimeout> | null;
  /** Whether an empty-state respawn is waiting for the pending removes to
   *  settle. See scheduleEmpty: an empty strip whose close is still in flight
   *  must not respawn a chat the rollback may be about to bring back. */
  emptyDeferred: boolean;
  renderQueued: boolean;
  /** The DOM subscriber keys its no-op on this rather than on an empty store, because the two differ
   *  on exactly one transition: the one INTO empty. See the render effect. */
  everOpened: boolean;
  /** The strip scroll a refused close puts back, written by the next renderDOM after the rows
   *  return. */
  stripRestore: StripScroll | null;
  /** Bumped by every reader gesture that can scroll the strip. */
  stripGestures: number;
  /** The active tab boot pointed the strip at whose `onShow` has not run, or "". Its view is not
   *  swapped in and an activation of it is not swallowed by the already-active guard. */
  unshown: string;
}

interface StripScroll {
  top: number;
  left: number;
}

interface State {
  tabs: TabRow[];
  active: string;
}

const state: State = { tabs: [], active: "" };
const callbacks: Callbacks = { onEmpty: null };
const internal: Internal = {
  emptyTimer: null,
  emptyDeferred: false,
  renderQueued: false,
  everOpened: false,
  stripRestore: null,
  stripGestures: 0,
  unshown: "",
};

/** Each tab's position in the SERVER's stored order, the order the section partition is drawn
 *  from: a pin changes only the flag (`internal/tabs/store.go`), so where a pinned or unpinned tab
 *  lands must come from here, never from the partitioned array, or devices would disagree. Learned
 *  from a snapshot, a frame's `order`, an open (appended, as the server does) and a sent reorder. */
const storedRank = new Map<string, number>();
let storedNext = 0;

function noteStoredOrder(ids: readonly string[]): void {
  storedRank.clear();
  storedNext = 0;
  for (const id of ids) {
    storedRank.set(id, storedNext++);
  }
}

/** Caller-supplied names keyed by `(kind, ref)`: a name arrives before the server mints an id, so
 *  the row is BUILT with it, and it survives a re-list. Bounded by `forgetRow`. */
const nameOverrides = new Map<string, string>();

/** A door's sub-tab for a singleton, held for the length of its open and keyed like `nameOverrides`:
 *  whichever path builds the row (the open's response, a frame, a re-list) builds it on `route`.
 *  `reached` names the rows already pointed at it, so the open's end leaves a pill clicked on one. */
interface DoorRoute {
  route: SubTabRoute;
  reached: Set<string>;
}
const doorRoutes = new Map<string, DoorRoute>();

/** Tab ids in ACTIVATION order, most recent first, for a close's hand-over. In memory only (a cold
 *  strip falls back to position 0) and non-reactive. Head is the last settled tab
 *  (`settleActivation`), so a burst hands a close to a tab that loaded; no closed id is held
 *  (`forgetRow`). */
const activationHistory: string[] = [];

function noteActivation(id: string): void {
  const at = activationHistory.indexOf(id);
  if (at >= 0) {
    activationHistory.splice(at, 1);
  }
  activationHistory.unshift(id);
}

function forgetActivation(id: string): void {
  const at = activationHistory.indexOf(id);
  if (at >= 0) {
    activationHistory.splice(at, 1);
  }
}

/** Put a captured entry back behind its ANCHOR (or at the head). A closed anchor falls to the TAIL:
 *  understating recency beats inverting it. */
function restoreActivation(id: string, anchor: string): void {
  if (anchor === "") {
    activationHistory.unshift(id);
    return;
  }
  const at = activationHistory.indexOf(anchor);
  activationHistory.splice(at < 0 ? activationHistory.length : at + 1, 0, id);
}

/** `hasRow` is the second line of defence behind the prune: a stale entry can never be picked even
 *  if a future removal path forgets to forget. */
function mostRecentOpenTab(): string {
  return activationHistory.find((id) => hasRow(id)) ?? "";
}

/** Effects subscribed via `tabsEffect()` re-run on every emit(). State is mutated in place; this
 *  counter is the signal those mutations trip. */
const stateVersion = signal(0);

/** Bumped by every `setTabRoute`, which emits only for the active row: `subTabOf` must also see a
 *  background row's route move. */
const routeVersion = signal(0);

/** The server's list of recent closes, newest first, drawn by the History section: replaced by a snapshot and by each applied frame
 *  carrying `recent`, never edited here. */
const recentList = signal<readonly RecentClose[]>([]);

/** The list of recent closes as a TRACKED read. */
export function recentClosed(): readonly RecentClose[] {
  return recentList.value;
}

/** History's pane while it fills the main area, else null. Per-device and never a tab: `state.active`
 *  keeps the tab under it, marked unshown, so leaving History lands there. */
const historyPane = signal<HistoryTab | null>(null);

/** History's view; not in `TAB_VIEWS`, which is keyed by tab kind. */
const HISTORY_VIEW = "#history-view";

/** The pane History shows, or null while it is not on screen. Reactive. */
export function historyPaneTab(): HistoryTab | null {
  return historyPane.value;
}

/** The pane More opens on: the one History last showed on this screen. */
let lastHistoryPane: HistoryTab = "chats";

/** The tab drawn selected in the sections: none while History shows. */
function selectedTabId(): string {
  return historyPane.peek() === null ? state.active : "";
}

/** Reactive counter for DOT writes, which do not `emit()`; only `subscribeTabCues` reads it. */
const dotVersion = signal(0);

/** Tracked so _resetForTest can dispose them and start fresh; production never disposes. */
const moduleEffects: (() => void)[] = [];

function emit(): void {
  stateVersion.value = stateVersion.peek() + 1;
}

function tabsEffect(fn: (s: State) => void): void {
  const cleanup = effect(() => {
    // eslint-disable-next-line @typescript-eslint/no-unused-expressions
    stateVersion.value; // subscribe
    fn(state);
  });
  moduleEffects.push(cleanup);
}

/** Reactive read of the tab-set version: an effect calling this re-runs on every committed tab
 *  mutation. For writers painting rows from outside the strip (run-dots.ts), whose target row can
 *  arrive a round trip after the event that made it paintworthy. */
export function tabSetVersion(): number {
  return stateVersion.value;
}

function subjectKey(kind: TabKind, ref: string): string {
  return joinKey(kind, ref);
}

function rowOfID(id: string): TabRow | undefined {
  return state.tabs.find((t) => t.subject.id === id);
}

/** How many parents a row sits under: 0 for a top-level tab, 1 for a child, 2 for
 *  a grandchild. Walks the SUBJECT's parent chain through the current rows and
 *  stops at an orphan, so a hand-edited cycle cannot spin it. */
function depthOf(row: TabRow): number {
  let depth = 0;
  let parent = row.subject.parent;
  while (parent !== "" && depth < state.tabs.length) {
    const next = rowOfID(parent);
    if (next === undefined) {
      break;
    }
    depth++;
    parent = next.subject.parent;
  }
  return depth;
}

// --- The name a row renders ---

/** The label for a subject: the caller's override when one was supplied, else
 *  the factory's derived default. One expression, so a rebuilt row cannot lose an
 *  override and an override cannot outlive its tab. */
function nameFor(subject: TabSubject, spec: TabViewSpec): string {
  return nameOverrides.get(subjectKey(subject.kind, subject.ref)) ?? spec.name;
}

function buildRow(subject: TabSubject): TabRow {
  const key = subjectKey(subject.kind, subject.ref);
  const door = doorRoutes.get(key);
  door?.reached.add(subject.id);
  const made = materializeTab(subject);
  const spec = door === undefined ? made : { ...made, route: door.route };
  const row: TabRow = { subject, spec, name: nameFor(subject, spec) };
  if (spec.dotStatus !== undefined) {
    row.dotStatus = spec.dotStatus;
  }
  return row;
}

/** Called from both removal paths (an applied `removed_ids`, and a snapshot that no longer holds the
 *  tab) so neither can leak. */
function forgetRow(row: TabRow): void {
  nameOverrides.delete(subjectKey(row.subject.kind, row.subject.ref));
  // The one function every removal door already calls, which is what makes the MRU
  // prune structural and prunes a whole cascade in the loop that removes it.
  forgetActivation(row.subject.id);
}

// --- Ordering ---

/** Reads the SUBJECT's parent, so the tab module needs nothing from the chat store to lay itself
 *  out. */
function childrenOf(id: string): TabRow[] {
  return state.tabs.filter((t) => t.subject.parent === id);
}

/** Insert a row at its canonical position: a sub-tab right after its parent's existing children,
 *  a top-level tab at the end. Keeping `state.tabs` parent-anchored means render and keyboard order
 *  need no grouping logic of their own. */
function insertRow(row: TabRow): void {
  // The one place a tab enters the projection, so the one place this is recorded.
  internal.everOpened = true;
  const parent = row.subject.parent;
  if (parent === "") {
    state.tabs.push(row);
    storedRank.set(row.subject.id, storedNext++);
    applySectionOrder();
    return;
  }
  const pIdx = state.tabs.findIndex((t) => t.subject.id === parent);
  if (pIdx < 0) {
    // An orphan (parent not open here) behaves as top-level rather than
    // vanishing: a tab nobody can see is worse than a tab in the wrong place.
    state.tabs.push(row);
    storedRank.set(row.subject.id, storedNext++);
    applySectionOrder();
    return;
  }
  let at = pIdx + 1;
  while (at < state.tabs.length && state.tabs[at]?.subject.parent === parent) {
    at++;
  }
  state.tabs.splice(at, 0, row);
}

/** Group `rows` into [parent, ...its whole descendant tree] runs, in array order, so the section
 *  partition and Move up/down move a parent and its subtree as one unit. Membership is tested
 *  against every row already in a group, or a grandchild becomes an orphan top-level group. */
function groupsOf(rows: readonly TabRow[]): TabRow[][] {
  const groups: TabRow[][] = [];
  for (const t of rows) {
    const owner =
      t.subject.parent === ""
        ? undefined
        : groups.findLast((g) => g.some((m) => m.subject.id === t.subject.parent));
    if (owner === undefined) {
      groups.push([t]);
      continue;
    }
    owner.push(t);
  }
  return groups;
}

function tabGroups(): TabRow[][] {
  return groupsOf(state.tabs);
}

/** The sidebar section a group lives in, from its head's subject. A sub-tab is in its group's. */
type SectionKey = "open" | "pinned" | "bots";

/** Sections in the order they are drawn; a group's rank is its index here. */
const SECTION_ORDER: readonly SectionKey[] = ["open", "pinned", "bots"];

function sectionOf(head: TabRow): SectionKey {
  if (head.subject.bot === true) {
    return "bots";
  }
  return head.subject.pinned ? "pinned" : "open";
}

/** `rows` grouped by section in `SECTION_ORDER`, each section in stored order (a head the
 *  stored order does not know keeps its array place, after those it does), each parent's
 *  descendants still behind it. */
function sectionPartition(rows: readonly TabRow[]): readonly TabRow[] {
  const ranked = groupsOf(rows).flatMap((g, i) => {
    const head = g[0];
    return head === undefined
      ? []
      : [
          {
            g,
            i,
            section: SECTION_ORDER.indexOf(sectionOf(head)),
            stored: storedRank.get(head.subject.id) ?? Number.MAX_SAFE_INTEGER,
          },
        ];
  });
  ranked.sort((a, b) => a.section - b.section || a.stored - b.stored || a.i - b.i);
  return ranked.flatMap((r) => r.g);
}

/** Reorder `state.tabs` by the section partition: a RENDERING rule over the stored order, so a pin
 *  or an unpin moves a row only by its stored position. In the ARRAY rather than the render,
 *  because a drop and the keyboard arrows both read DOM order back as the truth, and a render-time
 *  sort would make them disagree with what is stored. */
function applySectionOrder(): void {
  state.tabs = [...sectionPartition(state.tabs)];
}

/** Expand a top-level order into the exact set `reorder_tabs` demands: every open tab once, each
 *  parent followed by its descendant tree. A drag reads back top-level ids only, so without this
 *  every drop on a strip holding a sub-tab would be a 409. */
function expandOrder(order: readonly string[]): string[] {
  const remaining = new Map(state.tabs.map((t) => [t.subject.id, t]));
  const out: string[] = [];
  const take = (id: string): void => {
    if (!remaining.has(id)) {
      return;
    }
    remaining.delete(id);
    out.push(id);
    for (const c of childrenOf(id)) {
      take(c.subject.id);
    }
  };
  for (const id of order) {
    take(id);
  }
  // Anything the gesture did not name keeps its position at the end. Parents go
  // through take() so their children follow them rather than trailing the strip.
  for (const t of [...remaining.values()]) {
    take(t.subject.id);
  }
  return out;
}

// --- The sync target ---

/** Adopt a whole snapshot: the boot read, and the answer to a gap or a 409.
 *
 *  A snapshot is the COMPLETE set at a version tabs-sync already checked (`readList` discards
 *  anything older), so a tab absent from it really is closed; a DELTA's `order` never implies
 *  closure. Surviving rows are REUSED, so a name override, a dot and the spec ride through a
 *  re-list and the lazy singleton imports are not re-entered. */
function reset(subjects: readonly TabSubject[], recent: readonly RecentClose[]): void {
  recentList.value = recent;
  const before = new Map(state.tabs.map((t) => [t.subject.id, t]));
  const next: TabRow[] = [];
  for (const subject of subjects) {
    const existing = before.get(subject.id);
    if (existing === undefined) {
      next.push(buildRow(subject));
      continue;
    }
    before.delete(subject.id);
    replaceRowSubject(existing, subject);
    next.push(existing);
  }
  state.tabs = next;
  noteStoredOrder(subjects.map((s) => s.id));
  if (next.length > 0) {
    internal.everOpened = true;
  }
  // An authoritative list is a complete set, so a dropped row's local teardown runs here. A row this
  // device optimistically removed is no longer in the projection, so its machine op owns the teardown.
  for (const row of before.values()) {
    forgetRow(row);
    tearDown(row);
  }
  applySectionOrder();

  // BOOT (nothing active): point at this screen's last tab, or the first, WITHOUT running `onShow`;
  // app.ts performs the one boot activation, so a re-list never re-fetches a view's content. A LATER
  // re-list that dropped the active tab hands over properly; `local: false`, so a set this device did
  // not author never respawns a chat here.
  if (state.active === "") {
    const saved = activeView();
    state.active = saved !== "" && hasRow(saved) ? saved : (state.tabs[0]?.subject.id ?? "");
    if (state.active !== "") {
      // The one place a real id reaches `state.active` without an activation, so it heads the MRU
      // by hand until boot's activation settles it.
      noteActivation(state.active);
      internal.unshown = state.active;
    }
    emit();
    return;
  }
  if (!hasRow(state.active)) {
    emit();
    activateSuccessor(false);
    return;
  }
  reselectAfterRemoval();
  emit();
}

/** Apply ONE committed mutation, already version-checked by tabs-sync.
 *
 *  `local` (this frame echoes our own dispatch) gates only the empty-strip respawn. A locally closed
 *  tab already left the projection, so its teardown runs from confirmClose; what lands here is a
 *  remote close, torn down as the row leaves. `changed` is an upsert by id, `removed_ids` the ONLY
 *  statement of closure, `order` a permutation. */
function apply(delta: TabsChangedPayload, local: boolean): void {
  if (delta.recent !== undefined) {
    recentList.value = delta.recent.items;
  }
  const changed = delta.changed;
  if (changed !== undefined) {
    upsertSubject(changed);
  }

  const removed = delta.removed_ids ?? [];
  let lostActive = false;
  for (const id of removed) {
    storedRank.delete(id);
    const at = state.tabs.findIndex((t) => t.subject.id === id);
    if (at < 0) {
      continue;
    }
    // eslint-disable-next-line @typescript-eslint/no-non-null-assertion -- guarded by the index check
    const row = state.tabs[at]!;
    // REMOVE, then tear down: a teardown must observe a state the tab already left, or a hook that
    // closes its own tab recurses until the stack dies.
    state.tabs.splice(at, 1);
    if (state.active === id) {
      lostActive = true;
    }
    forgetRow(row);
    tearDown(row);
  }

  const order = delta.order;
  if (order !== undefined) {
    // A PERMUTATION: an id the order does not name sorts LAST and is never closed.
    state.tabs = permute(state.tabs, (t) => t.subject.id, order);
    noteStoredOrder(state.tabs.map((t) => t.subject.id));
    applySectionOrder();
  }

  if (lostActive) {
    // An active view naming no open tab hands over to the most recently visited
    // tab still open, which is the same rule every other removal path applies.
    activateSuccessor(local);
  }
  reselectAfterRemoval();
  emit();
}

/** Upsert one subject: the frame-apply path for `changed` and adoptSubject's paint. One code path,
 *  so the echo of an adopted open changes nothing. */
function upsertSubject(subject: TabSubject): void {
  const existing = rowOfID(subject.id);
  if (existing === undefined) {
    insertRow(buildRow(subject));
    return;
  }
  replaceRowSubject(existing, subject);
  applySectionOrder();
}

/** Replace a kept row's SUBJECT wholesale. The spec, name override and dot stay, because `owns` is
 *  immutable after open and every reader of the parent takes it from the subject; the one
 *  re-materialization is a new ref (the server's rename follow). The old spec then hands its state
 *  over (`onRetarget`) or is torn down, and an active row writes its new address in place, so Back
 *  does not return to the old path, and shows the new ref. */
function replaceRowSubject(row: TabRow, subject: TabSubject): void {
  const was = row.subject;
  row.subject = subject;
  if (subject.ref === was.ref) {
    row.name = nameFor(subject, row.spec);
    return;
  }
  if (row.spec.onRetarget === undefined) {
    tearDown(row);
  } else {
    row.spec.onRetarget(subject.ref);
  }
  nameOverrides.delete(subjectKey(was.kind, was.ref));
  row.spec = materializeTab(subject);
  row.name = nameFor(subject, row.spec);
  if (state.active === subject.id && !activationPending()) {
    replaceRoute(row.spec.route);
    row.spec.onShow?.();
    refreshActiveView();
  }
}

/** `owns: false` tears down nothing: dismissing a view must not kill the work it watched. The
 *  teardown is client-local and identical whoever closed the tab. */
function tearDown(row: TabRow): void {
  if (!row.spec.owns) {
    return;
  }
  row.spec.onClose?.();
}

function hasRow(id: string): boolean {
  return state.tabs.some((t) => t.subject.id === id);
}

const target: TabsTarget = { reset, apply };
registerTabsTarget(target);

// --- Activation (this device's alone) ---

/** Dismiss the phone drawer, because the reader asked for a DESTINATION. Belongs to a navigation
 *  gesture, not a view change: the view effect re-runs on every projection mutation, and a close
 *  must leave the drawer put. A state no-op on desktop. */
function revealActiveView(): void {
  $.sidebar.classList.remove("open");
}

/** THE one caller of `viewStale`, so all ten kinds are gated in one place and none can answer it by
 *  accident from its own `onShow`. */
function rowStale(row: TabRow): boolean {
  return viewStale(row.subject.kind, row.subject.ref);
}

/** A fresh view resolves at once; the promise is the spec's `refresh` contract. */
function refreshRow(row: TabRow, signal: AbortSignal): Promise<void> {
  return rowStale(row) ? row.spec.refresh(signal) : Promise.resolve();
}

/** The newest activation: scheduled, running or finished. KEPT until a newer activation replaces
 *  it, so a retry of its refresh and the abort of its load both find it. */
interface ActivationRecord {
  readonly gen: number;
  /** The tab. */
  readonly id: string;
  /** Started by a consequence (a close's successor, a rollback, boot), not a reader's switch, so no
   *  action owns its failure and `watchRefresh` paints it. */
  readonly quiet: boolean;
  /** A fresh activation of the tab already active, which shows its view again. */
  readonly again: boolean;
  /** Aborted when a newer activation replaces this one, which stops its load. */
  readonly controller: AbortController;
  /** Resolves when the half has run, or was superseded before running. */
  readonly done: Promise<void>;
  readonly resolveDone: () => void;
  /** The activation half has run. */
  ran: boolean;
  /** The latest refresh rejected. */
  failed: boolean;
  /** The latest refresh, set when the half runs and replaced by a retry. */
  refresh: Promise<void> | null;
}

/** Bumped by every activation request; a deferred half runs only while its generation is the
 *  newest. */
let switchGen = 0;
let currentActivation: ActivationRecord | null = null;
/** The tab whose activation last settled: where a failed switch returns. */
let settledActive = "";
/** The chat whose view an activation last showed. */
let shownChat = "";

function recordOf(gen: number): ActivationRecord | undefined {
  return currentActivation?.gen === gen ? currentActivation : undefined;
}

function activationPending(): boolean {
  return currentActivation !== null && !currentActivation.ran;
}

/** Record `id` as visited and as a failed switch's return target once its activation's refresh
 *  resolved, only for the newest generation: a tab that never loaded is neither. */
function settleActivation(gen: number, id: string): void {
  if (gen !== switchGen) {
    return;
  }
  noteActivation(id);
  settledActive = id;
}

/** The chat row the composer should act for while a non-chat tab is shown: the painted chat's,
 *  else the most recently settled chat tab's. */
function chatRowToReselect(): TabRow | undefined {
  const painted = getPaintedId();
  const paintedRow = painted === "" ? undefined : rowOfID(tabIdFor("chat", painted));
  if (paintedRow !== undefined) {
    return paintedRow;
  }
  for (const id of activationHistory) {
    const row = rowOfID(id);
    if (row?.subject.kind === "chat") {
      return row;
    }
  }
  return undefined;
}

/** A non-chat target's gesture: point the active chat back at the one on screen, so a burst
 *  A, B, Settings leaves the reader acting for A, never for B, which never painted. */
function reselectPaintedChat(): void {
  const row = chatRowToReselect();
  if (row !== undefined) {
    if (row.subject.ref !== getActiveId()) {
      row.spec.onSelect?.();
    }
    return;
  }
  if (getActiveId() !== "") {
    setActive("");
    retargetComposer("");
  }
}

/** A removal left a non-chat tab shown and the store naming no chat: act for the one the reader was
 *  last on, as that tab's own activation did. */
function reselectAfterRemoval(): void {
  if (getActiveId() === "" && rowOfID(state.active)?.subject.kind !== "chat") {
    reselectPaintedChat();
  }
}

interface ActivationOpts {
  readonly quiet: boolean;
  /** Start a fresh activation of the tab already active (a Retry after a failed load). */
  readonly again?: boolean;
  /** Run the activation half in this task: boot, where nothing has painted that could go first,
   *  and a refused switch's revert or a close's put-back, whose notice is raised when it returns. */
  readonly now?: boolean;
  /** When the reader began waiting for this view (`performance.now()` clock), which the cover's
   *  show window counts from; the gesture by default. */
  readonly waitingSince?: number;
}

/** The GESTURE half, run inside the click: the outgoing chat's park reads at the clean layout the
 *  click starts from, then only writes that read no layout. The strip, the device view, the active
 *  chat and the cover move now; `runActivation` shows the view after this frame paints, or in this
 *  task for `now` and an empty chat, which gets no cover. Answers the record installed, or
 *  undefined when nothing changed. */
function beginActivation(id: string, opts: ActivationOpts): ActivationRecord | undefined {
  const row = rowOfID(id);
  if (row === undefined) {
    return undefined;
  }
  if (historyPane.peek() !== null) {
    if (opts.quiet) {
      // The app moved the view, not the reader: History stays up over its new tab.
      parkUnderHistory(id);
      return undefined;
    }
    historyPane.value = null;
  }
  if (id === state.active && opts.again !== true && internal.unshown !== id) {
    return undefined;
  }
  internal.unshown = "";
  const ref = row.subject.kind === "chat" ? row.subject.ref : "";
  dropParkReads();
  if (ref !== "" && ref !== getPaintedId()) {
    takeParkReads();
  }
  // At the clean style the click starts from, so its focusability check forces nothing.
  moveFocusOffTranscript();
  state.active = id;
  setActiveView(id);
  switchGen += 1;
  let now = opts.now === true;
  if (ref !== "") {
    if (ref !== getActiveId()) {
      row.spec.onSelect?.();
    }
    const session = get(ref);
    if (session !== undefined && isEmptyChat(session)) {
      // Its page is local and loads nothing, so it shows in this task and a cover would only flash.
      dropCover();
      now = true;
    } else if (!transcriptPainted(ref)) {
      holdCover(ref, opts.waitingSince);
    } else if (coverShown()) {
      // A slow switch's skeleton already stands over that chat's empty view: the parked chat's
      // paint lifts it over its own turns.
      holdCover(ref);
    } else {
      // A parked or mounted view shows its own turns: the outgoing view stays on screen until the
      // activation swaps them, and a cover held but not shown would only hide them.
      dropCover();
    }
  } else {
    reselectPaintedChat();
  }
  if (currentActivation !== null) {
    currentActivation.controller.abort();
    currentActivation.resolveDone();
  }
  let resolveDone: () => void = () => undefined;
  const done = new Promise<void>((resolve) => {
    resolveDone = resolve;
  });
  const record: ActivationRecord = {
    gen: switchGen,
    id,
    quiet: opts.quiet,
    again: opts.again === true,
    controller: new AbortController(),
    done,
    resolveDone,
    ran: false,
    failed: false,
    refresh: null,
  };
  currentActivation = record;
  emit();
  if (row.subject.kind !== "chat") {
    // After `emit`'s `holdView` hid the chat view: a cover lifted while it shows starts a fade-out
    // that a hidden view never ends, which would then play over the chat's next show.
    dropCover();
  }
  paintStripNow();
  const gen = record.gen;
  if (now) {
    runActivation(gen);
  } else {
    afterNextPaint(() => {
      runActivation(gen, true);
    });
  }
  return record;
}

/** The ACTIVATION half, in its own task: show the view and start its refresh, only while `gen` is
 *  the newest. A superseded target runs nothing: no `onShow`, no fetch, no paint. `deferred` is a
 *  run after the gesture's frame, whose layout is clean. */
function runActivation(gen: number, deferred = false): void {
  const record = recordOf(gen);
  if (record === undefined || record.ran) {
    return;
  }
  const row = rowOfID(record.id);
  record.ran = true;
  if (row === undefined) {
    record.resolveDone();
    return;
  }
  const target = row.subject.kind === "chat" ? row.subject.ref : "";
  if (deferred && target !== "" && target !== getPaintedId() && !coverHeld()) {
    // Uncovered, the outgoing transcript stayed in reach through that frame.
    takeParkReads();
  }
  clearViewLoadError(row.spec.view);
  try {
    // First: a chat's restore writes the scroll offset, which a scroller with no box cannot take.
    if (revealWaits(row)) {
      revealAtSwap(row);
    } else {
      revealView(row);
    }
    // A chat this file showed and that is still painted is mounted; showing it again would re-key
    // its rail and clear what it painted. One whose removal cleared the painted chat and that is
    // shown again is not mounted. A Retry's fresh activation clears its own failure box.
    const chat = row.subject.kind === "chat" ? row.subject.ref : "";
    const mounted = chat !== "" && chat === shownChat && chat === getPaintedId();
    if (mounted && !record.again) {
      // No paint follows for a mounted chat, so the gesture's cover lifts over the revealed transcript.
      releaseCover(chat);
    }
    if (!mounted || record.again) {
      if (rowStale(row)) {
        row.spec.prefetch?.(record.controller.signal);
      }
      row.spec.onShow?.();
      if (chat !== "") {
        shownChat = chat;
      }
    }
    record.refresh = refreshRow(row, record.controller.signal);
  } catch (e) {
    // A defect in showing the view or starting its refresh must never leave the cover up or the
    // record unwatched; a paint that throws lifts its own cover (messages.ts `paint`).
    console.error("tab activation failed", record.id, e);
    dropCover();
    record.refresh = Promise.reject(
      new ActionError("Could not show that tab", { code: "show_failed" }),
    );
  }
  pushRoute(row.spec.route);
  watchRefresh(record, row);
  // Last, so a caller awaiting `done` resumes after a refresh that already resolved has settled.
  record.resolveDone();
}

/** Attach both handlers to the record's current refresh, so no refresh promise goes unobserved: a
 *  resolve settles the activation, a rejection marks it failed and, for a quiet activation still
 *  current, paints the in-view failure (a reader's switch leaves its failure to `tabs.switch`). */
function watchRefresh(record: ActivationRecord, row: TabRow): void {
  const p = record.refresh;
  p?.then(
    () => {
      if (record.refresh === p) {
        record.failed = false;
        settleActivation(record.gen, record.id);
      }
    },
    () => {
      if (record.refresh !== p) {
        return; // a retry replaced this attempt; its own watch decides
      }
      record.failed = true;
      if (record.gen === switchGen && record.quiet) {
        showLoadFailure(row);
      }
    },
  );
}

function showLoadFailure(row: TabRow): void {
  dropCover();
  if (row.spec.onLoadFailed !== undefined) {
    row.spec.onLoadFailed();
    return;
  }
  showViewLoadError(row.spec.view, () => {
    void switchCommand.dispatch({ to: row.subject.id, subject: noticeSubjectOf(row) });
  });
}

/** The shown view's refresh, for the two invalidation triggers (an SSE gap's reconcile, a page
 *  resume): History's lists while History shows, else the active row's, a no-op on an empty strip
 *  and while an activation is pending, whose own refresh runs a moment later. Owns its failure;
 *  emits nothing, pushes no route and touches no state. */
export function refreshActiveView(): void {
  if (historyPane.peek() !== null) {
    loadHistoryPane();
    return;
  }
  const row = rowOfID(state.active);
  if (row === undefined || activationPending()) {
    return;
  }
  const bound = AbortSignal.timeout(SWITCH_LOAD_MS);
  const record = currentActivation?.id === row.subject.id ? currentActivation : null;
  const signal = record === null ? bound : AbortSignal.any([bound, record.controller.signal]);
  const shown = (): boolean => state.active === row.subject.id && !activationPending();
  refreshRow(row, signal).then(
    () => {
      if (shown()) {
        clearViewLoadError(row.spec.view);
      }
    },
    () => {
      if (shown()) {
        showLoadFailure(row);
      }
    },
  );
}

/** Advanced by every navigation request and by every user move to a different tab, never by a
 *  move the app made on its own (`activateTabQuietly`'s callers). */
let navigationSeq = 0;

/** Claim the view for a request that resolves later (a create, a fork, an open). The ticket stays
 *  held until the user moves to another tab or a later request claims; `navigationHeld` says
 *  whether the reply may still take the view. */
export function claimNavigation(): number {
  return ++navigationSeq;
}

export function navigationHeld(ticket: number): boolean {
  return ticket === navigationSeq;
}

/** Advanced by every close of the active tab that hands the view to another tab, the reader's
 *  act. */
let activeCloses = 0;

/** Activate an existing tab, and reveal it: this is the reader picking a destination. Every gesture
 *  door lands here: a row tap, Enter on a focused row, and `openTab`. Resolves once the activation
 *  half has run (or was superseded); the tab already active starts nothing and resolves with its
 *  own activation. */
export function activateTab(id: string): Promise<void> {
  if ((state.active !== id || historyPane.peek() !== null) && rowOfID(id) !== undefined) {
    navigationSeq++;
  }
  revealActiveView();
  if (id === state.active && internal.unshown !== id) {
    return currentActivation?.id === id ? currentActivation.done : Promise.resolve();
  }
  const row = rowOfID(id);
  if (row === undefined) {
    return Promise.resolve();
  }
  // The gesture half runs inside this call (the action's `optimistic`), so the record is current.
  void switchCommand.dispatch({ to: id, subject: noticeSubjectOf(row) });
  return currentActivation?.id === id ? currentActivation.done : Promise.resolve();
}

/** Make `id` the tab under History without showing it, so leaving History lands there. */
function parkUnderHistory(id: string): void {
  state.active = id;
  internal.unshown = id;
  setActiveView(id);
  emit();
}

function loadHistoryPane(): void {
  void import("./history.js").then(
    ({ loadHistoryView, refreshHistoryView }) => {
      loadHistoryView();
      refreshHistoryView();
    },
    () => {
      // The page's module never arrived, so its lists still hold the shipped empty-list sentence.
      for (const id of ["history-table", "history-runs"]) {
        maybeEl(id)?.replaceChildren(historyLoadError(loadHistoryPane));
      }
    },
  );
}

/** Show History in the main area, on `tab` or else the pane it last showed: the reader picked a
 *  destination, so it supersedes a pending activation and an open still in flight. Opens no tab;
 *  the active tab stays under it, unshown. */
export function showHistoryView(tab?: HistoryTab): void {
  navigationSeq++;
  revealActiveView();
  presentHistory(tab);
}

/** `showHistoryView` without the reader's navigation: a failed switch's return to History. */
function presentHistory(tab?: HistoryTab): void {
  const pane = tab ?? historyPane.peek() ?? lastHistoryPane;
  lastHistoryPane = pane;
  if (historyPane.peek() !== null) {
    if (historyPane.peek() !== pane) {
      historyPane.value = pane;
      emit();
    }
    return;
  }
  dropParkReads();
  moveFocusOffTranscript();
  // Held while History shows (scheduleEmpty); leaving it schedules again.
  cancelEmptyRespawn();
  internal.unshown = state.active;
  switchGen += 1;
  if (currentActivation !== null) {
    currentActivation.controller.abort();
    currentActivation.resolveDone();
    currentActivation = null;
  }
  reselectPaintedChat();
  historyPane.value = pane;
  emit();
  dropCover();
  paintStripNow();
  loadHistoryPane();
}

/** Switch the pane History shows; a no-op while History is not on screen. */
export function setHistoryPane(tab: HistoryTab): void {
  if (historyPane.peek() === null || historyPane.peek() === tab) {
    return;
  }
  historyPane.value = tab;
  lastHistoryPane = tab;
  emit();
}

/** Leave History for the tab under it, else the most recent one, else the empty strip: an open
 *  intent naming the root route (a workspace notification's click). A no-op while History is not
 *  on screen. */
export function leaveHistoryView(): void {
  if (historyPane.peek() === null) {
    return;
  }
  const next =
    state.active !== "" ? state.active : mostRecentOpenTab() || (state.tabs[0]?.subject.id ?? "");
  if (next !== "") {
    void activateTab(next);
    return;
  }
  historyPane.value = null;
  emit();
  showEmptySurface();
  scheduleEmpty();
}

/** Activate a tab WITHOUT dismissing the drawer: the app moved the view, the reader did not (a
 *  close handing the view to its successor). Deferred like a switch, but it never reverts: its
 *  failure is painted in the view. */
function activateTabQuietly(id: string): void {
  beginActivation(id, { quiet: true });
}

/** Hand the active view to a departed tab's successor: the most recently settled open tab, else the
 *  first. Recency, not position: a pin or a sub-tab routinely puts a stranger first.
 *
 *  `local` gates the empty-strip respawn: a chat minted for ANOTHER device's close propagates back
 *  to every device, the loop that minted a chat every 1.5s. */
function activateSuccessor(local: boolean): void {
  const recent = mostRecentOpenTab();
  const next = recent !== "" ? recent : (state.tabs[0]?.subject.id ?? "");
  if (next !== "") {
    state.active = "";
    activateTabQuietly(next);
    return;
  }
  state.active = "";
  setActiveView("");
  dropCover();
  // The departed tab's activation must not count as binding the row a re-list or rollback puts back.
  if (currentActivation !== null) {
    currentActivation.controller.abort();
    currentActivation.resolveDone();
    currentActivation = null;
  }
  if (local) {
    scheduleEmpty();
  }
}

/** Boot's one activation, after `listTabs()`: runs both activation halves at once for the tab this
 *  SCREEN was last on when the URL is the root or names that tab. A URL naming another tab leaves it
 *  unshown for the URL's own route to replace, so a hidden view never fetches or paints at boot.
 *  Separate from `reset`, which also runs on every re-list where a re-fetch would be a round trip
 *  for nothing. */
export function activateRestoredTab(): void {
  const id = state.active;
  if (id === "") {
    return;
  }
  internal.unshown = id;
  const route = parseRoute(location.pathname, location.hash);
  const root = route.kind === "chat" && route.id === "";
  if (root || tabIdForRoute(route) === id) {
    // The time origin: the reader has watched an empty chat area since the page began loading.
    beginActivation(id, { quiet: true, now: true, waitingSince: 0 });
  }
}

/** Show the tab boot left unshown, when it is still the active one: the fallback for a URL whose
 *  route could not open its own view. A no-op once any activation has run. */
export function showUnshownTab(): void {
  if (internal.unshown !== "" && internal.unshown === state.active) {
    // Still boot: the reader has watched an empty chat area since the page began loading.
    beginActivation(internal.unshown, { quiet: true, waitingSince: 0 });
  }
}

/** Run the pending activation half now, as its scheduled task would. */
// deadset:ignore DS1102 -- test seam: flushes the deferred activation half
export function flushActivationForTest(): void {
  if (currentActivation !== null) {
    runActivation(currentActivation.gen);
  }
}

// --- The reader's switch (`tabs.switch`) ---

/** Pauses between a failed load and its retry; two retries in all. */
const SWITCH_BACKOFF_MS = [300, 600] as const;

/** Each dispatch's generation, keyed by its args object: the framework hands `optimistic` and `run`
 *  the same one. */
const genOfArgs = new WeakMap<SwitchArgs, number>();

function beginSwitch(args: SwitchArgs): SwitchOp {
  const from = settledActive;
  const history = historyPane.peek();
  const covered = history !== null ? state.active : "";
  let record: ActivationRecord | undefined;
  if (args.to !== state.active || internal.unshown === args.to) {
    record = beginActivation(args.to, { quiet: false });
  } else if (currentActivation?.id === args.to && !currentActivation.failed) {
    // A toast's Retry pressed after the reader came back to that tab: join its activation.
    record = currentActivation;
  } else {
    // A toast's Retry on the failed tab the reader stayed on: load it again.
    record = beginActivation(args.to, { quiet: false, again: true });
  }
  if (record === undefined) {
    return { gen: switchGen, from, history, covered }; // no row: `settle` finds no generation and answers superseded
  }
  genOfArgs.set(args, record.gen);
  return { gen: record.gen, from, history, covered };
}

/** Resolve or reject with `p`, or reject with `signal.reason` once `signal` aborts first. */
function untilAborted<T>(p: Promise<T>, signal: AbortSignal): Promise<T> {
  let onAbort = (): void => undefined;
  const aborted = new Promise<never>((_resolve, reject) => {
    onAbort = (): void => {
      const reason: unknown = signal.reason;
      reject(reason instanceof Error ? reason : new DOMException("aborted", "AbortError"));
    };
    if (signal.aborted) {
      onAbort();
    } else {
      signal.addEventListener("abort", onAbort, { once: true });
    }
  });
  return Promise.race([p, aborted]).finally(() => {
    signal.removeEventListener("abort", onAbort);
  });
}

function pause(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

/** The verdict of a switch: up to three loads of the target's view, re-checking after every wait
 *  that the switch is still the newest and still the tab on screen, so one the reader left never
 *  reverts or toasts. Attempt 1 is the activation half's own refresh; a retry re-runs only the
 *  refresh, against the same record. */
async function settleSwitch(args: SwitchArgs, signal: AbortSignal): Promise<SwitchVerdict> {
  const gen = genOfArgs.get(args);
  const live = (): boolean => gen === switchGen && state.active === args.to;
  const rec = gen === undefined ? undefined : recordOf(gen);
  if (rec === undefined || !live()) {
    return "superseded";
  }
  for (let n = 1; ; n++) {
    try {
      let attempt: Promise<void>;
      if (n === 1) {
        await untilAborted(rec.done, signal);
        if (!live() || rec.refresh === null) {
          return "superseded";
        }
        attempt = rec.refresh;
      } else {
        const row = rowOfID(args.to);
        if (row === undefined) {
          return "superseded";
        }
        attempt = refreshRow(row, AbortSignal.any([signal, rec.controller.signal]));
        rec.refresh = attempt;
        watchRefresh(rec, row);
      }
      await untilAborted(attempt, signal);
      return live() ? "shown" : "superseded";
    } catch (e) {
      if (!live()) {
        return "superseded";
      }
      if (signal.aborted) {
        throw e; // the dispatch's cancel or its timeout: the framework words which
      }
      if (!(e instanceof ActionError)) {
        throw e;
      }
      if (e.code === "aborted") {
        return "superseded"; // the record's controller: a newer activation took over
      }
      const backoff = SWITCH_BACKOFF_MS[n - 1];
      if (backoff === undefined || !switchRetryable(e)) {
        throw e;
      }
      try {
        // Also cut short by a newer activation, so a superseded switch settles at once.
        await untilAborted(pause(backoff), AbortSignal.any([signal, rec.controller.signal]));
      } catch (cut) {
        if (!live()) {
          return "superseded";
        }
        throw cut; // the dispatch's cancel or its timeout
      }
      if (!live()) {
        return "superseded";
      }
    }
  }
}

/** The tab a failed switch to `to` returns to: the last settled one, else the most recent open
 *  one, else any; "" when `to` is the only tab left. Never a tab another device closed. */
function revertTarget(to: string, from: string): string {
  if (from !== to && hasRow(from)) {
    return from;
  }
  return (
    activationHistory.find((id) => id !== to && hasRow(id)) ??
    state.tabs.find((t) => t.subject.id !== to)?.subject.id ??
    ""
  );
}

function revertSwitch(args: SwitchArgs, op: SwitchOp, err: ActionErrorLike): boolean {
  if (op.gen !== switchGen || state.active !== args.to) {
    return false;
  }
  const row = rowOfID(args.to);
  const gone = err.status === 404;
  const failedEl = elementOf(args.to);
  const focusOnRow = failedEl !== null && document.activeElement === failedEl;
  const target = revertTarget(args.to, op.from);
  let stays = false;
  if (op.history !== null) {
    // The reader left History for the failed tab: History comes back over the tab it covered.
    presentHistory(op.history);
    const under = hasRow(op.covered) ? op.covered : target;
    if (under !== "") {
      beginActivation(under, { quiet: true, now: true });
    }
    if (focusOnRow) {
      focusHistoryEntry();
    }
    stays = true;
  } else if (target !== "") {
    beginActivation(target, { quiet: true, now: true });
    if (focusOnRow) {
      elementOf(target)?.focus();
    }
  } else if (!gone && row !== undefined) {
    // Nowhere to return to: stay, stop a load a timeout left running, and paint the in-view Retry.
    currentActivation?.controller.abort();
    showLoadFailure(row);
    stays = true;
  }
  if (gone && row?.subject.kind === "chat") {
    // Before the notice, so it resolves the chat as gone and offers no Open. A gone chat has
    // nothing running to gate, so the close skips the person's close gate.
    removeChat(row.subject.ref);
    void closeTab(args.to);
  }
  return stays;
}

const switchHooks: SwitchHooks = { begin: beginSwitch, settle: settleSwitch, revert: revertSwitch };
let switchCommand = defineSwitchCommand(switchHooks, SWITCH_LOAD_MS);

/** Rebuild the switch action with a shorter bound; `null` restores `SWITCH_LOAD_MS`. */
// deadset:ignore DS1102 -- test seam: the switch action's time bound
export function setSwitchBoundForTest(ms: number | null): void {
  switchCommand = defineSwitchCommand(switchHooks, ms ?? SWITCH_LOAD_MS);
}

// --- Mutations: every one is a dispatch ---

/** Paint one subject NOW from a command response, through the frame path's upsert, so the echo
 *  frame re-animates nothing. The response carries what the server COMMITTED, so an open resolves
 *  with its row present whether or not the frame arrives; tabs-sync holds the same subject so a
 *  racing re-list cannot unpaint it. `name` labels a subject whose ref was server-minted. */
export function adoptSubject(subject: TabSubject, name?: string): void {
  if (name !== undefined && name !== "") {
    nameOverrides.set(subjectKey(subject.kind, subject.ref), name);
  }
  upsertSubject(subject);
  emit();
}

/** What an open resolved to. `not-found` means the subject is GONE (a retention-off close deleted
 *  the chat), a different fact from a network that failed to answer. */
export type OpenTabOutcome = "opened" | "not-found" | "failed";

/** Hold `route` for the rows this open builds. */
function holdDoorRoute(key: string, route: SubTabRoute): DoorRoute {
  const door: DoorRoute = { route, reached: new Set() };
  doorRoutes.set(key, door);
  return door;
}

/** `openTab` for a row the strip holds: the door's name and route land on it, then it activates.
 *  The claim is what retires an earlier open still in flight: `activateTab` advances nothing for
 *  the row already active, so that open's reply would otherwise take the view. */
function openHeldRow(row: TabRow, args: OpenTabArgs): void {
  if (args.route !== undefined) {
    setTabRoute(row.subject.id, args.route);
  }
  const name = nameFor(row.subject, row.spec);
  if (row.name !== name) {
    row.name = name;
    emit();
  }
  if (args.activate !== false) {
    claimNavigation();
    void activateTab(row.subject.id);
  }
}

/** Open a tab for something that already exists, and activate it unless the user moved to another
 *  tab or asked for another navigation meanwhile. A subject the strip lacks adopts its row from
 *  the RESPONSE, so no frame round trip sits in the gesture's path. A held non-chat subject opens
 *  locally: the server would answer `created: false`, commit nothing and ignore `parent` and
 *  `owns`. A chat always POSTs: the server re-holds its record (404 when gone) and re-arms a closed
 *  Bot. Never rejects: a refused open leaves the strip as it was and has raised its toast, except
 *  a 404 under `quietNotFound`. A 404 answers `not-found`, any other failure `failed`. */
export async function openTab(args: OpenTabArgs): Promise<OpenTabOutcome> {
  const ref = args.ref ?? "";
  if (args.name !== undefined && args.name !== "") {
    // BEFORE the dispatch, so a frame that beats the response builds the row
    // with the right label rather than rendering the factory's placeholder for a
    // beat and then snapping.
    nameOverrides.set(subjectKey(args.kind, ref), args.name);
  }
  const held = args.kind === "chat" ? undefined : rowOfID(tabIdFor(args.kind, ref));
  if (held !== undefined) {
    openHeldRow(held, args);
    return "opened";
  }
  const doorKey = subjectKey(args.kind, ref);
  const door = args.route === undefined ? undefined : holdDoorRoute(doorKey, args.route);
  // Only this call's entry: a later door's route for the same row stays for that door's open.
  const ownsDoor = (): boolean => door !== undefined && doorRoutes.get(doorKey) === door;
  const dropDoorRoute = (): void => {
    if (ownsDoor()) {
      doorRoutes.delete(doorKey);
    }
  };
  const ticket = args.activate === false ? 0 : claimNavigation();
  const opID = newOpID();
  markLocalOp(opID);
  beginAdopt(opID);
  const quiet = args.quietNotFound === true;
  const outcome = await (quiet ? openTabQuietCommand : openTabCommand).dispatch({
    kind: args.kind,
    ref,
    parent: args.parent ?? "",
    owns: args.owns ?? true,
    opID,
  }).outcome;
  if (outcome.status !== "success" || outcome.value === null) {
    // The server answered an error (nothing committed) or the dispatch gave up.
    // Nothing was painted, so the failure transition just retires the op.
    opFailed(opID);
    dropDoorRoute();
    if (outcome.status !== "error") {
      return "failed";
    }
    if (outcome.error.status === 404) {
      return "not-found";
    }
    if (quiet) {
      const err = outcome.error;
      // `openTabQuietCommand` raises nothing, so this toast is the refusal's only report. Retry is
      // a plain open: a 404 then toasts, since the caller that wanted it quiet is not waiting.
      toastError(
        openTabRefusal(err),
        retryNetwork(err)
          ? {
              onClick: () => {
                void openTab({ ...args, quietNotFound: false });
              },
            }
          : undefined,
      );
    }
    return "failed";
  }
  const reply = outcome.value;
  adoptSubject(reply.subject);
  // A refused close's rollback puts the live row back with the route it had, building nothing.
  if (door !== undefined && ownsDoor() && !door.reached.has(reply.subject.id)) {
    setTabRoute(reply.subject.id, door.route);
  }
  dropDoorRoute();
  adoptCommitted(opID, reply.subject, reply.version, reply.created);
  if (args.activate !== false && navigationHeld(ticket)) {
    void activateTab(reply.subject.id);
  }
  return "opened";
}

// --- The optimistic close ---

/** Everything a close gesture must be able to undo, captured before the strip
 *  changes. The rows are the LIVE TabRow objects — spec, name and dot ride
 *  along — and the projection retains nothing else about a departed tab. */
interface CapturedClose {
  rows: TabRow[];
  /** The id of the row ahead of the parent at capture ("" = the head): a rollback puts the subtree
   *  back behind it, so a row restored or closed meanwhile does not shift it. */
  after: string;
  /** The parent's index at capture, the fallback when `after` has closed since. */
  at: number;
  overrides: Map<string, string>;
  /** The MRU entries the gesture's forgetRow dropped, each ANCHORED on the id ahead of it
   *  (`""` = the head) and ordered by original slot, so a removed anchor is back before its
   *  follower. Exact behind a SURVIVING anchor; a vanished one appends, understating recency. */
  history: { id: string; after: string }[];
  /** The active tab, when it was inside the subtree; "" otherwise. A rollback re-activates it only
   *  while the reader has not moved to another tab or opened one since the close: `navigation` is
   *  still held and no later close handed the view on (`handoff` is still `activeCloses`). */
  activeTabID: string;
  /** `navigationSeq` at the gesture, read without claiming. */
  navigation: number;
  /** `activeCloses` once this close of the active tab ran; 0 for a close of a background tab. */
  handoff: number;
  /** The store's active chat at gesture time, when it was a chat this close took out; ""
   *  otherwise. The draft owner of text typed with no chat active, and the sign that the rollback
   *  re-selects. */
  storeActive: string;
  /** The strip's scroll at the gesture, read before any write of the close. */
  stripScroll: StripScroll;
  /** `internal.stripGestures` at the gesture: a later value means the reader scrolled the strip. */
  stripGestures: number;
  /** Set when the server ANSWERED an error: closeTab's refusal arm raises the
   *  toast, so the rollback stays quiet. A verify-settled restore has no toast of
   *  its own and says "not confirmed" instead. */
  refused: boolean;
}

/** Raises a notice about a tab's subject: a chat id, `run:<id>`, or "" for none.
 *  `name` is the row's name at the gesture. The composition root wires the
 *  subject-aware door; that module reads this one, so it cannot be imported. */
type TabNotice = (subject: string, name: string, message: string, level: "info" | "error") => void;

const bareTabNotice: TabNotice = (_subject, _name, message, level) => {
  if (level === "error") {
    toastError(message);
  } else {
    info(message);
  }
};

let tabNotice = bareTabNotice;

export function registerTabNotice(fn: TabNotice): void {
  tabNotice = fn;
}

function noticeSubjectOf(row: TabRow): string {
  switch (row.subject.kind) {
    case "chat":
      return row.subject.ref;
    case "run":
      return `run:${row.subject.ref}`;
    default:
      return "";
  }
}

function notifyAboutRow(row: TabRow | undefined, message: string, level: "info" | "error"): void {
  if (row === undefined) {
    tabNotice("", "", message, level);
    return;
  }
  tabNotice(noticeSubjectOf(row), row.name, message, level);
}

/** A row's whole subtree in projection order, the walk expandOrder's take() runs. The server
 *  refuses a parent cycle (ErrCycle). */
function subtreeRows(row: TabRow): TabRow[] {
  const out: TabRow[] = [];
  const take = (r: TabRow): void => {
    out.push(r);
    for (const c of childrenOf(r.subject.id)) {
      take(c);
    }
  };
  take(row);
  return out;
}

/** The chats a History delete of `ref` also closes: every chat row under a tab showing `ref`,
 *  each once, with the name its row shows; `ref` itself is excluded. */
export function descendantChatsOf(ref: string): ClosingChat[] {
  const out = new Map<string, ClosingChat>();
  for (const row of state.tabs) {
    if (row.subject.kind !== "chat" || row.subject.ref !== ref) {
      continue;
    }
    for (const r of subtreeRows(row)) {
      if (r.subject.kind === "chat" && r.subject.ref !== ref && !out.has(r.subject.ref)) {
        out.set(r.subject.ref, { ref: r.subject.ref, name: r.name });
      }
    }
  }
  return [...out.values()];
}

/** Asks whether a person's close may go ahead; `name` and `ref` are the closed tab's, `chats`
 *  every chat row in its subtree, `stale` a refused close's sent and server impacts to ask again
 *  on. A plain `true` verdict lets the close run in the same task; `impact` is what the close
 *  sends (none: unchecked). INJECTED: the answer's sources import this module. */
type CloseGate = (
  name: string,
  ref: string,
  chats: readonly ClosingChat[],
  stale?: { readonly sent: CloseImpact; readonly server: CloseImpact },
) => { readonly verdict: true | Promise<boolean>; readonly impact?: CloseImpact };

const openGate: CloseGate = () => ({ verdict: true });

let closeGate = openGate;

export function registerCloseGate(fn: CloseGate): void {
  closeGate = fn;
}

function captureClose(row: TabRow): CapturedClose {
  const rows = subtreeRows(row);
  const ids = new Set(rows.map((r) => r.subject.id));
  const overrides = new Map<string, string>();
  for (const r of rows) {
    const key = subjectKey(r.subject.kind, r.subject.ref);
    const name = nameOverrides.get(key);
    if (name !== undefined) {
      overrides.set(key, name);
    }
  }
  // Walked in HISTORY order, not projection order: that is what makes the array
  // ascending by slot, so an ascending restore puts a removed anchor back first.
  const history: { id: string; after: string }[] = [];
  for (const [at, id] of activationHistory.entries()) {
    if (ids.has(id)) {
      history.push({ id, after: activationHistory[at - 1] ?? "" });
    }
  }
  const storeActive = getActiveId();
  const strip = $.tabSections;
  const at = state.tabs.findIndex((t) => t.subject.id === row.subject.id);
  return {
    rows,
    after: state.tabs[at - 1]?.subject.id ?? "",
    at,
    overrides,
    history,
    activeTabID: ids.has(state.active) ? state.active : "",
    navigation: navigationSeq,
    handoff: 0,
    storeActive: rows.some((r) => r.subject.kind === "chat" && r.subject.ref === storeActive)
      ? storeActive
      : "",
    stripScroll: { top: strip.scrollTop, left: strip.scrollLeft },
    stripGestures: internal.stripGestures,
    refused: false,
  };
}

/** The REVERSIBLE half of a close, applied at gesture time: the subtree leaves the projection,
 *  row-scoped forgets run, and the successor is selected; its view paints after the frame, so the
 *  painted chat stays the closed one until then. Nothing here destroys state a rollback cannot
 *  restore; that is confirmClose's and the server's. */
function applyGestureRemoval(c: CapturedClose): void {
  const ids = new Set(c.rows.map((r) => r.subject.id));
  state.tabs = state.tabs.filter((t) => !ids.has(t.subject.id));
  for (const r of c.rows) {
    forgetRow(r);
  }
  if (c.activeTabID !== "") {
    // scheduleEmpty defers itself while this remove is pending.
    activateSuccessor(true);
    // An emptying close shows no tab, so it is no move away from an earlier close's tab.
    c.handoff = state.active === "" ? activeCloses : ++activeCloses;
  }
  // The store row survives to onConfirm, and a reader acting for the user must never act for a
  // chat whose tab is gone: a non-chat tab was shown, or the strip emptied.
  if (c.storeActive !== "" && getActiveId() === c.storeActive) {
    reselectPaintedChat();
  }
  reselectAfterRemoval();
  emit();
  paintStripNow();
}

/** The deferred client-local teardown, run once per closed row when the close is CONFIRMED
 *  (tabs-sync's machine owns by what). An open row with the same (kind, ref) means the subject was
 *  reopened inside the window, so the subject-scoped teardown is SKIPPED. */
function confirmClose(c: CapturedClose): void {
  // Children BEFORE parents: c.rows is a pre-order walk, so the reverse never tears a child down
  // against a gone parent, matching the server's deepest-first removal list.
  for (const r of [...c.rows].reverse()) {
    if (tabIdFor(r.subject.kind, r.subject.ref) !== "") {
      continue;
    }
    tearDown(r);
  }
  settleCloseView("");
}

/** The last step of every close outcome: show `pick` (the navigation-ticket rule's choice, ""
 *  for none) when it is open, else keep a bound active tab, else bind one, so a strip with rows
 *  always shows one and Send acts for it. Answers whether it started an activation. */
function settleCloseView(pick: string): boolean {
  const bound = state.active !== "" && currentActivation?.id === state.active;
  let target = pick !== "" && hasRow(pick) ? pick : "";
  if (target === "" && !bound) {
    const recent = hasRow(state.active) ? state.active : mostRecentOpenTab();
    target = recent !== "" ? recent : (state.tabs[0]?.subject.id ?? "");
  }
  if (target === "" || (target === state.active && bound)) {
    return false;
  }
  // reset's boot branch points `state.active` at a row with no activation, which the
  // already-active guard would swallow.
  if (target === state.active) {
    state.active = "";
  }
  beginActivation(target, { quiet: true, now: true });
  return true;
}

/** Restore a captured subtree: the definitive-failure rollback and the verify-settled restore. A
 *  row reopened under a NEW id keeps the reopened row; a restored `pinned` may lag one frame. */
function rollbackClose(c: CapturedClose): void {
  for (const [key, name] of c.overrides) {
    nameOverrides.set(key, name);
  }
  const restorable = c.rows.filter(
    (r) => !hasRow(r.subject.id) && tabIdFor(r.subject.kind, r.subject.ref) === "",
  );
  if (restorable.length > 0) {
    state.tabs.splice(restoreIndex(c), 0, ...restorable);
    internal.everOpened = true;
    applySectionOrder();
  }
  // `hasRow`, not the rows THIS call spliced: the verify-settled path's reset already
  // rebuilt the row, and it IS the no-closed-id invariant: a reopen under a new id is rowless.
  for (const { id, after } of c.history) {
    if (!hasRow(id) || activationHistory.includes(id)) {
      continue;
    }
    restoreActivation(id, after);
  }
  // What the reader typed or staged on the emptied strip lives only in the box: it joins the
  // restored chat's draft BEFORE the re-activation's restore writes that draft over the box.
  const restoredChat =
    c.rows.find((r) => r.subject.id === c.activeTabID && r.subject.kind === "chat")?.subject.ref ??
    c.storeActive;
  adoptUnownedComposer(restoredChat);
  // Also when the verify re-list already put the rows back: its render did not restore the scroll.
  if (internal.stripGestures === c.stripGestures && c.rows.some((r) => hasRow(r.subject.id))) {
    internal.stripRestore = c.stripScroll;
  }
  emit();
  const stillThere =
    c.activeTabID !== "" && navigationHeld(c.navigation) && c.handoff === activeCloses;
  if (
    !settleCloseView(stillThere ? c.activeTabID : "") &&
    c.storeActive !== "" &&
    getActiveTabKind() !== "chat"
  ) {
    reselectPaintedChat();
  }
  if (!c.refused) {
    notifyAboutRow(c.rows[0], "Close not confirmed, so the tab was restored.", "info");
  }
}

/** Where a rollback splices its subtree back: behind its captured anchor while that row is open. */
function restoreIndex(c: CapturedClose): number {
  if (c.after === "") {
    return 0;
  }
  const anchor = state.tabs.findIndex((t) => t.subject.id === c.after);
  return anchor >= 0 ? anchor + 1 : Math.min(Math.max(c.at, 0), state.tabs.length);
}

const CLOSE_PUT_BACK = "Could not close that tab, so it was put back.";

/** Close a tab and its descendants as ONE server-side mutation, applied optimistically: reversible
 *  effects at the gesture, teardown on confirmation. A committed response feeds the pending-op
 *  machine, a DEFINITIVE error rolls back, a TIMEOUT moves to `verifying` with the removal applied.
 *  Closing an id that is not open is not an error: two devices can close one tab. */
export async function closeTab(id: string, impact?: CloseImpact): Promise<void> {
  const row = rowOfID(id);
  const opID = newOpID();
  markLocalOp(opID);
  if (row === undefined) {
    // Not in this projection: no pending op, just the dispatch. An unknown id is SUCCESS server-side,
    // so a refusal here is a real one.
    const lone = await closeTabCommand.dispatch({
      id,
      opID,
      ...(impact === undefined ? {} : { impact }),
    }).outcome;
    if (lone.status === "error" && serverRefused(lone.error)) {
      notifyAboutRow(undefined, "Could not close that tab", "error");
    }
    return;
  }
  const captured = captureClose(row);
  beginRemove(opID, {
    id,
    captured: captured.rows.map((r) => r.subject),
    onConfirm: () => {
      confirmClose(captured);
    },
    rollback: () => {
      rollbackClose(captured);
    },
  });
  applyGestureRemoval(captured);
  const outcome = await closeTabCommand.dispatch({
    id,
    opID,
    ...(impact === undefined ? {} : { impact }),
  }).outcome;
  if (outcome.status === "success" && outcome.value !== null) {
    removeCommitted(opID, outcome.value.closed, outcome.value.version);
    return;
  }
  if (outcome.status === "error" && outcome.error.code === CLOSE_IMPACT_CHANGED) {
    // Another device changed what the close stops while the dialog was open: nothing committed,
    // so the tab comes back with no toast and the person answers again.
    captured.refused = true;
    const server = serverImpactOf(outcome.error);
    if (opFailed(opID)) {
      if (impact === undefined || server === undefined) {
        notifyAboutRow(captured.rows[0], CLOSE_PUT_BACK, "error");
      } else {
        requestCloseTab(id, () => undefined, { sent: impact, server });
      }
    }
    return;
  }
  if (outcome.status === "error" && serverRefused(outcome.error)) {
    // The server refused: the restore is honest only while the op is pending, because a frame naming it
    // proves the close committed. The toast is this branch's: the action itself stays quiet.
    captured.refused = true;
    if (opFailed(opID)) {
      notifyAboutRow(captured.rows[0], CLOSE_PUT_BACK, "error");
    }
    return;
  }
  // No verdict: the transport's deadline elapsed, the request was lost, the dispatch was aborted or a retry found
  // the first attempt still running. The machine verifies rather than guessing in either direction.
  opTimedOut(opID);
}

/** Whether an error is the server refusing the close. The transport's timeout, network and cancelled outcomes carry
 *  status 0, and a close they cut off may have committed. Read after the `close_impact_changed` arm, the one 409 close_tab
 *  answers itself; any other 409 is the idempotency layer's "request already in progress" for a retry whose first
 *  attempt is still running, so the close verifies. */
function serverRefused(error: { readonly status?: number }): boolean {
  const status = error.status ?? 0;
  return status > 0 && status !== 409;
}

/** A person's close (the ×, middle-click, Delete): the gate, then `beforeClose` and `closeTab`
 *  only if it lets the close go ahead. Remote closes and the singleton toggles call `closeTab`. */
function requestCloseTab(
  id: string,
  beforeClose: () => void = () => undefined,
  stale?: { readonly sent: CloseImpact; readonly server: CloseImpact },
): void {
  const row = rowOfID(id);
  if (row === undefined) {
    if (stale === undefined) {
      beforeClose();
      void closeTab(id);
    }
    return;
  }
  const chats = subtreeRows(row)
    .filter((r) => r.subject.kind === "chat")
    .map((r) => ({ ref: r.subject.ref, name: r.name }));
  const asked =
    chats.length === 0 && stale === undefined
      ? { verdict: true as const, impact: { chats: [] } }
      : closeGate(row.name, row.subject.kind === "chat" ? row.subject.ref : "", chats, stale);
  const proceed = (): void => {
    beforeClose();
    void closeTab(id, asked.impact);
  };
  if (asked.verdict === true) {
    proceed();
    return;
  }
  void asked.verdict.then((ok) => {
    if (ok) {
      proceed();
    }
  });
}

/** Pin or unpin a top-level tab.
 *
 *  Refused locally for a SUB-TAB before it costs a round trip: its position is
 *  its parent's, exactly as with drag. */
export async function setTabPinned(id: string, pinned: boolean): Promise<void> {
  const row = rowOfID(id);
  if (row === undefined) {
    return;
  }
  if (row.subject.parent !== "" || row.subject.pinned === pinned) {
    return;
  }
  const opID = newOpID();
  markLocalOp(opID);
  await pinTabCommand.dispatch({ id, pinned, opID });
}

/** Hang an open tab under an open chat tab: the one mutation that reassigns `parent`. Resolves true
 *  when the tab now sits under `parent`. The returned subject is adopted as an open's is; on an
 *  unchanged parent no frame comes. */
export async function setTabParent(id: string, parent: string): Promise<boolean> {
  const row = rowOfID(id);
  if (row === undefined || parent === "") {
    return false;
  }
  if (row.subject.parent === parent) {
    return true;
  }
  const opID = newOpID();
  markLocalOp(opID);
  const outcome = await reparentTabCommand.dispatch({ id, parent, opID }).outcome;
  if (outcome.status !== "success") {
    return false;
  }
  upsertSubject(outcome.value);
  emit();
  return true;
}

const idOfRow = (t: TabRow): string => t.subject.id;

/** The whole expanded order with `key`'s group heads in `order`'s order (a head it does not name
 *  keeps its place, after those it does) and every other section's as it is, partitioned by
 *  section: what every device will render. */
function landingOrder(key: SectionKey, order: readonly string[]): string[] {
  const heads = groupHeads();
  const headsOf = (k: SectionKey): string[] => heads.filter((h) => sectionOf(h) === k).map(idOfRow);
  const inSection = headsOf(key);
  const named = new Set(inSection);
  const dropped = [...new Set(order.filter((id) => named.has(id)))];
  for (const id of inSection) {
    if (!dropped.includes(id)) {
      dropped.push(id);
    }
  }
  return expandOrder(SECTION_ORDER.flatMap((k) => (k === key ? dropped : headsOf(k))));
}

/** `key`'s group heads in strip order: a drop's "position N" counts inside its own list. */
function sectionHeads(key: SectionKey): string[] {
  return groupHeads()
    .filter((h) => sectionOf(h) === key)
    .map(idOfRow);
}

/** Show `next` before the server answers, as a pending reorder whose refusal runs `undo` and puts
 *  the order back. Answers the op id the command carries. */
function showOrder(next: readonly string[], undo: () => void = () => undefined): string {
  const storedBefore = [...state.tabs]
    .sort(
      (a, b) =>
        (storedRank.get(a.subject.id) ?? Number.MAX_SAFE_INTEGER) -
        (storedRank.get(b.subject.id) ?? Number.MAX_SAFE_INTEGER),
    )
    .map(idOfRow);
  const opID = newOpID();
  markLocalOp(opID);
  beginReorder(opID, {
    order: next,
    // The captured order with any NEWER pending reorder re-applied on top, so
    // rolling back an older drop never undoes a newer one.
    rollback: () => {
      undo();
      state.tabs = permute(state.tabs, idOfRow, overlayOrder(storedBefore));
      noteStoredOrder(state.tabs.map(idOfRow));
      applySectionOrder();
      emit();
    },
  });
  state.tabs = permute(state.tabs, idOfRow, next);
  noteStoredOrder(next);
  emit();
  return opID;
}

/** Commit one section's dropped top-level order (`landingOrder`). A 409 rolls back and re-lists,
 *  never re-sends: the set moved under the gesture. Answers the dropped section's group heads in
 *  their new order, or null when nothing moved. */
function publishReorder(order: readonly string[]): readonly string[] | null {
  const first = rowOfID(order[0] ?? "");
  if (first === undefined) {
    return null;
  }
  const key = sectionOf(first);
  const prior = state.tabs.map(idOfRow);
  const next = permute(state.tabs, idOfRow, landingOrder(key, order)).map(idOfRow);
  if (next.length === prior.length && next.every((id, i) => id === prior[i])) {
    return null;
  }
  const opID = showOrder(next);
  void (async () => {
    const outcome = await reorderTabsCommand.dispatch({ order: next, opID });
    if (outcome === REORDER_STALE) {
      opFailed(opID);
      await listTabs();
    } else if (outcome === null) {
      opFailed(opID);
    } else {
      reorderCommitted(opID, outcome.version);
    }
  })();
  return sectionHeads(key);
}

/** Commit a drop of top-level tab `id` into the other tab section's list `into`, landing in
 *  `order` there: ONE `pin_tab` carrying the pin and the whole order, shown before the answer. A
 *  refusal puts the tab back with the pin error, and a 409 (the set moved) re-lists. A Bot's tab
 *  and a sub-tab never move. Answers `into`'s group heads in their new order, or null. */
function publishMove(
  id: string,
  into: HTMLElement,
  order: readonly string[],
): readonly string[] | null {
  const row = rowOfID(id);
  const pinned = into === $.pinnedList ? true : into === $.tabList ? false : null;
  if (
    row === undefined ||
    pinned === null ||
    row.subject.parent !== "" ||
    row.subject.bot === true ||
    row.subject.pinned === pinned
  ) {
    return null;
  }
  row.subject = { ...row.subject, pinned };
  const key = sectionOf(row);
  const next = landingOrder(key, order);
  const opID = showOrder(next, () => {
    const now = rowOfID(id);
    if (now !== undefined) {
      now.subject = { ...now.subject, pinned: !pinned };
    }
  });
  void (async () => {
    const outcome = await pinTabCommand.dispatch({ id, pinned, order: next, opID }).outcome;
    if (outcome.status === "success") {
      reorderCommitted(opID, outcome.value.version);
      return;
    }
    opFailed(opID);
    if (outcome.status === "error" && outcome.error.status === 409) {
      await listTabs();
    }
  })();
  return sectionHeads(key);
}

/** Every group's head, in strip order. */
function groupHeads(): TabRow[] {
  return tabGroups().flatMap((g) => (g[0] === undefined ? [] : [g[0]]));
}

setReorderCallback(publishReorder);
setMoveCallback(publishMove);
setCloseCallback(requestCloseTab);
setReprojectCallback(renderDOM);

/** Where the menu's Move up / Move down would take a tab: its group swapped with the
 *  adjacent group in the SAME section. Null for a sub-tab (its position is its
 *  parent's), at either end, and at a section's edge. */
function moveTarget(
  id: string,
  delta: -1 | 1,
): { groups: TabRow[][]; at: number; to: number } | null {
  const groups = tabGroups();
  const at = groups.findIndex((g) => g[0]?.subject.id === id);
  const head = groups[at]?.[0];
  const neighbour = groups[at + delta]?.[0];
  if (head === undefined || neighbour === undefined) {
    return null;
  }
  if (sectionOf(neighbour) !== sectionOf(head)) {
    return null;
  }
  return { groups, at, to: at + delta };
}

function canMoveTab(id: string, delta: -1 | 1): boolean {
  return moveTarget(id, delta) !== null;
}

/** Move a tab and its whole subtree one group up or down, committing through the
 *  same path a drop takes. */
function moveTab(id: string, delta: -1 | 1): void {
  const move = moveTarget(id, delta);
  if (move === null) {
    return;
  }
  const groups = [...move.groups];
  // eslint-disable-next-line @typescript-eslint/no-non-null-assertion -- both indices checked by moveTarget
  [groups[move.at], groups[move.to]] = [groups[move.to]!, groups[move.at]!];
  const key = groups[move.at]?.[0];
  const applied = publishReorder(
    groups.flatMap((g) =>
      g[0] !== undefined && key !== undefined && sectionOf(g[0]) === sectionOf(key)
        ? [idOfRow(g[0])]
        : [],
    ),
  );
  const at = applied?.indexOf(id) ?? -1;
  const row = rowOfID(id);
  if (row !== undefined && at >= 0) {
    announce(`Moved ${row.name} to position ${String(at + 1)}`);
  }
}

// --- Local writers ---

/** Override a tab's label. Recorded against the SUBJECT as well as the row, so a re-list (which
 *  rebuilds rows from the factory's derived default) keeps it. */
export function renameTab(id: string, name: string): void {
  const row = rowOfID(id);
  if (row === undefined || row.name === name) {
    return;
  }
  nameOverrides.set(subjectKey(row.subject.kind, row.subject.ref), name);
  row.name = name;
  emit();
}

/** What a kind's OUTCOME states are about. The dot is `aria-hidden`, so the phrase is a
 *  screen-reader user's only channel, and three producers write outcomes about three subjects.
 *  The last six kinds have no producer; their odd nouns are a signal to whoever adds one. */
const DOT_SUBJECT: Readonly<Record<TabKind, string>> = {
  chat: "turn",
  run: "workflow run",
  subagent: "subagent",
  editor: "file",
  settings: "settings",
  git: "git",
  files: "file browser",
  docs: "docs",
  spec: "spec",
  web: "preview",
};

/** The five states that say nothing about a subject, so one wording serves every
 *  kind. Keyed by the states that are NOT subject-bearing, so a new TabDotStatus
 *  member has to be classified here or in `dotPhrase` rather than shipping
 *  unnamed. */
const NEUTRAL_PHRASE: Readonly<Record<Exclude<TabDotStatus, "done" | "failed">, string>> = {
  idle: "idle",
  working: "working",
  background: "Background job running",
  waiting: "waiting for you",
  input: "needs a decision",
  dirty: "unsaved changes",
};

/** The ONE resolver, so the tooltip and the announced word cannot drift per kind. A phrase claims
 *  only what its producer supports (`store.ts` `outcomeLatch`). `since` reaches only the two
 *  OUTCOMES: the other states describe NOW. */
export function dotPhrase(kind: TabKind, status: TabDotStatus, since?: number): string {
  if (status === "done") {
    return withAge(`${DOT_SUBJECT[kind]} finished`, since);
  }
  if (status === "failed") {
    return withAge(`${DOT_SUBJECT[kind]} failed`, since);
  }
  return NEUTRAL_PHRASE[status];
}

/** It does NOT tick: a 1s interval over a sidebar of finished chats is a wakeup cost, and both
 *  surfaces this feeds are read on demand. */
function withAge(phrase: string, since?: number): string {
  return since === undefined ? phrase : `${phrase} · ${relativeTime(since)}`;
}

const CLS_DOT = "tab-status-dot";
const CLS_DOT_SR = "tab-status-sr";

/** A chat row's leading activity dot, decorative: its words ride a separate `.tab-status-sr`.
 *  `paintDot` writes an open tab's state; a closed chat's row (history-section.ts) passes
 *  `closed`, the empty ring, which never changes since reopening the chat removes that row. */
export function statusDotEl(status: "closed" | "" = ""): HTMLElement {
  const dot = el("span", { className: CLS_DOT, "aria-hidden": "true" });
  if (status !== "") {
    dot.dataset["status"] = status;
  }
  return dot;
}
const CLS_RUN_DOT = "tab-run-dot";
const CLS_RUN_DOT_SR = "tab-run-sr";

function elementOf(id: string): HTMLElement | null {
  return queryEl<HTMLElement>(`[data-tab-id="${CSS.escape(id)}"]`);
}

/** Paint one row's hover tooltip: its full title. Guarded because renderDOM calls
 *  this per row per emit; an empty name REMOVES the attribute rather than leaving
 *  `[data-tooltip]` with nothing behind it. */
function paintTooltip(node: HTMLElement, name: string): void {
  if (name === "") {
    node.removeAttribute("data-tooltip");
    return;
  }
  if (node.dataset["tooltip"] !== name) {
    node.dataset["tooltip"] = name;
  }
}

const CLS_META = "tab-meta";

/** The heading's kind for a Bot's chat, whose subtitle is "Bot". */
const BOT_KIND = "bot";

function isBotRow(row: TabRow): boolean {
  return row.subject.kind === "chat" && row.subject.bot === true;
}

/** The state a row's dot paints. `idle` is a chat's floor, not a state a Bot shows: its glyph
 *  holds the slot until a turn gives the dot one. The row keeps `idle` for the folded header. */
function shownStatus(row: TabRow, status: TabDotStatus | ""): TabDotStatus | "" {
  return status === "idle" && isBotRow(row) ? "" : status;
}

let closeDescSeq = 0;

function paintClose(node: HTMLElement, row: TabRow): void {
  const close = node.querySelector<HTMLElement>(".tab-close");
  if (close === null) {
    return;
  }
  const s = row.subject.kind === "chat" ? get(row.subject.ref) : undefined;
  const words = closeWords(
    { kind: row.subject.kind, bot: isBotRow(row), owns: row.spec.owns },
    isRetentionEnabled(),
    s !== undefined && turnLive(s),
  );
  setAttr(close, "data-tooltip", words.text);
  setAttr(close, "data-outcome", words.deletes ? "delete" : null);
  setText(close.querySelector(".sr-only"), words.text.replaceAll("\n", " "));
}

/** Repaint every drawn row's ×, as a retention change asks. */
function paintCloses(): void {
  for (const row of state.tabs) {
    const node = elementOf(row.subject.id);
    if (node !== null) {
      paintClose(node, row);
    }
  }
}

/** Paint a row's tooltip, and a Bot row's meta beside it: both read its header, whether its turn
 *  is live and the clock, so every writer of one paints the other. */
function paintRowLabel(node: HTMLElement, row: TabRow): void {
  paintClose(node, row);
  if (!isBotRow(row)) {
    paintTooltip(node, row.name);
    return;
  }
  const s = get(row.subject.ref);
  paintBotRow(node, row, s?.bot, s !== undefined && botTurnLive(s));
}

function paintBotRow(
  node: HTMLElement,
  row: TabRow,
  bot: BotSummary | undefined,
  working: boolean,
): void {
  const now = Date.now();
  const view = bot === undefined ? { text: "", warn: false } : botRowMeta(bot, working, now);
  const meta = node.querySelector<HTMLElement>(`.${CLS_META}`);
  if (meta !== null) {
    setText(meta, view.text);
    meta.hidden = view.text === "";
    meta.classList.toggle("is-warn", view.warn);
  }
  paintTooltip(node, bot === undefined ? row.name : botRowTooltip(row.name, bot, working, now));
}

/** Repaint every drawn Bot row from the store's headers, as the minute tick asks. */
function paintBotRows(): void {
  for (const row of state.tabs) {
    const node = isBotRow(row) ? elementOf(row.subject.id) : null;
    if (node !== null) {
      paintRowLabel(node, row);
    }
  }
}

let releaseBotTick: (() => void) | null = null;

/** Hold the minute tick while a Bot row is open, and repaint the Bot rows when a Bot's session
 *  (its header), what is said of its turn (`store.ts` `botTurnLive`), its transcript version (which every entry moves, a turn
 *  opening, closing or repaired in place among them) or the Clock choice moves. */
function watchBotRows(s: State): void {
  watchClock();
  let open = false;
  for (const row of s.tabs) {
    if (isBotRow(row)) {
      open = true;
      const session = watchSession(row.subject.ref);
      // Opening or closing a turn changes the turn map in place and bumps only this version.
      touch(messagesVersionOf(row.subject.ref));
      if (session !== undefined) {
        botTurnLive(session);
      }
    }
  }
  paintBotRows();
  if (open && releaseBotTick === null) {
    releaseBotTick = holdMinuteTick(paintBotRows);
  } else if (!open && releaseBotTick !== null) {
    releaseBotTick();
    releaseBotTick = null;
  }
}

/** Paint one tab's dot: the CSS attribute, the tooltip and the screen-reader word. The word is a
 *  SEPARATE element after `.tab-name`: the accessible name follows DOM order, so inside the leading
 *  dot it would announce before the title. An empty status removes the attribute, so
 *  `[data-status]` alone is the reveal condition. */
function paintDot(
  node: HTMLElement,
  kind: TabKind,
  status: TabDotStatus | "",
  since?: number,
): void {
  const dot = node.querySelector<HTMLElement>(`.${CLS_DOT}`);
  const sr = node.querySelector<HTMLElement>(`.${CLS_DOT_SR}`);
  if (dot === null || sr === null) {
    return;
  }
  if (status === "") {
    dot.removeAttribute("data-status");
    dot.removeAttribute("data-tooltip");
    sr.textContent = "";
    return;
  }
  const phrase = dotPhrase(kind, status, since);
  dot.dataset["status"] = status;
  dot.dataset["tooltip"] = phrase;
  sr.textContent = `, ${phrase}`;
}

/** Set a chat tab's activity dot, and optionally when its state became true; `tabStatusFor`
 *  (store.ts) owns the precedence. Recorded on the ROW first, so a rebuilt row starts from the real
 *  state. Deliberately no `emit()`: a dot is not structural and must not queue a re-render. */
export function setTabStatus(id: string, status: TabDotStatus | "", since?: number): void {
  // A row that left the projection returns early even while its element plays its exit: there is no
  // honest kind to phrase it with.
  const row = rowOfID(id);
  if (row === undefined) {
    return;
  }
  recordDotStatus(row, status, since);
  const node = elementOf(id);
  if (node === null) {
    return;
  }
  // From the ROW rather than the argument, so a since-less repaint of an unchanged
  // state keeps the age the row still holds instead of blanking the tooltip.
  paintDot(node, row.subject.kind, shownStatus(row, status), row.dotSince);
  // A turn opening or closing reaches the row here: chat.ts's row effect reads its liveness.
  paintClose(node, row);
  // A folded header speaks for its hidden rows' dots, and a dot change queues no render. A dot moves
  // no row's fold or Tab stop, so only the row's section header repaints.
  const s = sectionLists().find((x) => x.list === node.parentElement);
  if (s !== undefined) {
    paintSectionCount(s, liveRows(s.list), isSectionFolded(s));
  }
}

/** The workflow mark's phrase and tooltip, one string as `dotPhrase` is for the dot. Nouns from
 *  `DOT_SUBJECT`, state words from `NEUTRAL_PHRASE`; the COUNT is why it is not `dotPhrase`: N runs
 *  fold onto one mark. */
function runDotPhrase(status: TabRunDotStatus, tally: TabRunTally): string {
  const noun = tally.total === 1 ? DOT_SUBJECT.run : `${DOT_SUBJECT.run}s`;
  const word = NEUTRAL_PHRASE[status];
  // A single run needs no second number: "1 workflow run, 1 working" states the
  // same fact twice.
  return tally.total <= 1
    ? `${tally.total} ${noun}, ${word}`
    : `${tally.total} ${noun}, ${tally[status]} ${word}`;
}

/** Paint one chat row's workflow mark: the CSS attribute, tooltip and phrase, as `paintDot` does.
 *  The phrase span sits after the dot's own so both read out behind the title. An empty status
 *  REMOVES the attribute, and the mark then takes no space. A no-op on non-chat rows. */
function paintRunDot(node: HTMLElement, status: TabRunDotStatus | "", tally: TabRunTally): void {
  const mark = node.querySelector<HTMLElement>(`.${CLS_RUN_DOT}`);
  const sr = node.querySelector<HTMLElement>(`.${CLS_RUN_DOT_SR}`);
  if (mark === null || sr === null) {
    return;
  }
  const phrase = status === "" ? null : runDotPhrase(status, tally);
  setAttr(mark, "data-status", status === "" ? null : status);
  setAttr(mark, "data-tooltip", phrase);
  setText(sr, phrase === null ? "" : `, ${phrase}`);
}

/** Set a chat tab's WORKFLOW mark; `chat-run-dots.ts` derives the fold. `tally` rides beside
 *  `status` because the status is what the mark PAINTS and the tally what its phrase SAYS.
 *
 *  Recorded on the ROW first, as `setTabStatus` does. No `emit()`, and no `dotVersion` bump: the
 *  attention fold reads `setTabStatus`'s dot, and whether it should read this chat-row mark is an
 *  open product decision. */
export function setTabRunStatus(
  id: string,
  status: TabRunDotStatus | "",
  tally: TabRunTally,
): void {
  const row = rowOfID(id);
  if (row === undefined) {
    return;
  }
  if (status === "") {
    delete row.runDot;
  } else {
    row.runDot = { status, tally };
  }
  const node = elementOf(id);
  if (node === null) {
    return;
  }
  paintRunDot(node, status, tally);
}

/** Mark an editor tab as having unsaved changes. Reuses .tab-status-dot on the ONE attribute
 *  setTabStatus writes, so the two are mutually exclusive by construction. */
export function setTabDirty(id: string, dirty: boolean): void {
  setTabStatus(id, dirty ? "dirty" : "");
}

/** "" means no state, which is an ABSENT field rather than an empty string, so `createTabEl` can
 *  tell "nothing was ever painted" from "painted, then cleared" with one `?? default`. */
function recordDotStatus(row: TabRow, status: TabDotStatus | "", since?: number): void {
  const before = row.dotStatus;
  if (status === "") {
    delete row.dotStatus;
  } else {
    row.dotStatus = status;
  }
  // The age belongs to the STATE, so a new state drops the previous one's. A
  // since-less repaint of the SAME state keeps it: `turn-teardown.ts` repaints `done`
  // with no `since` and the chat row effect resupplies it a microtask later.
  if (status !== before) {
    delete row.dotSince;
  }
  if (since !== undefined) {
    row.dotSince = since;
  }
  // Only a CHANGED dot moves the attention surfaces, so the store effect's sweep over every open chat
  // wakes the fold once. The PAINT is unguarded: a rebuilt row still needs the unchanged state.
  if (before !== row.dotStatus) {
    dotVersion.value = dotVersion.peek() + 1;
  }
}

// --- Lookups ---

/** Whether a tab is open for this subject. Keyed by `(kind, ref)`: ids are opaque and
 *  server-minted. A singleton's ref is empty. */
export function hasTab(kind: TabKind, ref = ""): boolean {
  return tabIdFor(kind, ref) !== "";
}

/** The open tab's id for this subject, or "" when none is open: the one lookup from a chat id,
 *  path or run id to an id-keyed writer. */
export function tabIdFor(kind: TabKind, ref = ""): string {
  return state.tabs.find((t) => t.subject.kind === kind && t.subject.ref === ref)?.subject.id ?? "";
}

/** The open tab's id for the subject a route names, or "": what makes BACK redirect rather than
 *  re-open a tab the reader closed. Files routes resolve through `filesTabForRoute`. */
export function tabIdForRoute(route: Route): string {
  if (route.kind === "files") {
    return filesTabForRoute(route.path).id;
  }
  if (route.kind === "history") {
    return "";
  }
  const { kind, ref } = subjectForRoute(route);
  return tabIdFor(kind, ref);
}

/** The tab on screen, or "" while none is, History included. */
export function getActiveTabId(): string {
  return selectedTabId();
}

/** Route of what is on screen: History's, the active tab's, or null when neither shows. */
export function getActiveTabRoute(): Route | null {
  const pane = historyPane.peek();
  if (pane !== null) {
    return { kind: "history", tab: pane };
  }
  return rowOfID(state.active)?.spec.route ?? null;
}

/** The sub-tab the open row of a sub-tab singleton names, or null when no such row is open: the one
 *  record of what that page shows. Reactive: a row's arrival or departure and every route write. */
export function subTabOf(kind: "settings"): SettingsTab | null;
export function subTabOf(kind: "git"): GitTab | null;
export function subTabOf(kind: "docs"): DocsTab | null;
export function subTabOf(kind: SubTabKind): SettingsTab | GitTab | DocsTab | null {
  // eslint-disable-next-line @typescript-eslint/no-unused-expressions
  stateVersion.value;
  // eslint-disable-next-line @typescript-eslint/no-unused-expressions
  routeVersion.value;
  const route = rowOfID(tabIdFor(kind))?.spec.route;
  switch (route?.kind) {
    case "settings":
    case "git":
    case "docs":
      return route.tab;
    default:
      return null;
  }
}

/** Kind of the active tab, or null. A key binding scoped BY VIEW reads this; the SUBJECT's kind,
 *  not the route's (an editor tab's route kind is "file"). */
export function getActiveTabKind(): TabKind | null {
  // Subscribe: the toolbar's find affordance derives from the tab SET inside an effect.
  // eslint-disable-next-line @typescript-eslint/no-unused-expressions
  stateVersion.value;
  return historyPane.value === null ? (rowOfID(state.active)?.subject.kind ?? null) : null;
}

/** The ACTIVE tab's chat ref, or "". The projection's answer to create-vs-send: the store keeps a
 *  closed chat's row until confirmation, so this reads what the strip shows. */
export function activeChatRef(): string {
  const row = rowOfID(selectedTabId());
  return row?.subject.kind === "chat" ? row.subject.ref : "";
}

/** The chat ref of the tab `tabID` hangs under, or "". The only client answer after a reload: a
 *  FINISHED run has no lease, so `runChatID` answers "", while `TabSubject.Parent` is persisted and
 *  was settled at open (`Membership.runTabParent`). It changes only through
 *  `setTabParent`, which adopts the new subject, so the answer tracks it. */
export function parentChatRef(tabID: string): string {
  const parentID = rowOfID(tabID)?.subject.parent ?? "";
  if (parentID === "") {
    return "";
  }
  const parent = rowOfID(parentID);
  return parent?.subject.kind === "chat" ? parent.subject.ref : "";
}

/** The chat refs with an open tab, deduplicated (an owning and a view tab can project one chat),
 *  as a TRACKED read: re-runs on projection mutations, never on dot writes. Consumers resolve with
 *  `tabIdFor`, so a duplicated ref paints its first tab. */
export function openChatRefs(): string[] {
  // eslint-disable-next-line @typescript-eslint/no-unused-expressions
  stateVersion.value;
  const refs: string[] = [];
  for (const t of state.tabs) {
    if (t.subject.kind === "chat" && !refs.includes(t.subject.ref)) {
      refs.push(t.subject.ref);
    }
  }
  return refs;
}

/** The subagent tabs' refs, as a TRACKED read for `subagent-dots.ts`: a delegate's row can arrive
 *  long after its invocation is resident. Refs carry `<chatID>/<subtaskID>`; an id says nothing.
 *  No dedupe: a subagent tab is always a view of exactly one `(kind, ref)`. */
export function openSubagentRefs(): string[] {
  // eslint-disable-next-line @typescript-eslint/no-unused-expressions
  stateVersion.value;
  return state.tabs.filter((t) => t.subject.kind === "subagent").map((t) => t.subject.ref);
}

/** The run tabs' refs, as a TRACKED read: an effect calling this re-runs when a run
 *  tab lands or leaves. EVERY run tab, sub-tab and top-level alike. REFS, because a
 *  ref is the workflow id the run store is keyed by; `tabIdFor` recovers the id. */
export function openRunRefs(): string[] {
  // eslint-disable-next-line @typescript-eslint/no-unused-expressions
  stateVersion.value;
  return state.tabs.filter((t) => t.subject.kind === "run").map((t) => t.subject.ref);
}

/** The spec tabs' refs, as a TRACKED read like `openRunRefs`. A ref is the
 *  workspace-relative spec directory the page fetches by and the `spec_changed`
 *  frame names. */
export function openSpecRefs(): string[] {
  // eslint-disable-next-line @typescript-eslint/no-unused-expressions
  stateVersion.value;
  return state.tabs.filter((t) => t.subject.kind === "spec").map((t) => t.subject.ref);
}

/** The open SUBJECTS in projection order, for `boot-snapshot.ts`. Server-minted, so a restored one
 *  resolves against the server's collection; spec and dot are rebuilt from it. */
export function openTabSubjects(): TabSubject[] {
  return state.tabs.map((t) => t.subject);
}

/** Paint a PROVISIONAL tab set, `boot-snapshot.ts`'s paint-time hint. Runs the same reset an
 *  authoritative snapshot does but advances NO version, so the boot's `listTabs()` answer is
 *  adopted over it and every row it does not name is torn down. */
export function paintProvisionalTabs(subjects: readonly TabSubject[]): void {
  reset(subjects, recentList.peek());
}

/** The cue-bearing tabs and their dot states, for attention.ts's out-of-page fold. A pure
 *  projection read: unbuilt rows still count.
 *
 *  Only `chat` and `run` bear a cue; every `runStatusFor` value is a `CueStatus` member or one
 *  `isCueStatus` rejects. `owns` excludes chat VIEW tabs (one chat counted twice) and is scoped to
 *  chats because tab-materialize.ts hard-codes `owns: false` for run and subagent. Subagent asks are
 *  filed under the launching chat. The id is the TAB id, that module's one key vocabulary; `seen` is
 *  the server's acknowledgement on the subject, 0 for none. */
export function cueCandidates(): {
  id: string;
  kind: "chat" | "run";
  ref: string;
  status: string;
  seen: number;
}[] {
  const out: { id: string; kind: "chat" | "run"; ref: string; status: string; seen: number }[] = [];
  for (const t of state.tabs) {
    const kind = t.subject.kind;
    if ((kind === "chat" && t.spec.owns) || kind === "run") {
      out.push({
        id: t.subject.id,
        kind,
        ref: t.subject.ref,
        status: foldedDotStatus(t),
        seen: t.subject.seen ?? 0,
      });
    }
  }
  return out;
}

/** The dot states meaning a chat's own work is OVER: the only ones the settle probe may blank.
 *  `input` and `waiting` are the reader's business and keep their cue. */
const SETTLED_CUES: ReadonlySet<string> = new Set<TabDotStatus>(["done", "failed"]);

/** Whether a CHAT still holds outstanding work, or null when unregistered. INJECTED: the answer
 *  lives in `chat-settled.ts`, whose dependencies all reach back here. */
let chatSettledProbe: ((chatRef: string) => boolean) | null = null;

/** Register the settle probe. Unregistered, nothing is ever suppressed, which is
 *  exactly the behaviour before the probe existed. */
export function setChatSettledProbe(fn: (chatRef: string) => boolean): void {
  chatSettledProbe = fn;
}

/** What the out-of-page fold sees for one row: its own dot, unless a CHAT whose turn settled while
 *  work it launched still runs: `""`, which no cue counts. The probe is consulted LAST, so a row that can never
 *  be suppressed subscribes to nothing extra. */
function foldedDotStatus(row: TabRow): string {
  const status = row.dotStatus ?? "";
  if (row.subject.kind !== "chat" || !SETTLED_CUES.has(status)) {
    return status;
  }
  return chatSettledProbe !== null && !chatSettledProbe(row.subject.ref) ? "" : status;
}

/** Subscribe to every input of the attention fold; returns the disposer. TWO signals for two write
 *  paths: `stateVersion` for the tab SET and `dotVersion` for dot writes, which do not emit. The
 *  settle probe's reads are tracked through `cueCandidates`. NOT in `moduleEffects`: the caller
 *  owns the lifetime, so `_resetForTest` must not unsubscribe it. */
export function subscribeTabCues(fn: () => void): () => void {
  return effect(() => {
    // eslint-disable-next-line @typescript-eslint/no-unused-expressions
    stateVersion.value; // subscribe: the tab set
    // eslint-disable-next-line @typescript-eslint/no-unused-expressions
    dotVersion.value; // subscribe: any tab's dot
    fn();
  });
}

// --- Empty-state timer ---

/** Longer than the closed row's exit animation (10-shell-app.css), so the respawned row is built
 *  into an EMPTY strip instead of animating in beside the departing one. */
export const EMPTY_RESPAWN_MS = 500;

export function setOnEmpty(fn: () => void): void {
  callbacks.onEmpty = fn;
}

/** Drop an armed or deferred empty-strip respawn. */
function cancelEmptyRespawn(): void {
  internal.emptyDeferred = false;
  if (internal.emptyTimer !== null) {
    clearTimeout(internal.emptyTimer);
    internal.emptyTimer = null;
  }
}

function scheduleEmpty(): void {
  if (internal.emptyTimer !== null) {
    clearTimeout(internal.emptyTimer);
  }
  // A respawned chat would take the view from History; leaving History schedules it again.
  if (historyPane.peek() !== null) {
    internal.emptyTimer = null;
    return;
  }
  // DEFERRED while any remove is pending or verifying: a respawned chat would race the rollback that
  // could bring the closed one back. The removes-settled notification re-arms this.
  if (removesPending()) {
    internal.emptyDeferred = true;
    return;
  }
  internal.emptyDeferred = false;
  internal.emptyTimer = setTimeout(() => {
    internal.emptyTimer = null;
    callbacks.onEmpty?.();
  }, EMPTY_RESPAWN_MS);
}

/** Re-arm (or drop) a deferred empty-state respawn once the last pending remove
 *  settles. A confirmation leaves the strip empty and the respawn proceeds; a
 *  rollback restored rows, so there is nothing empty to answer. */
function settleDeferredEmpty(): void {
  if (!internal.emptyDeferred) {
    return;
  }
  internal.emptyDeferred = false;
  if (state.tabs.length === 0 && state.active === "") {
    scheduleEmpty();
  }
}

// --- Module subscribers ---

/** The id last announced on BUS_TAB_CHANGED, or `HISTORY_ANNOUNCED`. Module state rather than a
 *  closure so _resetForTest can clear it with the rest. */
let lastAnnouncedTab = "";
/** Never a tab id, which is server-minted and printable. */
const HISTORY_ANNOUNCED = "\u0000history";

function registerModuleSubscribers(): void {
  // The removes-settled notification, which is what un-defers scheduleEmpty.
  setOnRemovesSettled(settleDeferredEmpty);

  moduleEffects.push(onRetentionChange(paintCloses));

  // Clear the empty timer (and any deferred respawn) on any activation.
  tabsEffect(() => {
    if (state.active !== "") {
      cancelEmptyRespawn();
    }
  });

  // View / route sync.
  tabsEffect((s) => {
    const pane = historyPane.peek();
    if (pane !== null) {
      showHistoryPane(pane);
      if (lastAnnouncedTab !== HISTORY_ANNOUNCED) {
        lastAnnouncedTab = HISTORY_ANNOUNCED;
        emitBus(BUS_TAB_CHANGED, { to: "", kind: "history" });
      }
      return;
    }
    if (s.tabs.length === 0 && s.active === "") {
      // The empty-state surface, only once a tab has EVER opened: at boot the HTML already shows the chat
      // view, while after a last-tab close the closed tab's view must not linger.
      if (internal.everOpened) {
        showEmptySurface();
      }
      return;
    }
    const active = rowOfID(s.active);
    if (active === undefined) {
      syncSidebarButtons(null);
    } else if (internal.unshown !== s.active) {
      showView(active);
    }
    // Announce a REAL switch only: this effect re-runs on every projection mutation. Emitted here, not
    // in showView, whose DOM swap runs inside a view transition.
    if (s.active !== lastAnnouncedTab) {
      lastAnnouncedTab = s.active;
      emitBus(BUS_TAB_CHANGED, { to: s.active, kind: active?.subject.kind ?? null });
    }
  });

  tabsEffect(watchBotRows);

  // DOM rendering, guarded on "no tab has ever opened" rather than "the store is empty": closing the
  // LAST tab restores both initial values, and an empty-store guard skipped the render that removes
  // the closed row.
  tabsEffect(() => {
    if (!internal.everOpened) {
      return;
    }
    if (internal.renderQueued) {
      return;
    }
    internal.renderQueued = true;
    requestAnimationFrame(() => {
      if (internal.renderQueued) {
        internal.renderQueued = false;
        renderDOM();
      }
    });
  });
}

/** Run the queued strip render in this task: a gesture's row changes paint in its own frame, not
 *  one frame behind the cover. renderDOM reads no layout, so this forces none. */
function paintStripNow(): void {
  if (internal.renderQueued) {
    internal.renderQueued = false;
    renderDOM();
  }
}

/** Focus a tab's row when it is drawn and not folded away, drawing a queued render first, since a
 *  row adopted from a reply is drawn one frame later, with the ring of `press` (`focusAs`). Answers whether the
 *  row took focus. */
export function focusTabRow(id: string, press?: Press | null): boolean {
  paintStripNow();
  const node = elementOf(id);
  if (node === null || node.hidden || node.classList.contains("exiting")) {
    return false;
  }
  focusAs(node, press);
  return document.activeElement === node;
}

// --- View / route (subscriber) ---

/** Icon buttons that should show `.active` when their singleton tab is active.
 *  Non-singleton kinds (chat, editor, run) are never in this map. */
const ACTIVE_BTN: Readonly<Partial<Record<TabKind, () => HTMLButtonElement>>> = {
  settings: () => $.settingsBtn,
  git: () => $.gitBtn,
  files: () => $.filesBtn,
  docs: () => $.docsBtn,
};

function syncSidebarButtons(activeKind: TabKind | null): void {
  for (const [kind, getter] of Object.entries(ACTIVE_BTN)) {
    const on = kind === activeKind;
    const btn = getter();
    btn.classList.toggle("active", on);
    btn.setAttribute("aria-pressed", String(on));
  }
  syncHistoryRow(false);
}

/** More is a destination, so it is selected as a section row is, never pressed. */
function syncHistoryRow(on: boolean): void {
  $.historyMore.classList.toggle("active", on);
  if (on) {
    $.historyMore.setAttribute("aria-current", "page");
  } else {
    $.historyMore.removeAttribute("aria-current");
  }
}

/** Focus More, else, when no closed chat draws its section, the shown History page's pill, with
 *  the ring of `press` (`focusAs`). False when neither is in sight, so the caller lands focus
 *  elsewhere. */
export function focusHistoryEntry(press?: Press | null): boolean {
  const pill = queryEl<HTMLElement>(HISTORY_VIEW)?.querySelector<HTMLElement>(
    '[data-history-tab][aria-selected="true"]',
  );
  const to = [$.historyMore, pill].find((e) => e != null && e.getClientRects().length > 0);
  if (to != null) {
    focusAs(to, press);
  }
  return to !== undefined;
}

/** History alone in the main area, with More selected and its route on the URL. */
function showHistoryPane(pane: HistoryTab): void {
  showTranscript();
  showOnlyView(queryEl<HTMLElement>(HISTORY_VIEW));
  pushRoute({ kind: "history", tab: pane });
  setPageTitle("History", "history");
  syncSidebarButtons(null);
  syncHistoryRow(true);
}

function showView(row: TabRow): void {
  // A pending activation reveals its own view and pushes its own route once, when it runs, so a
  // superseded switch shows nothing and leaves no history entry.
  if (activationPending()) {
    holdView(row);
  } else {
    if (revealWaits(row)) {
      revealAtSwap(row);
    } else {
      revealView(row);
    }
    pushRoute(row.spec.route);
  }

  // The tab's name IS the page title; the kind lets the heading recover a subtitle (page-title.ts).
  if (isBotRow(row)) {
    setPageSubtitle(BOT_KIND, "Bot");
  }
  setPageTitle(row.name, isBotRow(row) ? BOT_KIND : row.subject.kind);

  // The phone drawer is NOT dismissed here: this runs on every projection mutation, a close included.
  // `revealActiveView` belongs to the navigation gesture.

  syncSidebarButtons(row.subject.kind);
}

/** Show the row's view alone, with its transcript laid out. Read from the DOM, not a cached
 *  selector, so a second writer of these classes can never leave a view hidden. */
function revealView(row: TabRow): void {
  showTranscript();
  showOnlyView(queryEl<HTMLElement>(row.spec.view));
}

/** The row's view is not hidden and its transcript is laid out. Reads classes only. */
function viewLaidOut(row: TabRow): boolean {
  const target = queryEl<HTMLElement>(row.spec.view);
  return target?.classList.contains("hidden") !== true && !transcriptHidden();
}

/** A chat view not laid out whose switch keeps the outgoing view up (transcript-cover.ts
 *  `deferReveal` runs its reveal). */
function revealWaits(row: TabRow): boolean {
  return row.subject.kind === "chat" && swapDeferred(row.subject.ref) && !viewLaidOut(row);
}

/** Reveal the row's view at its swap, while it is still the active tab. With no other view on
 *  screen there is nothing to keep, so the chat view shows now with its transcript out of layout. */
function revealAtSwap(row: TabRow): void {
  const id = row.subject.id;
  const target = queryEl<HTMLElement>(row.spec.view);
  if (!otherViewShown(target)) {
    hideTranscript();
    showOnlyView(target);
  }
  deferReveal(() => {
    const current = rowOfID(id);
    if (state.active === id && current !== undefined && historyPane.peek() === null) {
      revealView(current);
    }
  });
}

/** The gesture form of `revealView`. A non-chat view shows now. The outgoing view stays until the
 *  cover shows or the target view is revealed; under a shown cover, or with no other view on
 *  screen, a chat view not laid out shows with its transcript out of layout. */
function holdView(row: TabRow): void {
  const target = queryEl<HTMLElement>(row.spec.view);
  if (row.subject.kind !== "chat") {
    showOnlyView(target);
  } else if (!viewLaidOut(row) && (coverShown() || (coverHeld() && !otherViewShown(target)))) {
    hideTranscript();
    showOnlyView(target);
  }
}

/** Show the EMPTY-STATE surface: the chat view with no active chat, whose Send creates a fresh one.
 *  HIDES the other views without disposing anything, so a rollback finds state intact. No
 *  pushRoute: the settlement's own activation corrects the URL. */
function showEmptySurface(): void {
  showTranscript();
  showOnlyView(queryEl<HTMLElement>(TAB_VIEWS.chat));
  clearPageTitle();
  syncSidebarButtons(null);
}

/** The strips whose reader gestures `internal.stripGestures` counts. */
const watchedStrips = new WeakSet<HTMLElement>();

/** Count the gestures that scroll the strip: a wheel, a touch drag, a press on its scrollbar (the
 *  list itself, not a row) and a key, whose roving focus scrolls a row into view. */
function watchStripGestures(list: HTMLElement): void {
  if (watchedStrips.has(list)) {
    return;
  }
  watchedStrips.add(list);
  const bump = (): void => {
    internal.stripGestures += 1;
  };
  list.addEventListener("wheel", bump, { passive: true });
  list.addEventListener("touchmove", bump, { passive: true });
  list.addEventListener("keydown", bump);
  list.addEventListener("pointerdown", (e) => {
    if (e.target === list) {
      bump();
    }
  });
}

/** Each tab section, in `SECTION_ORDER`. */
function sectionLists(): readonly (SidebarSection & { readonly key: SectionKey })[] {
  const tab = { foldedByDefault: false, noun: "tab" } as const;
  return [
    // Open's list holds the boot skeleton, so only its header hides.
    { ...tab, key: "open", list: $.tabList, emptyHides: "header" },
    { ...tab, key: "pinned", list: $.pinnedList, emptyHides: "section" },
    { ...tab, key: "bots", list: $.botList, noun: "Bot", emptyHides: "section" },
  ];
}

/** The rows a list shows or will show: departing rows and the boot skeleton excluded. */
function liveRows(list: HTMLElement): HTMLElement[] {
  return [...list.querySelectorAll<HTMLElement>(":scope > [data-tab-id]")].filter(
    (n) => !n.classList.contains("exiting"),
  );
}

/** A folded header's dot: the first state, in `TabDotState`'s precedence and then an editor's
 *  unsaved changes, among the rows it hides. */
const FOLD_DOT_PRECEDENCE: readonly TabDotStatus[] = [
  "input",
  "failed",
  "working",
  "waiting",
  "done",
  "dirty",
];

function renderDOM(): void {
  const strip = $.tabSections;
  watchStripGestures(strip);
  const lists = sectionLists();
  const focused = document.activeElement;

  const existing = new Map<string, HTMLElement>();
  for (const { list } of lists) {
    if (!list.hasAttribute("role")) {
      list.setAttribute("role", "tablist");
    }
    for (const node of [...list.children]) {
      const id = (node as HTMLElement).dataset["tabId"];
      if (id !== undefined) {
        existing.set(id, node as HTMLElement);
      }
    }
  }

  const activeIDs = new Set(state.tabs.map((t) => t.subject.id));

  // Orphans exit animated: a sub-tab whose parent survives merges UP (`.exiting-merge`), everything
  // else swipes out (`.exiting`), so a parent and its subtree leave as one block. The parent is read
  // off the DOM because the row already left the projection.
  for (const [id, node] of existing) {
    if (!activeIDs.has(id)) {
      if (!node.classList.contains("exiting")) {
        const parent = node.dataset["parentId"];
        node.classList.add("exiting");
        if (parent !== undefined && activeIDs.has(parent)) {
          node.classList.add("exiting-merge");
        }
        node.addEventListener(
          "animationend",
          () => {
            // A row that came back during its exit (a refused close) reuses this node.
            if (node.classList.contains("exiting")) {
              node.remove();
            }
          },
          { once: true },
        );
      }
      existing.delete(id);
    }
  }

  const sectionOfRow = new Map<string, SectionKey>();
  for (const g of tabGroups()) {
    const head = g[0];
    if (head !== undefined) {
      for (const r of g) {
        sectionOfRow.set(r.subject.id, sectionOf(head));
      }
    }
  }

  // Exiting elements are skipped for ordering. While a drag holds the strip the pointer owns the
  // order, so nothing is re-seated.
  const reseat = !dragOwnsStrip();
  for (const { key, list } of lists) {
    let prev: HTMLElement | null = null;
    for (const row of state.tabs) {
      if (sectionOfRow.get(row.subject.id) !== key) {
        continue;
      }
      prev = seatRow(list, row, existing.get(row.subject.id), prev, reseat);
    }
  }

  for (const s of lists) {
    bindSectionToggle(s, (folded) => {
      paintFold(s, folded);
    });
    paintFold(s, isSectionFolded(s), isSliding(s.list));
  }

  // Any re-seat of a node blurs it, so a row the frame moved (a pin, a remote reorder, Move up)
  // takes focus back, or its folded section's header when the fold now hides it.
  if (
    focused instanceof HTMLElement &&
    focused.dataset["tabId"] !== undefined &&
    document.activeElement !== focused
  ) {
    const list = focused.parentElement;
    if (focused.isConnected && !focused.hidden) {
      focused.focus({ preventScroll: true });
    } else if (list !== null) {
      sectionToggle(list)?.focus({ preventScroll: true });
    }
  }

  const restore = internal.stripRestore;
  if (restore !== null) {
    internal.stripRestore = null;
    strip.scrollTop = restore.top;
    strip.scrollLeft = restore.left;
  }
}

/** Play a new row's entry once. The class leaves when the entry ends or stops, because any later
 *  restart (a re-insert, a return from display: none, a drag class leaving) would replay it
 *  (CSS Animations 1). Every other row animation replaces the entry's, so any end or cancel on the
 *  row itself means the entry has stopped; the target check drops its status dot's events. */
function playEntry(node: HTMLElement): void {
  node.classList.add("entering");
  const settle = (e: AnimationEvent): void => {
    if (e.target === node) {
      node.classList.remove("entering");
    }
  };
  node.addEventListener("animationend", settle);
  node.addEventListener("animationcancel", settle);
}

/** Seat one row in `list` right after `prev` (or first), creating or reusing its element, and
 *  paint its per-row state. Answers the next row's `prev`: the seated element, or `prev` while
 *  the row a drag carries sits in another list. */
function seatRow(
  list: HTMLElement,
  row: TabRow,
  found: HTMLElement | undefined,
  prev: HTMLElement | null,
  reseat: boolean,
): HTMLElement | null {
  let node = found;
  if (node === undefined) {
    node = createTabEl(row);
    if (prev !== null) {
      prev.after(node);
    } else {
      list.prepend(node);
    }
    playEntry(node);
  } else {
    node.classList.remove("exiting", "exiting-merge");
    const nameEl = node.querySelector(".tab-name");
    if (nameEl !== null && nameEl.textContent !== row.name) {
      nameEl.textContent = row.name;
    }
    // Beside the label it restates, so a rename cannot move one and leave the
    // other: renameTab writes the row and emit()s rather than touching the DOM.
    paintRowLabel(node, row);
    let expectedNext: ChildNode | null = prev !== null ? prev.nextSibling : list.firstChild;
    while (
      expectedNext !== null &&
      // eslint-disable-next-line @typescript-eslint/no-unnecessary-condition
      (expectedNext as HTMLElement).classList?.contains("exiting")
    ) {
      expectedNext = expectedNext.nextSibling;
    }
    // A row whose pin moved it to another list is moved even under a drag, except the row the drag
    // carries, which stays where its preview put it.
    const carried = !reseat && node === draggedRow();
    if (!carried && (reseat || node.parentElement !== list) && node !== expectedNext) {
      if (prev !== null) {
        prev.after(node);
      } else {
        list.prepend(node);
      }
    }
  }
  const selected = row.subject.id === selectedTabId();
  node.classList.toggle("active", selected);
  node.setAttribute("aria-selected", selected ? "true" : "false");
  // Sub-tab indent and pin marker, both from the SUBJECT. Toggled here rather
  // than only at creation so a pin applied to an already-rendered tab shows as
  // soon as its frame lands.
  node.classList.toggle("tab-child", row.subject.parent !== "");
  // The indent is per generation, not per child: a grandchild (a spec under a
  // tangent) steps in once more than its parent. Written beside the class so the
  // two cannot disagree.
  node.style.setProperty("--tab-depth", String(depthOf(row)));
  node.classList.toggle("tab-pinned", row.subject.pinned);
  // The parent id rides the row for the exit above, which must know whether the parent is still open
  // once the row has left the projection.
  if (row.subject.parent === "") {
    delete node.dataset["parentId"];
  } else {
    node.dataset["parentId"] = row.subject.parent;
  }
  return node.parentElement === list ? node : prev;
}

/** Apply `folded` to one section: every row but the active one hidden when folded, its one Tab
 *  stop and its header. The fold's `slideBox` calls this with the state it is showing, so a
 *  closing slide keeps the rows until it ends; `slideOwnsRows` leaves the rows' `hidden` to a
 *  running slide and paints the rest. */
function paintFold(s: SidebarSection, folded: boolean, slideOwnsRows = false): void {
  const rows = liveRows(s.list);
  if (!slideOwnsRows) {
    foldRows(rows, folded, (n) => n.dataset["tabId"] === selectedTabId());
    for (const node of rows) {
      if (node.hidden) {
        // A row seated hidden never starts its entry, so no animation event clears the class.
        node.classList.remove("entering");
      }
    }
  }
  const active = rows.find((n) => n.dataset["tabId"] === selectedTabId());
  const stop = active ?? (folded ? undefined : rows[0]);
  for (const node of rows) {
    setAttr(node, "tabindex", node === stop ? "0" : "-1");
  }
  paintSectionCount(s, rows, folded);
  dropBoxlessExits(s.list);
}

/** Paint the header of `s`: its group count and, when `folded`, the dot of the `rows` it hides. */
function paintSectionCount(s: SidebarSection, rows: readonly HTMLElement[], folded: boolean): void {
  // A group's head is the row whose parent has no row here: an orphan sub-tab heads its own.
  const ids = new Set(rows.map((n) => n.dataset["tabId"]));
  paintSectionHeader(s, {
    count: rows.filter((n) => !ids.has(n.dataset["parentId"])).length,
    dot: folded ? foldDot(rows) : null,
  });
}

/** Remove the departing rows `list` shows no box for (a folded row, an emptied section): their
 *  exit's `animationend` never comes, because `display: none` ends an element's animations
 *  (https://drafts.csswg.org/css-animations-1/#animations). Runs after the paint that hides them. */
function dropBoxlessExits(list: HTMLElement): void {
  for (const node of list.querySelectorAll<HTMLElement>(":scope > .exiting")) {
    if (!node.checkVisibility()) {
      node.remove();
    }
  }
}

function foldDot(rows: readonly HTMLElement[]): SectionHeaderView["dot"] {
  const hidden = rows
    .filter((n) => n.dataset["tabId"] !== selectedTabId())
    .map((n) => rowOfID(n.dataset["tabId"] ?? ""))
    .filter((r) => r !== undefined);
  for (const status of FOLD_DOT_PRECEDENCE) {
    const r = hidden.find((h) => h.dotStatus === status);
    if (r !== undefined) {
      // The header reads "one <phrase>", and the dot's own "unsaved changes" is a bare noun.
      const phrase = status === "dirty" ? "has unsaved changes" : dotPhrase(r.subject.kind, status);
      return { status, phrase };
    }
  }
  return null;
}

function createTabEl(row: TabRow): HTMLElement {
  const kind = row.subject.kind;
  const id = row.subject.id;
  const node = el("div", {
    className: "tab",
    "data-tab-id": id,
    "data-kind": kind,
    role: "tab",
  });

  const name = el("span", { className: "tab-name" }, row.name);

  // A SPAN, not a button: `role="tab"` is Children Presentational in WAI-ARIA, so a button here is an
  // unnamed dead tab stop (axe `nested-interactive`). Keyboard close is the APG's Delete on the row.
  // Its words ride inside it, and the row names them as its description: an aria-hidden node a
  // row's aria-describedby names still feeds the description, never the row's name.
  const closeDescID = `tab-close-desc-${String(++closeDescSeq)}`;
  const close = el(
    "span",
    { className: "tab-close", "aria-hidden": "true" },
    iconEl(ICON_CLOSE),
    el("span", { className: "sr-only", id: closeDescID }),
  );
  node.setAttribute("aria-describedby", closeDescID);
  // On `click`, never `pointerup`: a tap's click is hit-tested after the release, so closing on the
  // release handed the click to the row that slid under the finger.
  close.addEventListener("click", (e) => {
    e.stopPropagation();
    // The row's own tap guard, read here for the same reason: a drag that happened
    // to start on the × is a scroll, and the × is the strip's one destructive
    // control, so releasing it after a pan closed a tab nobody aimed at.
    if (gestureDragged()) {
      return;
    }
    requestCloseTab(id);
  });

  // The dot is decoration; `statusSR` is what a screen reader hears. Both ride
  // every row and paintDot writes both, so no node is added or removed as a state
  // changes — the same reasoning as the pin marker below.
  const statusDot = statusDotEl();
  const statusSR = el("span", { className: `${CLS_DOT_SR} sr-only` });

  // The WORKFLOW mark and its phrase, chat rows only. A second element, not a second dot state: a
  // launching turn ends (green dot) while its run carries on, so compounding them either hides the
  // run or lies about the turn. NOT a `.tab-icon`: that class means "grab me to reorder".
  const runDot = el("span", { className: CLS_RUN_DOT, "aria-hidden": "true" });
  const runSR = el("span", { className: `${CLS_RUN_DOT_SR} sr-only` });

  // The pin marker rides every row and CSS reveals it under `.tab-pinned`. The glyph is decorative;
  // the .sr-only word is what a screen reader hears.
  const pin = el(
    "span",
    { className: "tab-pin" },
    iconEl(ICON_PIN_FILLED),
    el("span", { className: "sr-only" }, "Pinned"),
  );

  // The nesting marker a sub-tab carries INSTEAD of its kind glyph. Not a `.tab-icon` ("grab me to
  // reorder"): a sub-tab's position is its parent's.
  const nest = el(
    "span",
    { className: "tab-nest", "aria-hidden": "true" },
    iconEl(ICON_TAB_SUBTAB),
  );

  if (row.subject.parent !== "") {
    // A SUB-TAB is the parent chat row's layout with the nesting arrow in front: it says its kind by
    // sitting under its parent, so the glyph slot goes to the marker and the dot sits by the name.
    // Keyed on the SUBJECT's parent, as `renderDOM`'s `tab-child` is, but decided at creation only: a
    // later `setTabParent` does not rebuild the node. Chat sub-tabs carry the workflow mark too.
    if (kind === "chat") {
      node.append(nest, statusDot, runDot, name, statusSR, runSR, pin, close);
    } else {
      node.append(nest, statusDot, name, statusSR, pin, close);
    }
    // The `idle` floor is the CHAT rule only: a run with no frame yet and a non-resident delegate have
    // no state to show, so both start blank and 12-tabs.css reserves the slot so the name does not
    // move when `run-dots.ts` / `subagent-dots.ts` paint.
    paintDot(node, kind, row.dotStatus ?? (kind === "chat" ? "idle" : ""), row.dotSince);
  } else if (isBotRow(row)) {
    // The Bot glyph shares the leading slot with the dot as another kind's glyph does.
    const icon = el(
      "span",
      { className: "tab-icon", "aria-hidden": "true" },
      iconEl(ICON_MODEL_UI),
    );
    node.append(
      statusDot,
      icon,
      runDot,
      name,
      el("span", { className: CLS_META }),
      statusSR,
      runSR,
      close,
    );
    paintDot(node, kind, shownStatus(row, row.dotStatus ?? ""), row.dotSince);
  } else if (kind === "chat") {
    // A chat tab LEADS with its activity dot: the strip says what is happening in chats you are not
    // looking at.
    node.append(statusDot, runDot, name, statusSR, runSR, pin, close);
    // Seeded from the row, falling back to `idle`: the store effect paints a tick later, and an
    // unseeded dot would shift the name.
    paintDot(node, kind, row.dotStatus ?? "idle", row.dotSince);
  } else {
    // Other kinds share the leading slot between their dot (a run's, a delegate's, the editor's
    // unsaved mark) and their glyph, which 12-tabs.css hides while the dot has a state; no `idle` floor.
    const icon = el("span", { className: "tab-icon" }, iconEl(TAB_ICONS[kind]));
    node.append(statusDot, icon, name, statusSR, pin, close);
    // No producer supplies an age here, and the argument is passed anyway so this is
    // not the one paint site a reader has to reason about.
    paintDot(node, kind, row.dotStatus ?? "", row.dotSince);
  }
  // Repainted from the row for the dot's reason: a DOM rebuild is not one of the producer's inputs.
  // A no-op on a row with no mark.
  paintRunDot(node, row.runDot?.status ?? "", row.runDot?.tally ?? NO_RUNS);
  // A sub-tab is not independently draggable: its position is its parent's.
  // attachTabInteraction wires click/keyboard AND drag, so the flag rides along.
  attachTabInteraction(node, id, row.subject.parent === "");

  paintRowLabel(node, row);

  if (kind === "chat") {
    node.addEventListener("dblclick", (e) => {
      if ((e.target as HTMLElement).closest(".tab-close, .tab-name-input") !== null) {
        return;
      }
      beginTabRename(node, id);
    });
  }

  // Non-chat tabs keep the native browser menu.
  if (kind === "chat") {
    bindContextPress(
      node,
      (x, y) => {
        openTabMenu(node, id, x, y);
      },
      yieldDragToMenu,
    );
  }

  return node;
}

function openTabMenu(node: HTMLElement, id: string, x: number, y: number): void {
  // Read the CURRENT row: an applied frame replaces the subject, so the
  // closure's copy can be a generation behind on exactly the field this menu
  // reports.
  const current = rowOfID(id);
  if (current === undefined) {
    return;
  }
  const items: ContextMenuItem[] = [];
  // A Bot has its own section, so it has no Pin.
  if (current.subject.parent === "" && current.subject.bot !== true) {
    const pinned = current.subject.pinned;
    items.push({
      label: pinned ? "Unpin" : "Pin",
      action: () => {
        void setTabPinned(id, !pinned);
      },
    });
  }
  // On every chat row, a sub-tab's included, so the items never shift position
  // between rows; a sub-tab shows both disabled.
  items.push(
    {
      label: "Move up",
      disabled: !canMoveTab(id, -1),
      action: () => {
        moveTab(id, -1);
      },
    },
    {
      label: "Move down",
      disabled: !canMoveTab(id, 1),
      action: () => {
        moveTab(id, 1);
      },
    },
  );
  items.push({
    label: "Rename\u2026",
    action: () => {
      beginTabRename(node, id);
    },
  });
  items.push(
    {
      label: "Export as Markdown",
      action: () => {
        downloadChatExport(current.subject.ref, current.name, "md");
      },
    },
    {
      label: "Export as JSON",
      action: () => {
        downloadChatExport(current.subject.ref, current.name, "json");
      },
    },
    ...(isBotRow(current) && (get(current.subject.ref)?.bot?.state ?? "draft") !== "draft"
      ? [
          {
            label: "Export Bot file",
            action: () => {
              void exportBot.dispatch({ chatID: current.subject.ref, name: current.name });
            },
          },
        ]
      : []),
    {
      label: "Download Kiro session",
      action: () => {
        void downloadKiroSession.dispatch({ chatID: current.subject.ref, name: current.name });
      },
    },
  );
  showContextMenu(items, { x, y }, { returnFocus: node });
}

// --- In-place rename ---

/** The name span stays in the row, hidden, so a `chat_updated` landing mid-edit still repaints it;
 *  the field is removed on Enter, blur or Escape. Pointer and key events stop at the field, or the
 *  row's own handlers would activate, drag or close the tab under the caret. */
function beginTabRename(node: HTMLElement, id: string): void {
  const row = rowOfID(id);
  const nameEl = node.querySelector<HTMLElement>(".tab-name");
  if (row?.subject.kind !== "chat" || nameEl === null) {
    return;
  }
  if (node.querySelector(".tab-name-input") !== null) {
    return;
  }
  const chatID = row.subject.ref;
  const before = nameEl.textContent;
  const input = el("input", {
    type: "text",
    className: "tab-name-input",
    maxLength: MAX_CHAT_NAME_UNITS,
    value: before,
    placeholder: "Automatic name",
    "aria-label": "Chat name",
  }) as HTMLInputElement;
  let done = false;
  const finish = (commit: boolean, mayEmpty = false): void => {
    if (done) {
      return;
    }
    done = true;
    const name = input.value.trim();
    input.remove();
    nameEl.hidden = false;
    // An empty name gives the chat its automatic one back, on Enter alone.
    if (commit && name !== before && (name !== "" || mayEmpty)) {
      void renameChat.dispatch({ chatID, name });
    }
  };
  for (const type of ["pointerdown", "pointerup", "click", "dblclick", "auxclick"] as const) {
    input.addEventListener(type, (e) => {
      e.stopPropagation();
    });
  }
  input.addEventListener("keydown", (e) => {
    e.stopPropagation();
    if (e.key === "Enter") {
      e.preventDefault();
      finish(true, true);
      node.focus();
    } else if (e.key === "Escape") {
      e.preventDefault();
      finish(false);
      node.focus();
    }
  });
  input.addEventListener("blur", () => {
    finish(true);
  });
  nameEl.hidden = true;
  nameEl.after(input);
  holdFields("a new chat name", [input]);
  input.focus();
  input.select();
}

// --- Tap vs drag ---
//
// `#tab-list` scrolls, and activation is a `click`; a drag along an axis with nothing to scroll
// starts no pan and so no cancel, and the click lands on the row. So the verdict is travelled
// DISTANCE. ONE module-scope gesture (`isPrimary`), read by both activation and the ×; no
// `pointercancel` reset, the next `pointerdown` clears it. The origin is RE-BASELINED when the
// visual viewport moves (`viewport-frame.ts`): declaring a drag would refuse a real click.
let gestureOriginX = 0;
let gestureOriginY = 0;
let gesturePointerType = "";
let gestureFrame: ViewportBox = { offsetLeft: 0, offsetTop: 0, width: 0, height: 0 };
let gestureIsDrag = false;

/** Whether the primary gesture in flight has travelled far enough to be a drag —
 *  and therefore may not activate or close the row it started on. */
function gestureDragged(): boolean {
  return gestureIsDrag;
}

/** Every row gets this, unlike `attachDrag`: a sub-tab cannot be reordered and can still be scrolled
 *  past. */
function attachTapGuard(node: HTMLElement): void {
  node.addEventListener("pointerdown", (e) => {
    if (!e.isPrimary) {
      return;
    }
    gestureOriginX = e.clientX;
    gestureOriginY = e.clientY;
    gesturePointerType = e.pointerType;
    gestureFrame = viewportBox();
    gestureIsDrag = false;
  });
  node.addEventListener("pointermove", (e) => {
    if (!e.isPrimary || gestureIsDrag) {
      return;
    }
    const frame = viewportBox();
    if (viewportMoved(frame, gestureFrame)) {
      gestureOriginX = e.clientX;
      gestureOriginY = e.clientY;
      gestureFrame = frame;
      return;
    }
    if (
      exceedsSlop(
        e.clientX - gestureOriginX,
        e.clientY - gestureOriginY,
        pointerDragActivation(gesturePointerType),
      )
    ) {
      gestureIsDrag = true;
    }
  });
}

// --- Interaction (click, middle-click, drag, keyboard) ---

function attachTabInteraction(node: HTMLElement, id: string, draggable: boolean): void {
  attachTapGuard(node);

  // Click to activate (any target outside .tab-close). On `click`, never `pointerup`: activating
  // closes the phone drawer, and a tap's click is hit-tested after the release, at the same point,
  // so it would land on whatever the drawer uncovered. A drag lift released in place before the
  // menu hold still clicks its row.
  node.addEventListener("click", (e) => {
    // A drag SCROLLS and never activates. Above the guard's own targets so a
    // gesture that started on the × and released on the row is refused too.
    if (gestureDragged()) {
      return;
    }
    if ((e.target as HTMLElement).closest(".tab-close") !== null || isContextPressRelease(e)) {
      return;
    }
    void activateTab(id);
  });

  // Middle-click to close.
  node.addEventListener("auxclick", (e) => {
    if (e.button === 1) {
      e.preventDefault();
      requestCloseTab(id);
    }
  });

  // Keyboard navigation: Enter/Space activates, Delete closes, arrows move focus.
  node.addEventListener("keydown", (e) => {
    switch (e.key) {
      case "Enter":
      case " ":
        e.preventDefault();
        void activateTab(id);
        break;
      case "F2":
        if (rowOfID(id)?.subject.kind === "chat") {
          e.preventDefault();
          beginTabRename(node, id);
        }
        break;
      case "Delete":
      case "Backspace": {
        e.preventDefault();
        // Focus moves BEFORE the dispatch, because a close is a round trip, and only once the gate
        // lets it go.
        requestCloseTab(id, () => {
          focusAfterClose(node);
        });
        break;
      }
      case "ArrowDown":
      case "ArrowRight":
      case "ArrowUp":
      case "ArrowLeft":
      case "Home":
      case "End": {
        e.preventDefault();
        const tabs = node.parentElement === null ? [node] : shownRows(node.parentElement);
        const i = tabs.indexOf(node);
        let targetEl: HTMLElement | undefined;
        if (e.key === "ArrowDown" || e.key === "ArrowRight") {
          targetEl = tabs[i + 1] ?? tabs[0];
        } else if (e.key === "ArrowUp" || e.key === "ArrowLeft") {
          targetEl = tabs[i - 1] ?? tabs[tabs.length - 1];
        } else if (e.key === "Home") {
          targetEl = tabs[0];
        } else {
          targetEl = tabs[tabs.length - 1];
        }
        targetEl?.focus();
        break;
      }
    }
  });

  if (draggable) {
    attachDrag(node);
  }
}

/** The rows of `list` a reader can reach: live and not hidden by a fold. */
function shownRows(list: HTMLElement): HTMLElement[] {
  return liveRows(list).filter((n) => !n.hidden);
}

/** Whether `node` is a row that survives a close of the `closing` ids. */
function survives(node: HTMLElement, closing: ReadonlySet<string>): boolean {
  return !closing.has(node.dataset["tabId"] ?? "");
}

/** A folded section's header, while a row outside `closing` keeps it shown once the close lands. */
function foldedHeaderAfterClose(
  list: HTMLElement,
  closing: ReadonlySet<string>,
): HTMLElement | null {
  if (!list.hasAttribute("data-folded") || !liveRows(list).some((n) => survives(n, closing))) {
    return null;
  }
  return sectionToggle(list);
}

const NOTHING_CLOSES: ReadonlySet<string> = new Set();

/** Where another section's Tab stop is, or its folded header while it has a row; null for a
 *  hidden or empty section. A closing subtree sits in one section, so none of it is here. */
function sectionFocusTarget(list: HTMLElement): HTMLElement | null {
  if (list.closest<HTMLElement>(".side-section")?.hidden === true) {
    return null;
  }
  const rows = shownRows(list);
  const stop = rows.find((n) => n.tabIndex === 0) ?? rows[0];
  return stop ?? foldedHeaderAfterClose(list, NOTHING_CLOSES);
}

/** Move focus off a row about to close, or Delete drops the keyboard user onto <body>. The APG puts
 *  it on the tab that took the closed one's place: a shown row after it, then before it in reverse;
 *  then its folded section's header, the next section's stop, the nearest earlier section's, and
 *  on the last tab the composer, the empty-state surface's one control. Every row of the closed
 *  row's subtree closes with it, so none of them is a target. */
function focusAfterClose(node: HTMLElement): void {
  const id = node.dataset["tabId"] ?? "";
  const closed = rowOfID(id);
  const closing = new Set(
    closed === undefined ? [id] : subtreeRows(closed).map((r) => r.subject.id),
  );
  const list = node.parentElement;
  const lists = sectionLists().map((l) => l.list);
  const at = list === null ? -1 : lists.indexOf(list);
  if (list !== null) {
    const rows = shownRows(list);
    const self = rows.indexOf(node);
    const successor = [...rows.slice(self + 1), ...rows.slice(0, Math.max(self, 0)).reverse()].find(
      (n) => survives(n, closing),
    );
    const target = successor ?? foldedHeaderAfterClose(list, closing);
    if (target !== null) {
      target.focus();
      return;
    }
  }
  const order = at < 0 ? lists : [...lists.slice(at + 1), ...lists.slice(0, at).reverse()];
  for (const other of order) {
    const target = sectionFocusTarget(other);
    if (target !== null) {
      target.focus();
      return;
    }
  }
  $.promptInput.focus();
}

// --- Singleton tab helpers ---

/** Open or toggle a singleton tab: close it when active, else open/activate. A close, and an open
 *  of a singleton the strip lacks, are round trips, so the toggles return the promise; a toggle
 *  resolving before the frame lands would let a second click race the first. */
async function toggleSingleton(kind: TabKind): Promise<void> {
  const open = tabIdFor(kind);
  if (open !== "" && selectedTabId() === open) {
    await closeTab(open);
    return;
  }
  await openTab({ kind });
}

/** Toggle the Settings tab. A new tab opens on General; an open one keeps its sub-tab. */
export async function toggleSettingsView(): Promise<void> {
  await toggleSingleton("settings");
}

/** Open Settings on the given sub-tab. NEVER closes it, which is why it exists beside the toggle:
 *  navigation, routing and a link out of a modal express an intent to OPEN, and a toggle would
 *  dismiss the panel it was pointing at. */
export async function openSettingsView(tab: SettingsTab): Promise<void> {
  await openTab({ kind: "settings", route: { kind: "settings", tab } });
}

/** Switch the Settings panel to a sub-tab; a no-op when Settings is not open. SYNCHRONOUS and not a
 *  collection mutation: the row's route is the panel's only record. */
export function setSettingsTab(tab: SettingsTab): void {
  setTabRoute(tabIdFor("settings"), { kind: "settings", tab });
}

/** Toggle the git view. A new tab opens on Changes; an open one keeps its sub-tab. */
export async function toggleGitView(): Promise<void> {
  await toggleSingleton("git");
}

/** Open the git view on the given sub-tab. NEVER closes it; the twin of openSettingsView, for the
 *  same reasons. */
export async function openGitView(tab: GitTab): Promise<void> {
  await openTab({ kind: "git", route: { kind: "git", tab } });
}

/** Switch the git view's sub-tab route. No-op when the git view isn't open.
 *  Mirrors setSettingsTab for the same reason. */
export function setGitTab(tab: GitTab): void {
  setTabRoute(tabIdFor("git"), { kind: "git", tab });
}

/** Toggle the file browser, opening at `openAt` when none is open. Not `toggleSingleton`: files is
 *  multi-instance. Close the ACTIVE browser, else bring the most recent forward, else open one. */
export async function toggleFilesView(openAt: string): Promise<void> {
  const row = activeOrRecentFilesTab();
  if (row !== undefined) {
    if (selectedTabId() === row.subject.id) {
      await closeTab(row.subject.id);
    } else {
      void activateTab(row.subject.id);
    }
    return;
  }
  await openTab({ kind: "files", ref: openAt });
}

/** Bring the file browser forward, opening at `openAt` when none is open. NEVER
 *  closes it, which is the whole reason this exists beside the toggle: "go to" and
 *  "toggle" are different verbs, as openSettingsView and openGitView already are. */
export async function openFilesView(openAt: string): Promise<void> {
  const row = activeOrRecentFilesTab();
  if (row !== undefined) {
    if (selectedTabId() !== row.subject.id) {
      void activateTab(row.subject.id);
    }
    return;
  }
  await openTab({ kind: "files", ref: openAt });
}

/** Switch the docs browser's sub-tab route. No-op when it isn't open. */
export function setDocsTab(tab: DocsTab): void {
  setTabRoute(tabIdFor("docs"), { kind: "docs", tab });
}

/** Toggle the Kiro configuration browser. A new tab opens on Steering; an open one keeps its
 *  sub-tab. */
export async function toggleDocsView(): Promise<void> {
  await toggleSingleton("docs");
}

/** Point ONE row's LOCAL route somewhere, by id. The readonly spec is replaced, not mutated; emits
 *  only when the tab is active, since the route subscriber pushes the URL. */
function setTabRoute(id: string, route: TabRoute): void {
  const row = rowOfID(id);
  if (row === undefined) {
    return;
  }
  row.spec = { ...row.spec, route };
  routeVersion.value = routeVersion.peek() + 1;
  if (state.active === id) {
    emit();
  }
}

/** Point ONE file browser's route at the folder it shows, by ref. `showView` pushes the active
 *  route on every projection mutation, so an untracked route is overwritten; by REF because
 *  `applyRoute` points a tab it is about to activate. */
export function setFilesRoute(ref: string, path: string): void {
  setTabRoute(filesTabIdFor(ref), { kind: "files", path });
}

/** The files kind's `tabIdFor`: the tab whose ref names this FOLDER, or "". Both sides are
 *  normalised: a persisted `subject.ref` is bounded only by MaxRefBytes while everything downstream
 *  is `normalizeDirPath` output. */
export function filesTabIdFor(ref: string): string {
  return filesRowForRef(ref)?.subject.id ?? "";
}

function filesRowForRef(ref: string): TabRow | undefined {
  const dir = normalizeDirPath(ref);
  return state.tabs.find(
    (t) => t.subject.kind === "files" && normalizeDirPath(t.subject.ref) === dir,
  );
}

/** Also `filesTabForRoute`'s rungs 2 and 3, so a route, the sidebar button and Ctrl-F agree. */
function activeOrRecentFilesTab(): TabRow | undefined {
  const active = rowOfID(state.active);
  if (active?.subject.kind === "files") {
    return active;
  }
  for (const id of activationHistory) {
    const row = rowOfID(id);
    if (row?.subject.kind === "files") {
      return row;
    }
  }
  return state.tabs.find((t) => t.subject.kind === "files");
}

/** The files tab a `/files/<path>` route resolves to, and its NORMALISED ref: the tab opened at that
 *  folder, else the active one, else the most recent; `{id:"", ref:""}` refuses a history entry for
 *  a browser nobody has. Not `subjectForRoute`, the factory's inverse for OPEN. */
export function filesTabForRoute(path: string): { id: string; ref: string } {
  const row = filesRowForRef(path) ?? activeOrRecentFilesTab();
  return row === undefined
    ? { id: "", ref: "" }
    : { id: row.subject.id, ref: normalizeDirPath(row.subject.ref) };
}

// --- Multi-instance openers ---

/** Open (or focus) a workflow run's tab. Not a singleton: several runs can be open
 *  side by side. `parent` makes it a SUB-TAB of the chat that launched it, and
 *  `owns: false` is what makes that safe — a VIEW tab's × removes a view and stops
 *  nothing, while a launcher-OWNED run's × means stop. */
export async function openRunTab(
  workflowID: string,
  name: string,
  opts?: { parent?: string; owns?: boolean; activate?: boolean },
): Promise<void> {
  await openTab({
    kind: "run",
    ref: workflowID,
    name,
    ...(opts?.parent === undefined ? {} : { parent: opts.parent }),
    ...(opts?.owns === undefined ? {} : { owns: opts.owns }),
    ...(opts?.activate === undefined ? {} : { activate: opts.activate }),
  });
}

/** Open (or focus) a SUBAGENT execution's page, only ever from a reader's gesture; no SSE handler
 *  may call it. `owns: false` always. `parent` nests it under the launching chat. No name override,
 *  so a restored tab and a card-opened one read the same. */
export async function openSubagentTab(chatID: string, subtaskID: string): Promise<void> {
  if (chatID === "" || subtaskID === "") {
    return;
  }
  const parent = tabIdFor("chat", chatID);
  await openTab({
    kind: "subagent",
    ref: subagentRef(chatID, subtaskID),
    ...(parent === "" ? {} : { parent }),
    owns: false,
  });
}

/** Open (or focus) an editor tab for a path: only the TAB half of the editor's `open()`, which
 *  keeps the opener's mode, repo and line. */
export async function openEditorView(
  filePath: string,
  opts?: { activate?: boolean },
): Promise<void> {
  await openTab({
    kind: "editor",
    ref: filePath,
    ...(opts?.activate === undefined ? {} : { activate: opts.activate }),
  });
}

// --- Test helpers (no-op in production; used by tabs.test.ts) ---

/** Reset all projection state. Exported for test isolation only. */
// deadset:ignore DS1102 -- test seam: resets the tab projection state, callbacks and timers
export function _resetForTest(): void {
  tabNotice = bareTabNotice;
  state.tabs = [];
  state.active = "";
  callbacks.onEmpty = null;
  chatSettledProbe = null;
  closeGate = openGate;
  if (internal.emptyTimer !== null) {
    clearTimeout(internal.emptyTimer);
  }
  internal.emptyTimer = null;
  internal.emptyDeferred = false;
  internal.renderQueued = false;
  internal.everOpened = false;
  recentList.value = [];
  internal.unshown = "";
  internal.stripRestore = null;
  nameOverrides.clear();
  doorRoutes.clear();
  storedRank.clear();
  storedNext = 0;
  activationHistory.length = 0;
  navigationSeq = 0;
  activeCloses = 0;
  currentActivation = null;
  settledActive = "";
  shownChat = "";
  lastAnnouncedTab = "";
  historyPane.value = null;
  lastHistoryPane = "chats";
  // Re-register the target: a test that reset tabs-sync dropped it.
  registerTabsTarget(target);
  // Dispose existing module effects and re-register so tests observe the same
  // side-effects (view sync, DOM render) as production.
  for (const c of moduleEffects) {
    c();
  }
  moduleEffects.length = 0;
  registerModuleSubscribers();
}

// Register module-level effects after all module declarations are initialized —
// effect() bodies run synchronously on subscribe, so they must run AFTER
// ACTIVE_BTN, syncSidebarButtons, renderDOM and showView are defined.
registerModuleSubscribers();
