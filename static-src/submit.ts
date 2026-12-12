// What pressing Send means: one prompt POST, and the server's run order decides where it goes (it
// starts, steers into the running turn, or queues behind the turn that runs). The dock
// and the composer draw the answer's `run`, so every device shows the same order.

import { sendPromptTo } from "./chat-commands.js";
import { handleTypedCommand, terminalCommandRefusal } from "./typed-commands.js";
import { newMessageID } from "./transport.js";
import {
  takeAttachments,
  hasAttachments,
  addAttachmentTo,
  attachmentGeneration,
  type AttachedFile,
} from "./attachments.js";
import { hasMessage, hasQueued } from "./store.js";
import { clearAgentDown, reportSendRefused } from "./send-state.js";
import { giveBackComposerText } from "./composer-state.js";
import { isSendable } from "./composer-value.js";
import { invokesCatalogCommand, leadsWithCatalogCommand } from "./slash-menu.js";
import { carriesContextMention } from "./context-mentions.js";
import { chatNotice } from "./notice-subject.js";
import { interruptDefault } from "./interrupt-default.js";
import type { InterruptMode } from "./wire/types.gen.js";

export type SubmitResult = "sent" | "steered" | "queued" | "held" | "failed";

/** The notice for 409 "resent". */
const RESENT_NOTICE = "This message was already sent again once the sign-in came back.";

/** The send-error face for 409 "starting": holder-neutral (a rewind holder is not "starting"). The
 *  next Send retries and clears it. */
const STARTING_FACE = "The chat is busy right now.";

/** The 409 reason:"chat_not_found" face: the chat was deleted underneath the send. */
const GONE_FACE = "This chat no longer exists, so the message was not sent.";

/** The 409 reason:"chat_closed" face: the chat was closed, so the send did not run. */
const CLOSED_FACE = "This chat was closed, so the message was not sent.";

/** The 409 reason:"full" face: the queue holds as many messages as it takes. */
const FULL_FACE = "The queue is full until a queued message is sent.";

/** Each chat's last failed TYPED attempt, so a retry of the same text and files reuses its message id:
 *  `hasMessage` reads the id (`turn_open`'s `prompt.id`) to tell a taken send from a refused one,
 *  so a fresh id would hand the text back twice. Per chat, because drafts are; only a typed send
 *  on that chat writes or clears its record, and the chat's deletion drops it. */
const typedRetries = new Map<string, { text: string; paths: string; messageID: string }>();

/** The typed sends still in flight, by chat, so a deletion can reach them; each leaves when it
 *  settles. Not store presence: a tab close removes the store row too, and a closed chat keeps
 *  its retry record. */
const inFlightTyped = new Map<string, Set<TypedSend>>();

/** The attachment paths a submission carries, as the server's fingerprint compares them. */
function pathsOf(attachments: readonly AttachedFile[]): string {
  return JSON.stringify(attachments.map((a) => a.path));
}

/** The id to send under: the failed attempt's when this is a retry of it, one id naming one submission. */
function messageIDFor(chatID: string, text: string, attachments: readonly AttachedFile[]): string {
  const failed = typedRetries.get(chatID);
  return failed?.text === text && failed.paths === pathsOf(attachments)
    ? failed.messageID
    : newMessageID();
}

/** The server deleted `chatID`: drop its retry record and mark its in-flight sends so their
 *  failures restore nothing. A tab close must not call this: a reopened chat retries an
 *  uncertain send under its original id. */
export function forgetDeletedChat(chatID: string): void {
  for (const send of inFlightTyped.get(chatID) ?? []) {
    send.deleted = true;
  }
  typedRetries.delete(chatID);
}

/** The message ids of this chat's typed sends still in flight: a close names them, since the
 *  server may have admitted one whose turn has not opened here yet. */
export function inFlightMessageIDs(chatID: string): string[] {
  return [...(inFlightTyped.get(chatID) ?? [])].map((s) => s.messageID);
}

/** Runs `send` registered as in flight, so a deletion meanwhile reaches it. */
async function whileInFlight(
  send: TypedSend,
  run: (send: TypedSend) => Promise<SubmitResult>,
): Promise<SubmitResult> {
  const sends = inFlightTyped.get(send.chatID) ?? new Set<TypedSend>();
  inFlightTyped.set(send.chatID, sends.add(send));
  try {
    return await run(send);
  } finally {
    sends.delete(send);
    if (sends.size === 0) {
      inFlightTyped.delete(send.chatID);
    }
  }
}

/** A send reached the server: a typed one supersedes its chat's retry record. */
function settled(send: Send): void {
  if (send.kind === "typed") {
    typedRetries.delete(send.chatID);
  }
}

/** Sends one prompt; the server places it. A hard failure restores text and attachments under the
 *  same message id. `opts.attachments` is for a send not drawn from the live composer: it is sent in
 *  place of the pill row, which is left untouched. `opts.interrupt` is what the send does beside a
 *  running turn, the face it was pressed on; without it the instance's setting decides. */
export async function submitPrompt(
  chatID: string,
  text: string,
  opts: { attachments?: readonly AttachedFile[]; interrupt?: InterruptMode } = {},
): Promise<SubmitResult> {
  const named = opts.attachments;
  if (
    chatID === "" ||
    !isSendable(text, named === undefined ? hasAttachments() : named.length > 0)
  ) {
    return "failed";
  }
  // A new attempt IS the retry, so a stale "no agent" verdict goes now (nothing on the failure path
  // clears it). Toasts stay: they report what happened. Ahead of typed commands: a command is an attempt.
  clearAgentDown();
  // Typed commands marotte owns are intercepted BEFORE anything else: before the
  // attachments are taken and before a message id is minted. A command is not a
  // prompt, so it must not consume an attachment or leave a user bubble behind.
  if (handleTypedCommand(chatID, text)) {
    return "sent";
  }
  const refusal = leadsWithCatalogCommand(chatID, text) ? null : terminalCommandRefusal(text);
  if (refusal !== null) {
    chatNotice(chatID, refusal.notice);
    return refusal.keepText ? holdText(chatID, text) : "sent";
  }
  const attachments = named ?? takeAttachments();
  const send: TypedSend = {
    kind: "typed",
    chatID,
    text,
    messageID: messageIDFor(chatID, text, attachments),
    attachments,
    // Read BEFORE the await: this is the attachment state the send is taking with
    // it, and recordFailure hands the token back so a restore into a state that was
    // dropped meanwhile (the chat was closed) is refused rather than recreating it.
    attachGen: attachmentGeneration(chatID),
    ...(opts.interrupt !== undefined ? { interrupt: opts.interrupt } : {}),
    deleted: false,
  };
  return whileInFlight(send, post);
}

/** Hands `text` back to the composer once its own clear, after submitPrompt's synchronous
 *  prefix, has run. */
async function holdText(chatID: string, text: string): Promise<"held"> {
  await Promise.resolve();
  giveBackComposerText(chatID, text);
  return "held";
}

/** Sends a message marotte writes on the user's behalf, labelled `displayText` in the transcript;
 *  the server never steers a labelled send. No composer is involved: no typed command, no
 *  attachment, nothing restored on failure. */
export function submitLabelled(
  chatID: string,
  text: string,
  displayText: string,
): Promise<SubmitResult> {
  if (chatID === "" || text === "") {
    return Promise.resolve("failed");
  }
  return post({ kind: "labelled", chatID, text, messageID: newMessageID(), displayText });
}

/** One send's inputs, carried unchanged through every conversion. Only a typed send came from
 *  the composer, so only it owns a retry record and gets its words back on failure. */
type Send = TypedSend | LabelledSend;

interface TypedSend {
  readonly kind: "typed";
  readonly chatID: string;
  readonly text: string;
  readonly messageID: string;
  readonly attachments: readonly AttachedFile[];
  readonly attachGen: number;
  readonly interrupt?: InterruptMode;
  /** The server deleted the chat while this send was in flight (`forgetDeletedChat`). */
  deleted: boolean;
}

interface LabelledSend {
  readonly kind: "labelled";
  readonly chatID: string;
  readonly text: string;
  readonly messageID: string;
  readonly displayText: string;
}

/** Why `text`, sent to `chatID`, can only be sent as a prompt, or null. A saved prompt, a steering command and a
 *  context reference are resolved only by a new turn, so the POST says so (`prompt_only`) and the
 *  server refuses to steer it; a queued row is its own turn, so it may queue. */
function promptOnlyReason(chatID: string, text: string): string | null {
  if (invokesCatalogCommand(chatID, text)) {
    return `A steer cannot run that command. ${queueHint()}`;
  }
  if (carriesContextMention(text)) {
    return `A steer cannot carry context references. ${queueHint()}`;
  }
  return null;
}

/** Points a steer refusal at the composer's Queue: the icon half beside Steer, or the default half when Queue is the
 *  default and the refused send came from Steer instead. */
function queueHint(): string {
  const press =
    interruptDefault.peek() === "queue" ? "Press Queue" : "Press Queue instead, beside Steer,";
  return `${press} to queue it, or send it when the turn ends.`;
}

/** Post the send once and fold the answer: a placed message is settled, a refusal keeps the text
 *  and says why. */
async function post(send: Send): Promise<SubmitResult> {
  const { chatID, text, messageID } = send;
  const reason = send.kind === "typed" ? promptOnlyReason(chatID, text) : null;
  const result = await sendPromptTo(chatID, text, {
    messageID,
    ...extras(send),
    ...(reason !== null ? { promptOnly: true } : {}),
    ...(send.kind === "typed" && send.interrupt !== undefined
      ? { interruptMode: send.interrupt }
      : {}),
  });
  if (typeof result === "object") {
    // A Bot not created yet, or closed, takes no message: the text goes back.
    recordFailure(send);
    reportSendRefused(result.words, { retry: false });
    return "failed";
  }
  switch (result) {
    case "sent":
    case "steered":
    case "queued":
      settled(send);
      return result;
    case "prompt_only":
      // The send would steer and the text needs a turn of its own: it stays in the composer.
      chatNotice(chatID, reason ?? `A steer cannot carry that message. ${queueHint()}`);
      recordFailure(send);
      return "held";
    case "full":
      recordFailure(send);
      reportSendRefused(FULL_FACE, { retry: true });
      return "failed";
    case "starting":
      // Nothing can land now, and the refusal appended nothing, so the text goes back.
      recordFailure(send);
      reportSendRefused(STARTING_FACE, { retry: true });
      return "failed";
    case "gone":
      // The chat is tombstoned, so there is no record to prompt: the text goes back and the face
      // says what happened.
      recordFailure(send);
      reportSendRefused(GONE_FACE, { retry: false });
      return "failed";
    case "closed":
      // The send did not run, so the text goes back.
      recordFailure(send);
      reportSendRefused(CLOSED_FACE, { retry: false });
      return "failed";
    case "resent":
      // Another device's box held these words and the server already sent them, so they stay gone.
      settled(send);
      chatNotice(chatID, RESENT_NOTICE);
      return "sent";
    case "failed":
      recordFailure(send);
      return "failed";
  }
}

/** What rides a prompt or a queued row beside its text: a typed send's attachments, a labelled
 *  send's label. */
function extras(send: Send): {
  attachments?: readonly AttachedFile[];
  displayText?: string;
  composer?: true;
} {
  if (send.kind === "labelled") {
    return { displayText: send.displayText };
  }
  return {
    composer: true,
    ...(send.attachments.length > 0 ? { attachments: send.attachments } : {}),
  };
}

/** Nothing goes back when the server already holds it (a persisted `turn_open` or a queued row);
 *  otherwise text and pills return, since the composer cleared on Send. */
function recordFailure(send: Send): void {
  if (send.kind === "labelled" || send.deleted) {
    return;
  }
  const { chatID, text, messageID, attachments, attachGen } = send;
  typedRetries.set(chatID, { text, paths: pathsOf(attachments), messageID });
  if (hasMessage(chatID, messageID) || hasQueued(chatID, messageID)) {
    return;
  }
  // Named chat, not "the composer on screen": the send is asynchronous, so by the
  // time a failure lands the user may be looking at a different conversation.
  giveBackComposerText(chatID, text);
  for (const a of attachments) {
    if (a.path !== "") {
      // With the send's own generation, so a chat CLOSED in the meantime is not
      // handed its files back: the close forgot them on purpose, and a stash entry
      // written after it would reappear the next time the chat is opened.
      addAttachmentTo(chatID, a.path, attachGen);
    }
  }
}
