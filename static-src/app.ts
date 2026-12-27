// App wiring: construction, injection, `applyRoute` (the switch over every route kind,
// reaching most surfaces) and the pre-session catalog fetch, the one place that sees the
// endpoint and the model list's Retry. Boot is `boot.ts`, whoami is `identity.ts`.
// The server is the source of truth: a prompt posts a command and SSE drives rendering.

import type { InterruptMode } from "./wire/types.gen.js";
import { getActiveId, getSessions, watchActiveId } from "./store.js";
import { effect, signal } from "@cplieger/reactive";
import { mountLiveRegions } from "./legacy-ui/announce.js";
import { dispatch, onBus, onSSE, BUS_TAB_CHANGED, BUS_RECONCILE } from "./bus.js";
import { findGlyph } from "./icons.js";
import { iconEl } from "./icon-el.js";
import { $, queryEl } from "./dom.js";
import { initSidebarSwipe } from "./platform.js";
import { initShellViewport } from "./shell-viewport.js";
import { publishViewportInsets } from "./viewport-frame.js";
import { initPointerTier } from "./pointer-tier.js";
import { initPointerModeToggle, revealPointerModeToggle } from "./pointer-mode.js";
import { initClockSetting } from "./clock-setting.js";
import { initPageTitleFit } from "./page-title.js";
import { initRolePicker } from "./role-picker.js";
import { initProfilePill } from "./profile-pill.js";
import * as sse from "./sse-adapter.js";
import { installMirrors } from "./subjects/mirror.js";
import { holdSubject } from "./subjects/hold.js";
import { initUI, renderIdentity } from "./settings.js";
import { initPostAuth, onTransportStatus, startBoot } from "./boot.js";
import { resolveIdentity } from "./identity.js";
import { adoptSignInHealth } from "./signin-health.js";
import { fetchCatalog } from "./session-catalog.js";
import {
  setOnEmpty,
  activeChatRef,
  registerTabNotice,
  registerCloseGate,
  setChatSettledProbe,
  toggleDocsView,
} from "./tabs.js";
import { chatNotice } from "./notice-subject.js";
import { applyRoute } from "./route-apply.js";
import { markBootDone, viewShown } from "./view-swap.js";
import { ingestTabsChanged, listTabs, removePendingFor } from "./tabs-sync.js";
import { setParkedViewExemption } from "./messages.js";
import { onPopState } from "./router.js";
import type { Route } from "./route-path.js";
import { initEmptyChatLogo } from "./empty-chat-logo.js";
import { initBotSetup } from "./bot-setup.js";
import { initBotPill } from "./bot-pill.js";
import { initBotPauseButton } from "./bot-pause.js";
import { initBotAdvanced } from "./bot-advanced.js";
import { refreshRuntimeLine } from "./status.js";
import { initShellPanel, revealShellKeys } from "./shell.js";
import { focusComposerOnTyping } from "./composer-type-ahead.js";
import { initSidebarResize } from "./sidebar-resize.js";
import { hideLoginModal, initLoginModal } from "./modals.js";
import { initEditor } from "./editor-core.js";
import {
  activateFile,
  closeEditorFile,
  moveEditorFile,
  refreshEditorFile,
} from "./editor-openers.js";
import { registerTabOpeners } from "./tab-materialize.js";
import { showRun, refreshRun } from "./run-view.js";
import { showSubagent, refreshSubagent } from "./subagent-view.js";
import { openFileOrPage } from "./navigate.js";
import { initAttachmentPillCallbacks } from "./attachment-pill.js";
import { initLinkifyCallbacks } from "./linkify.js";
import { setPreviewOpener } from "./preview-card.js";
import { openWebPreview } from "./web-open.js";
import { initFileBrowser } from "./files.js";
import { initFilePicker, openFilePicker } from "./files-picker.js";
import { initChatAttach } from "./files-drop.js";
import { initTaskListPill } from "./task-list.js";
import { initAttention } from "./attention.js";
import { initTerminalStream } from "./terminal-stream.js";
import { initTooltips } from "./tooltip.js";
import { guardBackspaceChars } from "./backspace-char.js";
import { initHistorySection } from "./history-section.js";
import { initRunsSection } from "./runs-section.js";
import { initNewBotControl, initNewChatControl } from "./new-chat-control.js";
import { initKeyboardShortcuts } from "./keys.js";
import { openShortcutsSheet } from "./shortcuts.js";
import {
  handleFindKey,
  toggleFindForActiveTab,
  findAffordanceForActiveTab,
} from "./find-dispatch.js";
import { handleFilesTypeAhead } from "./files-search.js";
import {
  createBotSession,
  createSession,
  sendPrompt,
  installStoreSubscribers,
  selectChat,
  showChatView,
  cancelActiveTurn,
  refreshChatView,
  startChatPage,
  showBlankLoadFailure,
  closeChatTab,
  chatTabDot,
} from "./chat.js";
import { initModelSwitcher } from "./model-switcher.js";
import { collapseAll, makeExpandable, placeOpenCard } from "./pill-expand.js";
import { initContextCard } from "./context-card.js";
import { loadAccountUsage } from "./account-usage.js";
import { initPromptInput, sendComposer } from "./prompt-input.js";
import { browserSpeechPlatform, createDictation } from "./dictation.js";
import { rewindLatest } from "./typed-commands.js";
import { initComposerState } from "./composer-state.js";
import { mountComposerSource } from "./composer-source.js";
import { initSlashMenu } from "./slash-menu.js";
import { stagedAttachment } from "./attachments.js";
import { initPendingSteers } from "./pending-steers.js";
import { initRunBar } from "./run-bar.js";
import { mountCodeIndexStatus } from "./code-index-status.js";
import { mountJobsTracker } from "./jobs-tracker.js";
import { mountHoldingArea } from "./holding-area.js";
import { initChatOptions } from "./chat-options.js";
import { watchPillRow } from "./pill-row-fit.js";
import { initSelectionQuote } from "./selection-quote.js";
import { mountDecisionDock } from "./decision-dock.js";

// Explicit: the transport reports over the bus, so this import is the only thing loading
// the failure toast's subscription.
import "./failure-notice.js";
import "./handlers/chat.js";
import "./handlers/entries.js";
import "./handlers/turn.js";
import "./handlers/system.js";
import "./handlers/open-external-url.js";
import "./handlers/safety.js";
import "./handlers/knowledge-indexing.js";
import "./handlers/run.js";
import "./handlers/notification.js";
import { installRunDotSubscriber } from "./run-dots.js";
import { installSubagentDotSubscriber } from "./subagent-dots.js";
import { installChildLogSubscriber } from "./subagent-log.js";
import { installChatRunDotSubscriber } from "./chat-run-dots.js";
import { installNotifyAskGesture } from "./notify.js";
import { installPageView } from "./page-view.js";
import { chatSettled } from "./chat-settled.js";
import { confirmBusyClose } from "./close-busy.js";
import "./handlers/steer.js";
import "./handlers/system-notice.js";
import { initPushMessages } from "./handlers/push-message.js";
import { registerNotificationOpener } from "./notification-open.js";
import { initLaunchQueue } from "./share-target.js";
import { copyClipboard } from "./actions/messages.js";
import { setCopyCallback } from "./code-blocks.js";
import { installLinkGuard, setLinkCopyCallback } from "./link-guard.js";
import { registerCleanup, subscribeToActions } from "./actions/index.js";
import { initActions } from "./actions/boot.js";
import { initBeatPhase } from "./beat-phase.js";
import { checkingBuild } from "./build-check.js";

// Init

function init(): void {
  // FIRST: `data-pointer` on <html> decides every control height, hit target and icon size.
  // This re-applies what prepaint.js set (the only apply when it failed); the reveal is
  // registered here so a coarse pointer arriving during boot is not missed.
  initPointerTier({
    onCoarseSeen: () => {
      revealPointerModeToggle();
      revealShellKeys();
    },
  });
  initPointerModeToggle();

  // Before anything can announce: `announce()` drops a message when no region is mounted.
  mountLiveRegions(document.body);
  initClockSetting();

  // AFTER the tier, which sizes the bar's action buttons this fit measures against.
  initPageTitleFit();

  initActions();

  // Before anything can paint a dot: the listener has to be up when the first
  // `vk-dot-beat` starts, or that dot keeps the 0ms fallback and beats out of step.
  initBeatPhase();

  registerTabNotice((subject, name, message, level) => {
    chatNotice(subject, message, level, name);
  });

  // The tab factory's injected half: these openers call `materializeTab` themselves, so
  // registering here keeps the factory out of a cycle.
  registerTabOpeners({
    chat: {
      select: selectChat,
      show: showChatView,
      prefetch: startChatPage,
      refresh: refreshChatView,
      loadFailed: showBlankLoadFailure,
      close: closeChatTab,
      dot: chatTabDot,
    },
    editor: {
      show: activateFile,
      refresh: refreshEditorFile,
      close: closeEditorFile,
      move: moveEditorFile,
    },
    run: {
      // `parentless` comes from the run store's record of the launching chat. No `cancel`: a
      // run tab is a VIEW, so its × stops nothing.
      show: (workflowID) => {
        showRun(workflowID);
      },
      refresh: refreshRun,
    },
    // No close half for the same reason: a subagent page is a projection of blocks the
    // chat store owns, so it starts nothing and can stop nothing.
    subagent: {
      show: showSubagent,
      refresh: (chatID, _subtaskID, signal) => {
        refreshSubagent(chatID, signal);
      },
    },
    // Lazily imported: the page module carries the markdown renderer and the task
    // tree, and a session that never opens a spec tab should not pay for either.
    spec: {
      show: (dir) => {
        void import("./spec-view.js").then((m) => {
          m.showSpec(dir);
        });
      },
      refresh: (dir) => {
        void import("./spec-view.js").then((m) => {
          m.refreshSpec(dir);
        });
      },
    },
  });

  setOnEmpty(() => {
    // DETACHED deliberately: this is a notification slot that must not mutate the
    // store it was called from, and nothing here reads the new chat's id.
    void createSession();
  });

  // The tab projection's SYNC half, fed here so its version rules are testable without a
  // transport: every `tabs_changed` frame in ARRIVAL order (the handler must not fan out),
  // and a whole RECONCILE, where the delta stream cannot be trusted.
  onSSE("tabs_changed", (_chatID, p) => {
    ingestTabsChanged(p);
  });
  onBus(BUS_RECONCILE, ({ signal }) => {
    void listTabs(signal);
  });
  installMirrors();
  holdShellSubjects();

  sse.init(checkingBuild(dispatch), onTransportStatus);

  installStoreSubscribers();

  // After installStoreSubscribers: both write tab state, and the effect's sweep paints a run
  // tab the boot restore opens later.
  installRunDotSubscriber();

  // The same dot for a SUBAGENT's row. Here for the reason above: an effect running at
  // import would paint against a strip that has not been restored yet.
  installSubagentDotSubscriber();
  installChildLogSubscriber();

  // The WORKFLOW mark on a CHAT's row, for a run that outlives its turn. These three first
  // passes see an empty projection and repaint on the tab restore's bump.
  installChatRunDotSubscriber();

  // The one predicate both out-of-page cue paths ask, injected because `chat-settled.ts`'s
  // stores reach back into the tab projection. Before initAttention, for its first pass.
  setChatSettledProbe(chatSettled);
  // What the server's notice ledger reads to pick the one page per profile that shows a notice.
  registerCleanup(installPageView());

  registerCloseGate(confirmBusyClose);
  // A refused close unparks the view it parked, with its scroll.
  setParkedViewExemption((chatID) => removePendingFor("chat", chatID));

  // A cue that could not notify arms this; the reader's next click raises the browser
  // prompt, which needs a gesture.
  registerCleanup(installNotifyAskGesture());

  // The out-of-page attention surfaces, folded from the chat tabs' dots. Before any tab
  // is opened, because it captures the served <title> as its base.
  initAttention();

  // No per-session model feed: /api/config-template is the one catalog feed, and the server
  // prefers a live session's report over the template.

  setupInput();
  initUI();
  initShellPanel();
  initSidebarResize();
  setCopyCallback((text) => void copyClipboard.dispatch(text, { silent: true }));
  // Not silent: the toast is the only confirmation a withheld link's click gets.
  setLinkCopyCallback((url) => void copyClipboard.dispatch(url));
  installLinkGuard();
  initEditor();
  initFileBrowser();
  initFilePicker();
  initChatAttach();
  // One opener for BOTH pill homes. Injected because attachment-pill.ts is a leaf and
  // one of its consumers is a pure `fundamentals/` view.
  initAttachmentPillCallbacks({ open: openFileOrPage });
  // Injected one rung out: markdown reaches linkify and `editor-markdown` reaches markdown,
  // so linkify importing the opener closed a ring.
  initLinkifyCallbacks({ open: openFileOrPage });
  setPreviewOpener(openWebPreview);
  initTaskListPill();
  // Through the same dispatcher as Ctrl-F, so the two cannot mean different things. A
  // direct find-in-chat call made this a dead control on /files and /file/{path}.
  $.findBtn.addEventListener("click", () => {
    toggleFindForActiveTab();
  });
  // …and it collapses where it has no destination (`is-collapsed`: `.hidden` cannot animate
  // out). Its glyph comes from the box's own producer, so the button cannot promise a
  // search and open a filter. Run inside an `effect`; the bus covers the tab switch.
  const syncFindAffordance = (): void => {
    const { available, kind } = findAffordanceForActiveTab();
    $.findBtn.classList.toggle("is-collapsed", !available);
    if (!available) {
      // Nothing to repaint: the control is on its way out, and swapping its glyph
      // mid-fade would be a second thing moving.
      return;
    }
    const verb = kind === "search" ? "Search" : "Filter";
    $.findBtn.replaceChildren(iconEl(findGlyph(kind)));
    $.findBtn.setAttribute("aria-label", verb);
    $.findBtn.setAttribute("data-tooltip", `${verb} (Ctrl+F)`);
  };
  effect(() => {
    syncFindAffordance();
  });
  onBus(BUS_TAB_CHANGED, syncFindAffordance);
  $.docsBtn.addEventListener("click", () => {
    void toggleDocsView();
  });
  initRunsSection();
  initHistorySection();
  initTerminalStream();
  initTooltips();
  guardBackspaceChars();
  initLoginModal(onLoginSuccess);
  initSidebarSwipe($.chatArea, $.sidebar);
  initShellViewport();
  publishViewportInsets();
  initKeyboardShortcuts({
    newChat: () => {
      // DETACHED: closing the sidebar is independent of whether the chat lands, and
      // awaiting would delay it behind a round trip for no gain.
      void createSession();
      $.sidebar.classList.remove("open");
    },
    toggleShell: () => {
      $.shellBtn.click();
    },
    toggleFiles: () => {
      $.filesBtn.click();
    },
    toggleGit: () => {
      $.gitBtn.click();
    },
    toggleSettings: () => {
      $.settingsBtn.click();
    },
    sendMessage: () => {
      sendComposer();
    },
    showShortcuts: openShortcutsSheet,
  });

  // Find (Ctrl-F / Cmd-F), scoped by the ACTIVE TAB. Capture phase to pre-empt the native
  // find; ONE listener, so the chord has one meaning.
  document.addEventListener("keydown", handleFindKey, true);
  document.addEventListener("keydown", focusComposerOnTyping);
  document.addEventListener("keydown", handleFilesTypeAhead);

  // Live-log every action error to the console regardless of toast policy, so a
  // suppressed-toast action is still visible in DevTools.
  subscribeToActions((inst) => {
    if (inst.status !== "error" || inst.error === undefined) {
      return;
    }
    const meta: string[] = [];
    if (inst.completedAt !== undefined) {
      meta.push(`${String(inst.completedAt - inst.startedAt)}ms`);
    }
    if (inst.attempts !== undefined && inst.attempts > 1) {
      meta.push(`${String(inst.attempts)} attempts`);
    }
    if (inst.error.status !== undefined) {
      meta.push(`HTTP ${String(inst.error.status)}`);
    }
    if (inst.error.code !== undefined) {
      meta.push(inst.error.code);
    }
    console.error(
      `[action] ${inst.name} failed (${meta.join(", ")}): ${inst.error.message}`,
      inst.error,
    );
  });

  // Unconditional: an active SW with a fetch handler is a PWA install-criteria requirement.
  // register() is idempotent.
  if ("serviceWorker" in navigator) {
    void navigator.serviceWorker.register("/sw.js").catch((err: unknown) => {
      console.warn("sw: registration failed", err);
    });
  }
  // A notification click is an OPEN INTENT (`deeplink`). Before initPushMessages, which
  // installs the message listener, or a click in between would throw.
  registerNotificationOpener((route) => {
    void applyRoute(route);
  });
  // The other half of the push channel: the worker posts here to route a notification
  // click and to toast a push that arrived while this page was focused.
  initPushMessages(adoptPushTag);
  // The presence tag derives from the push subscription's endpoint, ready only later, so
  // the stream reconnects once if the persisted tag differs.
  adoptPushTag();
  // A relaunch FOCUSES this window (manifest launch_handler), so a shortcut's or share's URL
  // arrives only in the launch queue, which delivers as soon as a consumer exists.
  initLaunchQueue();

  void startBoot({ applyRoute });
}

/**
 * Hand the profile's push subscription to the stream so its tag matches the server's
 * derivation. Best-effort: without one the tag stays.
 */
function adoptPushTag(): void {
  if (!("serviceWorker" in navigator)) {
    return;
  }
  navigator.serviceWorker.ready
    .then((reg) => reg.pushManager.getSubscription())
    .then((sub) => sse.adoptPushSubscription(sub))
    .catch((err: unknown) => {
      console.debug("sse: push subscription not adopted for the presence tag", err);
    });
}

function onLoginSuccess(): void {
  hideLoginModal();
  // The post-auth fan-out the signed-out boot held back; guarded, so a repeat is a no-op.
  initPostAuth();
  void resolveIdentity().then((v) => {
    // Only signed_in writes the row: a whoami timeout right after a login must not blank the
    // sidebar and read as a sign-out.
    if (v.state === "signed_in") {
      renderIdentity(v);
    }
    if (v.health) {
      adoptSignInHealth(v.health);
    }
  });
  // RESETS a live boot loop rather than being refused by it: a login is exactly the new
  // information that may have fixed the read.
  void fetchCatalog({ reset: true });
  if (getSessions().length === 0) {
    // DETACHED: nothing below reads it, and `markBootDone()` must not wait on a round
    // trip — it only flips the flag that lets view swaps animate.
    void createSession();
  }
  // The unauthenticated boot path returns before applyInitialRoute(), so flip the boot
  // flag here too.
  markBootDone();
}

// Input handling

function setupInput(): void {
  // Two peers meeting on one element: prompt-input owns behaviour, composer-state per-chat
  // state. Wired here because wiring from prompt-input closes an import cycle.
  initComposerState();
  registerCleanup(mountComposerSource($.composerSource));
  // Before initPromptInput: its capture listener must see Enter first.
  initSlashMenu(() => {
    openFilePicker();
  });
  initPromptInput(
    (text: string, mode: InterruptMode) => {
      // The PROJECTION's active subject, not the store pointer: optimistic closes leave a closed
      // chat's row until confirmed, and the empty state must create rather than send into it.
      if (activeChatRef() === "") {
        // DETACHED, and the prompt rides INSIDE the create: `createSession(text)` sends
        // once the chat exists, so nothing here needs the id.
        void createSession(text);
        return undefined;
      }
      return sendPrompt(text, mode);
    },
    cancelActiveTurn,
    stagedAttachment,
    () => {
      if (getActiveId() !== "") {
        rewindLatest(getActiveId());
      }
    },
    createDictation(browserSpeechPlatform(), $.promptInput),
  );

  initNewChatControl($.newChatBtn, () => {
    // Detached: closing the sidebar does not depend on the chat.
    void createSession();
    $.sidebar.classList.remove("open");
  });
  initNewBotControl($.newBotBtn, $.sidebar, createBotSession);
  $.menuToggle.addEventListener("click", () => $.sidebar.classList.toggle("open"));
  $.sidebarClose.addEventListener("click", () => {
    $.sidebar.classList.remove("open");
  });

  // The model switcher owns its button click, popover, queue and outside-click dismissal.
  initModelSwitcher(() => fetchCatalog());
  initEmptyChatLogo();
  initBotSetup();
  initBotAdvanced(() => fetchCatalog());
  // The role picker owns the prompt-bar role pill (expand, list, selection).
  initRolePicker(() => {
    void fetchCatalog();
  });
  initBotPill();
  initBotPauseButton();
  initProfilePill();
  // Queued-prompt chips (pending sends buffered while a turn is in flight).
  initPendingSteers();
  // The composer band's live-run rows; a pure projection of the run store.
  initRunBar();
  mountHoldingArea($.holdingArea);
  initChatOptions();
  const pillRow = queryEl<HTMLElement>(".prompt-pills");
  if (pillRow !== null) {
    watchPillRow(pillRow, collapseAll, placeOpenCard);
  }
  initSelectionQuote();
  // The interaction dock takes its host as an argument so a future run tab's bottom bar
  // can host one too.
  mountDecisionDock($.decisionDock);

  initContextCard();
  mountCodeIndexStatus();
  mountJobsTracker();
  // Lazily on open (usage changes slowly and may be rate-limited); the agent-runtime line
  // re-probes /healthz too. `haspopup: "dialog"`: a status panel with one link, not a menu.
  makeExpandable($.accountBtn, $.statusCard, {
    haspopup: "dialog",
    onExpand: () => {
      loadAccountUsage();
      void refreshRuntimeLine();
    },
  });
}

// URL routing

onPopState((route: Route) => {
  void applyRoute(route, "history");
});

document.addEventListener("DOMContentLoaded", init);

/** The sidebar draws the tab strip, the chat list's names and the tab dots on every page; the chat
 *  view draws the active chat, its live turn and the decision dock. The run store reads the live
 *  runs on every page (the ask sweep, the busy close, the chat dots), so `runs` is held before the
 *  stream starts and its connect frame lands in the held mirror. */
function holdShellSubjects(): void {
  const sidebar = signal(true);
  holdSubject("tabs", "", sidebar);
  holdSubject("chats", "", sidebar);
  holdSubject("status", "", sidebar);
  holdSubject("runs", "", sidebar);
  const chatView = viewShown("chat-view");
  holdSubject("pending", "", chatView);
  let release: (() => void) | null = null;
  effect(() => {
    const id = watchActiveId();
    release?.();
    release = id === "" ? null : holdSubject("chat", id, chatView);
  });
}
