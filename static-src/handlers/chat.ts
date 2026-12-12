// SSE handlers for chat lifecycle: create, update, delete.

import { onSSE } from "../bus.js";
import { upsertHeader, removeChat, getActiveId, setAgentStatus, forgetLiveness } from "../store.js";
import { noteHeaderFrame } from "../header-frames.js";
import { dropDecisions } from "../decision-dock.js";
import { dropComposerState, adoptRemoteComposerState, takeResentDraft } from "../composer-state.js";
import { parseRoute } from "../route-path.js";
import { replaceRoute } from "../router.js";
import { noteTangentMerged, noteTangentMergeFailed, reconcileMerges } from "../tangent-merge.js";
import { forgetDeletedChat } from "../submit.js";
import { forgetTurnSilence } from "../silence.js";
import { clearLiveAppCalls, forgetAppCalls } from "../app-calls.js";

// Defensive `=== undefined` guards: the wire decoder marks payloads
// non-nullable but the test suite (and a malformed frame at runtime)
// can hand us undefined, so the lint reads every check as dead.
/* eslint-disable @typescript-eslint/no-unnecessary-condition */

// There is no adoptHeader wrapper any more: the chat id is the server's from
// the moment the chat exists, so the ordinary openTab emit covers it.

onSSE("chat_created", (_chatID, header) => {
  if (header === undefined) {
    return;
  }
  noteHeaderFrame(header.id);
  upsertHeader(header);
  // `applyInitialRoute` canonicalizes an active chat, so this covers a chat becoming active while
  // the route is still "/" (e.g. created on another device). Never hijack a reader who navigated away.
  const route = parseRoute(location.pathname, location.hash);
  if (header.id === getActiveId() && route.kind === "chat" && route.id === "") {
    replaceRoute({ kind: "chat", id: header.id });
  }
});

onSSE("chat_updated", (_chatID, header) => {
  if (header === undefined) {
    return;
  }
  noteHeaderFrame(header.id);
  upsertHeader(header);
});

// Lets an idle device converge on a draft written elsewhere. The local map is authoritative for
// the chat on screen, so the live chat is ignored (adoptRemoteComposerState).
onSSE("draft_changed", (chatID, p) => {
  if (chatID === "" || p === undefined) {
    return;
  }
  if (p.taken !== undefined && p.taken !== "") {
    takeResentDraft(chatID, p.taken);
  }
  adoptRemoteComposerState(chatID, p.text ?? "", p.attachments ?? [], p.source ?? "");
});

// chat_status: the agent's self-declared activity. Ephemeral — cleared on
// the next prompt send and on a transport gap, never persisted.
onSSE("chat_status", (chatID, p) => {
  if (chatID === "" || p === undefined) {
    return;
  }
  setAgentStatus(chatID, p.status ?? "");
});

onSSE("chat_deleted", (_chatID, p) => {
  if (p === undefined || typeof p.id !== "string" || p.id === "") {
    return;
  }
  // No tab close: the membership coordinator closes a deleted chat's tabs under the delete's lock.
  // The per-chat cleanups below are keyed by chat id, outlive the tab, and are idempotent.
  dropDecisions(p.id);
  dropComposerState(p.id);
  forgetDeletedChat(p.id);
  forgetTurnSilence(p.id);
  forgetLiveness(p.id);
  forgetAppCalls(p.id);
  removeChat(p.id);
  // Drop the chat's in-memory banner entries; persisted dismissals are not
  // pruned here since only the BannerEntry DOM objects need dropping.
  void import("../banner-stack.js").then(
    (m) => {
      m.clearBannersForChat(p.id);
    },
    (e: unknown) => {
      console.warn("[handlers/chat] clearBannersForChat import failed", e);
    },
  );
});

onSSE("tangent_merged", (_chatID, p) => {
  if (p !== undefined) {
    noteTangentMerged(p.op_id, p.parent_chat_id);
  }
});

onSSE("error", (_chatID, p) => {
  if (p?.code === "tangent_merge_failed") {
    noteTangentMergeFailed(p.op_id, p.message);
  }
});

onSSE("connected", () => {
  reconcileMerges();
  clearLiveAppCalls();
});
