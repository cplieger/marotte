// System handlers: connected, settings_updated, engine_status, transport:reconcile, transport:resumed, the two
// connect-hook snapshots, compaction_started, mode_changed. `transport:reconcile` fires when every
// held claim is void (new hub epoch, or must_refetch) and re-reads the whole projection; the
// everyday wake is the adapter's digest.

import {
  onSSE,
  onBus,
  BUS_ENGINE_READY,
  BUS_FRAME_GAP,
  BUS_RECONCILE,
  BUS_PAGE_RESUMED,
  decodeEnvelope,
  dispatch,
} from "../bus.js";
import {
  adoptThemeFromSettings,
  applyGeneralPanel,
  loadDefaultModel,
  syncSettings,
} from "../settings.js";
import { forgetAllTurnSilence } from "../silence.js";
import { applyAgentDirs } from "../agent-dirs-ui.js";
import { applyPermissionsPanel } from "../permissions-ui.js";
import { noteSettingsEvent, settingsAsShown } from "../persist.js";
import { restoreEffortDefaults } from "../session-context.js";
import { adoptLinkGuard } from "../link-guard.js";
import { adoptInterruptDefault } from "../interrupt-default.js";
import { adoptChatMessaging } from "../chat-messaging.js";
import { setKiroSteeringDir, setWorkspaceRoot } from "../workspace.js";
import {
  drawLivenessGap,
  getSessions,
  setAgentStatus,
  setCurrentMode,
  setThinking,
  forgetSteers,
  stateHandshake,
  thinkingBefore,
  isThinking,
  livenessOwed,
  registerOwedReread,
} from "../store.js";
import { refreshActiveView } from "../tabs.js";
import { dropDecisions, dropRunDecisions } from "../decision-dock.js";
import { closeNotificationsExcept } from "../notify.js";
import { askTarget, chatTarget, pushTargetTag, runAskTarget } from "../push-subject.js";
import { dropAllRunAsks, runAskPosition } from "../run-asks.js";
import { loadList, rereadLiveness, scheduleListRetry } from "../store-load.js";
import { clearTurnState } from "../turn-teardown.js";
import { adoptRetention } from "../retention.js";
import { adoptConnectRuns, rereadUnansweredRuns } from "../run-store.js";
import { forgetAllStepSteers } from "../run-step-steers.js";
import { rereadUnavailableSteps } from "../run-step-transcript.js";
import { fetchCatalog, rereadRefusedCatalog } from "../session-catalog.js";
import { adoptEngineStatus, reconcileEngineStatus } from "../engine-status.js";
import { invalidateTurnRails } from "../turn-rail.js";
import type { SSEPayloads } from "../bus.js";
import { setHookStatusShown } from "../hook-fold.js";
import type { ServerEvent } from "../types.js";
import type { ConnectedPayload, RunAsksPayload } from "../wire/types.gen.js";

// The handshake alone states the workspace root (for relative agent paths); recorded here because
// transport.ts's hook skips a page's first connection.
onSSE("connected", (_chatID, p) => {
  if (typeof p.workspace === "string" && p.workspace !== "") {
    setWorkspaceRoot(p.workspace);
  }
  setKiroSteeringDir(typeof p.kiro_steering === "string" ? p.kiro_steering : "");
  reconcileThinking(p);
  // OUTSIDE the reconcile's own gate on purpose: the inventory is workspace-global, so
  // it is not scoped by the chat filter and carries its own completeness flag, and an
  // early return inside the reconcile must not swallow it.
  adoptConnectRuns(p);
});

/** Reconcile every chat's `thinking` against the handshake's busy set, in BOTH directions while
 *  `busy_stated`: clear a latch the server does not confirm, adopt one no stream will re-announce
 *  (a reload replays no frames). Order-independent against `loadList`: the busy set itself is kept off the rows
 *  (`turn-liveness.ts`). */
function reconcileThinking(p: ConnectedPayload): void {
  stateHandshake(p.busy_stated, p.busy ?? [], p.busy_rev);
  // A scoped or over-cap list states nothing about omitted chats, and a withheld one names none, so
  // the flag gates both arms; each row a gap left owed re-reads its newest page instead.
  if (!p.busy_stated) {
    for (const s of getSessions()) {
      if (livenessOwed(s.id)) {
        void rereadLiveness(s.id);
      }
    }
    return;
  }
  const busy = new Set((p.busy ?? []).filter((b) => b.live).map((b) => b.chat));
  let cleared = 0;
  let adopted = 0;
  for (const s of getSessions()) {
    if (busy.has(s.id)) {
      // Over a live latch only the stamp moves (`store.ts` `setThinking`), so the previous turn's verdicts are
      // cleared once, on the transition.
      if (!isThinking(s.id)) {
        adopted++;
      }
      setThinking(s.id, true);
      continue;
    }
    if (!isThinking(s.id)) {
      continue;
    }
    // `busy` names a chat with a turn of its OWN in flight, so an omitted chat's
    // `thinking` is this client's memory of a stream the server does not confirm.
    clearTurnState(s.id);
    cleared++;
  }
  if (cleared > 0) {
    console.warn(
      `[connect] cleared ${String(cleared)} stale thinking latches the server does not confirm`,
    );
  }
  if (adopted > 0) {
    // Debug rather than warn: any reload while a chat is working reaches this, so it is the
    // ordinary case rather than a disagreement with the server.
    console.debug(`[connect] adopted ${String(adopted)} turns the server reports in flight`);
  }
}

onSSE("settings_updated", (_chatID, p) => {
  noteSettingsEvent(p);
  void syncSettings().then((s) => {
    // Null means the refetch failed or answered older settings; the local cache is a better
    // answer than inventing one, and the next frame or reload re-syncs.
    if (s === null) {
      return;
    }
    adoptRetention(s);
    restoreEffortDefaults(s.effort_defaults);
    loadDefaultModel();
    adoptLinkGuard(s);
    adoptInterruptDefault(s);
    adoptChatMessaging(s);
    setHookStatusShown(s.hook_status_shown);
    // The paints below take the settings as shown, so a click not yet committed stays painted; the
    // behaviour above takes the server's, so a write that then fails leaves nothing applied.
    const shown = settingsAsShown() ?? s;
    // A theme chosen on another device lands here. Safe against a loop: it is what the page shows,
    // so writing it back is no change (settings-state.changes).
    adoptThemeFromSettings(shown);
    // Re-seeds the controls on a second device; `adoptRetention` and the session-door reads carry the
    // effect.
    applyGeneralPanel(s, shown);
    applyPermissionsPanel(shown);
    applyAgentDirs(s);
  });
});

onSSE("engine_status", (_chatID, p) => {
  adoptEngineStatus(p);
});

// The catalog, the held runs and the run steps whose newest read missed ask again; each page re-asks its own.
onBus(BUS_ENGINE_READY, () => {
  rereadRefusedCatalog();
  rereadUnansweredRuns();
  rereadUnavailableSteps();
});

// A frame-delivery gap owes every chat a restatement and voids the composer's `thinking` latched before it; the
// connection's stated handshake that follows restates every chat, and an unstated one leaves each row to its page
// (`reconcileThinking`).
onBus(BUS_FRAME_GAP, ({ at }) => {
  const line = drawLivenessGap(at);
  let cleared = 0;
  for (const s of getSessions()) {
    if (thinkingBefore(s.id, line)) {
      clearTurnState(s.id, line);
      cleared++;
    }
  }
  if (cleared > 0) {
    console.warn(`[gap] cleared ${String(cleared)} thinking latches older than the gap`);
  }
});

// A row inserted while its chat is owed a restatement re-reads its page in the restating read's own slot.
registerOwedReread((id) => void rereadLiveness(id));

onBus(BUS_RECONCILE, ({ cause, signal }) => {
  // The hello's snapshot frames re-establish the docks, so nothing here touches them; and nothing
  // here may assert an outcome. Liveness moves only at a frame gap (BUS_FRAME_GAP).
  console.warn(`[reconcile:${cause}] re-reading the projection`);
  // No tab reconcile: app.ts re-reads the tab collection on this event. A failed list load leaves
  // rows the reconcile licensed dropping; `scheduleListRetry` decides whether the server failed.
  void loadList(signal).then((ok) => {
    if (!ok) {
      scheduleListRetry();
    }
  });
  // The catalog rides no frame, so a gap must re-read it.
  void fetchCatalog({ signal });
  // A gap may have swallowed an engine_status, and the next one comes only on a change.
  void reconcileEngineStatus(signal);
  // A gap may have swallowed a settings_updated: kiro-cli's saved efforts and default model ride no other frame.
  void syncSettings().then((s) => {
    if (s !== null) {
      restoreEffortDefaults(s.effort_defaults);
    }
  });
  loadDefaultModel();
  // Output the gap hid would make a held quiet clock overstate the silence; the rebuilt view seeds new ones.
  forgetAllTurnSilence();
  // The rail's `GET /api/chats/{id}/turns` carries no stamp, so its records are
  // invalidated by hand here; each chat re-reads its index at its next activation.
  invalidateTurnRails();
  // LAST: the active view's own gate reads the map the bind just cleared, so the
  // refresh it decides on is a real one.
  refreshActiveView();
});

/** The tag a request-shaped or steer item's banner carries, as its handler computed it: a
 *  request-shaped ask's `askTarget`, else the chat. */
function liveAskTag(evt: ServerEvent): string {
  const chatID = evt.chat_id ?? "";
  switch (evt.type) {
    case "permission_needed":
    case "elicitation_needed":
    case "user_input_needed":
      return pushTargetTag(askTarget(chatID, (evt.payload as SSEPayloads[typeof evt.type]).run_id));
    default:
      return pushTargetTag(chatTarget(chatID));
  }
}

// The pending set, WHOLE and possibly empty: replace, never merge (a row resolved elsewhere left no
// frame). Each item re-dispatches through the envelope door to the live handler.
onSSE("pending_snapshot", (_chatID, p) => {
  // Decoded first, so the set of chats the snapshot still names is known before
  // anything is dropped; a malformed item is reported and skipped, not fatal to the
  // frame.
  const items: ServerEvent[] = [];
  for (const item of p.items) {
    try {
      items.push(decodeEnvelope(item));
    } catch (e: unknown) {
      const msg = e instanceof Error ? e.message : String(e);
      console.error("sse: pending_snapshot item rejected:", msg);
    }
  }
  // Every chat, run or step-question banner the set does not name comes down, whether or not
  // this tab ever rendered the ask: the tab that slept through it is the one holding it. A run
  // the set names but marotte has not read this epoch keeps its step-question banners.
  const live = new Set<string>();
  const unread = new Set<string>();
  for (const evt of items) {
    if (evt.type !== "run_asks") {
      live.add(liveAskTag(evt));
      continue;
    }
    const run = evt.payload as RunAsksPayload;
    for (const a of run.asks) {
      live.add(pushTargetTag(runAskTarget(runAskPosition(run.workflow_id, a))));
    }
    if (!run.reachable) {
      unread.add(run.workflow_id);
    }
  }
  void closeNotificationsExcept(live, unread);
  for (const s of getSessions()) {
    dropDecisions(s.id);
    // FORGOTTEN, not promoted: the items below re-offer whatever KAS still buffers.
    forgetSteers(s.id);
  }
  // A run's own asks are keyed to `run:<workflowId>`, which is no chat and so has no
  // session row for the loop above to reach; a run step's dock rows likewise.
  dropRunDecisions();
  dropAllRunAsks();
  forgetAllStepSteers();
  // Thrown after every item ran, so the outer dispatch answers it and the set's stamp stays
  // unobserved: the inner dispatch caught the item's own throw.
  let threw = 0;
  for (const evt of items) {
    if (dispatch(evt)) {
      threw++;
    }
  }
  if (threw > 0) {
    throw new Error(`pending_snapshot: ${String(threw)} item handler(s) threw`);
  }
});

// The waiting-status set REPLACES every chat's agent status; a later `chat_status` re-sets a
// running chat's own.
onSSE("status_snapshot", (_chatID, p) => {
  const rows = new Map(p.rows.map((r) => [r.chat_id, r]));
  for (const s of getSessions()) {
    const row = rows.get(s.id);
    if (row === undefined) {
      setAgentStatus(s.id, "");
    } else {
      setAgentStatus(s.id, row.status);
    }
  }
});

// Views with a digest subject are answered by the adapter's digest right after; the active view of
// any other kind refreshes here.
onBus(BUS_PAGE_RESUMED, () => {
  refreshActiveView();
});

// No slash-command palette: of a session's commands only skills lack another door, and none is
// invocable, so skills live on the /docs Skills tab.

// compaction_started is advisory only: the dock's running row is the header's `compacting`, which survives a
// reload, and the durable record is the `compaction` ENTRY, appended where the compaction happened, which also
// marks the dock's rows (`handlers/entries.ts`).
onSSE("compaction_started", () => {
  // intentional no-op
});

// Mode switch echo: reflects an agent-initiated mode change so any UI
// reading current_mode_id stays current without waiting for the next
// chat_updated rebuild.
onSSE("mode_changed", (chatID, p) => {
  if (chatID === "") {
    return;
  }
  if (typeof p.mode_id !== "string" || p.mode_id === "") {
    return;
  }
  setCurrentMode(chatID, p.mode_id);
});
