// A server notification about `target`, as internal/notice would send it. Kind defaults to the
// permission floor, which no per-kind switch can mute.

import type { PushTarget } from "../push-subject.js";
import type { NotificationPayload, PushKind } from "../wire/types.gen.js";

let minted = 0;

export function noticeFor(
  target: PushTarget,
  body: string,
  kind: PushKind = "permission",
  title = "A chat",
): NotificationPayload {
  // A fresh id per call: a page shows one notice id once, and each call is a new notice.
  const id = `notice-${String(++minted)}`;
  const raised_at = Date.now();
  switch (target.kind) {
    case "chat":
      return { id, chat_id: target.chatID, kind, title, body, raised_at };
    case "bot_setup":
      return { id, subject: `bot_setup:${target.chatID}`, kind, title, body, raised_at };
    case "run":
      return { id, subject: `run:${target.workflowID}`, kind, title, body, raised_at };
    case "run_ask":
      return { id, subject: `runask:${target.position}`, kind, title, body, raised_at };
    case "pr":
      return { id, subject: `pr:${target.identity}`, kind, title, body, raised_at };
    case "workspace":
      return { id, kind, title, body, raised_at };
  }
}
