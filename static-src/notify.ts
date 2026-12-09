// Notifications: the Notification API (foreground tab) and Web Push
// (background or closed). Preferences are global server-side settings.

import { isIOS, isStandalone } from "./platform.js";
import { openPushTarget } from "./notification-open.js";
import {
  parsePushTarget,
  pushTargetTag,
  runAskOfTag,
  settleableTag,
  type PushTarget,
} from "./push-subject.js";
import { registerPush, unsubscribePush } from "./actions/notify.js";
import { reportNotice } from "./page-view.js";
import { adoptPushSubscription } from "./sse-adapter.js";
import { registerCleanup } from "./actions/index.js";
import { createNotifyAsk, type NotifyAsk } from "./notify-ask.js";
import { LS_NOTIFY_ASK_KEY } from "./ls-keys.js";
import { patchSettings } from "./persist.js";
import { KEYED_PUSH_DEFAULTS, KEYED_PUSH_KINDS } from "./push-kinds.js";
import type { EffectiveSettings, NotificationPayload } from "./wire/types.gen.js";

type PushState =
  { kind: "idle" } | { kind: "registering" } | { kind: "registered" } | { kind: "failed" };

let swRegistration: ServiceWorkerRegistration | null = null;
let enabled = false;
/** Seeded from KEYED_PUSH_DEFAULTS, so a config.json predating a kind behaves as
 *  the server does. */
const kindEnabled = new Map<string, boolean>(Object.entries(KEYED_PUSH_DEFAULTS));
let notifyUICallback: (() => void) | null = null;
let pushState: PushState = { kind: "idle" };

registerCleanup(() => {
  registerPush.cancel();
});

export function areNotificationsEnabled(): boolean {
  return enabled;
}
/** Whether a keyed kind is on; true for any other kind (the always-on permission floor). */
export function isKindEnabled(kind: string): boolean {
  return kindEnabled.get(kind) ?? true;
}

// No per-kind getter for the permission ask: the master switch, checked in
// showNotice, is its only gate (KEYED_PUSH_KINDS says why).

export function setNotificationsEnabled(v: boolean): void {
  enabled = v;
}

/** Set one keyed kind. Any other kind is ignored, so nothing can create an off
 *  switch for the permission floor. */
export function setKindEnabled(kind: string, v: boolean): void {
  if (!(kind in KEYED_PUSH_KINDS)) {
    return;
  }
  kindEnabled.set(kind, v);
}

export function setNotifyUICallback(fn: () => void): void {
  notifyUICallback = fn;
}

/** Apply the persisted preferences; per-kind values are read through KEYED_PUSH_KINDS. */
export function restoreNotifications(s: EffectiveSettings): void {
  const wasEnabled = enabled;
  enabled = s.notifications_enabled;
  for (const [kind, settingsKey] of Object.entries(KEYED_PUSH_KINDS)) {
    kindEnabled.set(kind, s[settingsKey]);
  }

  if (enabled) {
    autoSubscribe();
  } else if (wasEnabled) {
    unregisterPush();
  }
  notifyUICallback?.();
}

// Two doors onto one permission prompt: requestPermission (Settings, inside the
// user's click) and the arm/gesture pair (automatic). Both live here so they agree
// on what a grant leads to; the model is DOM-free in notify-ask.ts.

let ask: NotifyAsk | null = null;

/** Tested for a FUNCTION, not with `"Notification" in window`: `in` is true for a non-constructor
 *  global, and reading `.permission` off that would throw out of the arm. */
function notificationCtor(): { permission?: unknown; requestPermission?: unknown } | undefined {
  const value: unknown = (globalThis as { Notification?: unknown }).Notification;
  return typeof value === "function"
    ? (value as { permission?: unknown; requestPermission?: unknown })
    : undefined;
}

/** Built on first use, never at module load: every member below reads a global, and
 *  this module is imported by handlers long before any of them is asked a question. */
function notifyAsk(): NotifyAsk {
  ask ??= createNotifyAsk({
    supported: (): boolean => notificationCtor() !== undefined,
    permission: (): string => {
      const value = notificationCtor()?.permission;
      // Anything unrecognised degrades to the value that asks for nothing.
      return typeof value === "string" ? value : "denied";
    },
    request: async (): Promise<string> => {
      const api = notificationCtor();
      const fn = api?.requestPermission;
      if (typeof fn !== "function") {
        return "denied";
      }
      const answer: unknown = await (fn as () => unknown).call(api);
      return typeof answer === "string" ? answer : "denied";
    },
    // Access throws when site data is blocked: an unreadable marker reads as NOT
    // spent, so the per-page flag is then the only bound.
    spent: (): boolean => {
      try {
        return localStorage.getItem(LS_NOTIFY_ASK_KEY) === "1";
      } catch {
        return false;
      }
    },
    markSpent: (): void => {
      try {
        localStorage.setItem(LS_NOTIFY_ASK_KEY, "1");
      } catch {
        /* nothing to remember it with */
      }
    },
    granted: (): void => {
      void adoptGrant();
    },
  });
  return ask;
}

/** Drop the ask's per-page flags. Exported for test isolation only — the browser
 *  module registry is URL-keyed, so a suite cannot re-evaluate this module. */
// deadset:ignore DS1102 -- test seam: resets the per-page permission ask
export function _resetNotifyAskForTest(): void {
  ask = null;
}

/** Private: showNotice is the one funnel every cue passes through, so nothing
 *  else may arm the ask. */
function armNotifyAsk(): void {
  notifyAsk().arm();
}

function noteNotifyGesture(): void {
  notifyAsk().gesture();
}

/** Record that this device's ask is answered without raising anything — the door for
 *  the Settings toggle, in BOTH directions. */
export function spendNotifyAsk(): void {
  notifyAsk().spend();
}

/** ONE delegated capture-phase `click` listener: a click carries user activation
 *  to keyboard users too, `keydown` would prompt someone mid-sentence, and capture
 *  survives an app-level `stopPropagation`. */
export function installNotifyAskGesture(): () => void {
  const ac = new AbortController();
  document.addEventListener(
    "click",
    () => {
      noteNotifyGesture();
    },
    { capture: true, passive: true, signal: ac.signal },
  );
  return () => {
    ac.abort();
  };
}

/** A grant through the automatic door turns the MASTER switch on, or the next cue
 *  is refused by a switch the reader never chose. Per-kind switches stay as they
 *  are: the cue that armed the ask already had its kind on. Push subscribes only
 *  after the server confirms, so a refused write cannot deliver hidden notifications. */
async function adoptGrant(): Promise<void> {
  if (!enabled) {
    const saved = await patchSettings({ notifications_enabled: true });
    if (saved.outcome !== "committed") {
      return;
    }
    enabled = true;
    notifyUICallback?.();
  }
  await registerPushViaAction();
}

/** Why this page cannot show notifications whatever the reader answers, or null when it may ask. Notifications
 *  need a secure context, and a plain-HTTP LAN origin reads "denied" there, so that case is named first. */
export function refusalHint(): string | null {
  if ((globalThis as { readonly isSecureContext?: boolean }).isSecureContext === false) {
    return "Notifications need HTTPS. Open marotte over HTTPS to turn them on.";
  }
  if ("Notification" in window && Notification.permission === "denied") {
    return "Notifications were blocked on this device. Allow them in your browser settings.";
  }
  return null;
}

/** The Settings door's prompt, raised inside the reader's click. */
export interface PermissionAsk {
  /** Why this page cannot show notifications whatever the reader answers, or null when it may. */
  readonly hint: string | null;
  /** Whether the browser granted, once the reader answers. */
  readonly granted: Promise<boolean>;
}

/** The open prompt's answer, shared by every click made while it is open. */
let prompting: Promise<boolean> | null = null;

/** Raise the browser's prompt now, never after a server answer: Firefox refuses one raised 5 s
 *  past the click (`dom.user_activation.transient.timeout`). It subscribes nothing; that is
 *  subscribeOnGrant's. */
export function requestPermission(): PermissionAsk {
  // The Settings door raises the prompt itself, so the automatic one has nothing
  // left to do on this device whichever way the answer goes.
  spendNotifyAsk();
  const refused = refusalHint();
  if (refused !== null) {
    return { hint: refused, granted: Promise.resolve(false) };
  }
  if (!("Notification" in window)) {
    const hint =
      isIOS && !isStandalone
        ? "Add this app to your Home Screen first, then enable notifications."
        : "Notifications are not supported in this browser.";
    return { hint, granted: Promise.resolve(false) };
  }
  if (Notification.permission === "granted") {
    return { hint: null, granted: Promise.resolve(true) };
  }
  prompting ??= Notification.requestPermission()
    .then(
      (result) => result === "granted",
      () => false,
    )
    .finally(() => {
      prompting = null;
    });
  return { hint: null, granted: prompting };
}

/** Subscribe this device once the reader grants ask, unless notifications were switched off by
 *  then. The caller calls it only once the server holds the switch on, so a refused write
 *  delivers nothing hidden. */
export function subscribeOnGrant(ask: PermissionAsk): void {
  void ask.granted.then((granted) => {
    if (granted && enabled) {
      void registerPushViaAction();
    }
  });
}

export function unregisterPush(): void {
  registerPush.cancel();
  pushState = { kind: "idle" };
  if (swRegistration === null) {
    return;
  }
  const reg = swRegistration;
  swRegistration = null;
  reg.pushManager
    .getSubscription()
    .then((sub) => {
      if (sub === null) {
        return;
      }
      const endpoint = sub.endpoint;
      sub.unsubscribe().catch(() => {
        /* noop */
      });
      void unsubscribePush.dispatch({ endpoint });
    })
    .catch(() => {
      /* noop */
    });
  reg.unregister().catch(() => {
    /* noop */
  });
}

/** `getNotifications` does not see a page-created Notification, so this map is what lets a
 *  retraction reach one when the ask it announced is answered elsewhere. */
const shown = new Map<string, Notification>();

/** Notice ids this page already decided, so a hub replay or a frame plus its push arrival
 *  decide once. */
const decided = new Set<string>();
const DECIDED_CAP = 256;

/** The tab a notification's click opens, from its subject. */
function noticeTarget(n: NotificationPayload): PushTarget {
  return parsePushTarget({ chatId: n.chat_id ?? "", subject: n.subject ?? "" });
}

/** Show a notice the server gave this page, through this device's gates (master switch, kind
 *  switch, OS permission), and report it shown or declined. Where it shows is the server's call;
 *  a push arrival's own screen check is handlers/push-message.ts's. It is tagged as the service
 *  worker tags the push for that target, so the retraction on the settled ask reaches both. */
export function showNotice(notice: NotificationPayload): boolean {
  if (notice.id !== "") {
    if (decided.has(notice.id)) {
      return false;
    }
    decided.add(notice.id);
    if (decided.size > DECIDED_CAP) {
      const oldest = decided.values().next().value;
      if (oldest !== undefined) {
        decided.delete(oldest);
      }
    }
  }
  const ok = raise(notice);
  if (notice.id !== "") {
    reportNotice(notice.id, ok ? "shown" : "declined");
  }
  return ok;
}

function raise(notice: NotificationPayload): boolean {
  // The arm leads every gate: each is a way this call wants to notify and cannot.
  // One funnel, so no new notify site has to remember to arm.
  armNotifyAsk();
  if (!enabled || !isKindEnabled(notice.kind)) {
    return false;
  }
  if (!("Notification" in window) || Notification.permission !== "granted") {
    return false;
  }
  const target = noticeTarget(notice);
  const tag = pushTargetTag(target);
  try {
    const n = new Notification(notice.title, {
      body: notice.body,
      // PNG for the same reason as sw.ts's notification.
      icon: "/icon-192.png",
      tag,
    });
    n.addEventListener("click", () => {
      window.focus();
      n.close();
      openPushTarget(target);
    });
    n.addEventListener("close", () => {
      if (shown.get(tag) === n) {
        shown.delete(tag);
      }
    });
    shown.set(tag, n);
    return true;
  } catch {
    return false;
  }
}

/** The registration whose notifications the page can read; null where there is none
 *  (no service worker, or a test that stubs the API away). */
export type NotificationRegistration = Pick<ServiceWorkerRegistration, "getNotifications">;

let registrationFor: () => Promise<NotificationRegistration | null> = defaultRegistration;

// getRegistration, not `ready`: `ready` never settles where registration failed or
// was refused, and a retraction awaiting it would hang for the page's life.
async function defaultRegistration(): Promise<NotificationRegistration | null> {
  if (!("serviceWorker" in navigator)) {
    return null;
  }
  return (await navigator.serviceWorker.getRegistration()) ?? null;
}

/** Point the retraction at another registration; tests only. */
// deadset:ignore DS1102 -- test seam: replaces the retraction's service worker registration lookup
export function _setRegistrationForTest(
  fn: (() => Promise<NotificationRegistration | null>) | null,
): void {
  registrationFor = fn ?? defaultRegistration;
}

/** Retract every notification about `target`: the service worker's banner (by tag)
 *  and this page's foreground one. A push in flight at reconnect can still land
 *  after this; the server's per-subject debounce bounds that to one. */
export async function closeNotificationsFor(target: PushTarget): Promise<void> {
  const tag = pushTargetTag(target);
  const page = shown.get(tag);
  if (page !== undefined) {
    shown.delete(tag);
    page.close();
  }
  const reg = await registrationFor().catch(() => null);
  if (reg === null) {
    return;
  }
  for (const n of await reg.getNotifications({ tag })) {
    n.close();
  }
}

/** Retract every chat, run and step-question banner whose tag is not in `live` (a fresh hello's
 *  pending asks): the set is the whole truth, so anything else in that slot is stale. A
 *  step-question banner of a run in `unread` stays, since that run's waits are not known yet. */
export async function closeNotificationsExcept(
  live: ReadonlySet<string>,
  unread: ReadonlySet<string> = new Set(),
): Promise<void> {
  await closeTagsWhere((tag) => {
    if (!settleableTag(tag) || live.has(tag)) {
      return false;
    }
    const ask = runAskOfTag(tag);
    if (ask === undefined) {
      return true;
    }
    return ask.workflowID === "" || !unread.has(ask.workflowID);
  });
}

/** Retract every banner of one run's step questions whose wait position is not in `positions`:
 *  a readable snapshot of the run says those steps wait no more. */
export async function closeRunAsksExcept(
  workflowID: string,
  positions: ReadonlySet<string>,
): Promise<void> {
  await closeTagsWhere((tag) => {
    const ask = runAskOfTag(tag);
    return ask?.workflowID === workflowID && !positions.has(ask.position);
  });
}

/** Close this page's banners and the service worker's whose tag `stale` names. */
async function closeTagsWhere(stale: (tag: string) => boolean): Promise<void> {
  for (const [tag, n] of shown) {
    if (stale(tag)) {
      shown.delete(tag);
      n.close();
    }
  }
  const reg = await registrationFor().catch(() => null);
  if (reg === null) {
    return;
  }
  for (const n of await reg.getNotifications()) {
    if (stale(n.tag)) {
      n.close();
    }
  }
}

function autoSubscribe(): void {
  if (
    pushState.kind === "registered" ||
    pushState.kind === "failed" ||
    pushState.kind === "registering"
  ) {
    return;
  }
  if (!("Notification" in window)) {
    return;
  }
  if (Notification.permission === "granted") {
    void registerPushViaAction(true);
    return;
  }
}

async function registerPushViaAction(silent = false): Promise<void> {
  if (pushState.kind === "registered" || pushState.kind === "registering") {
    return;
  }
  pushState = { kind: "registering" };
  const reg = await registerPush.dispatch(undefined, silent ? { silent: true } : undefined);
  if (reg !== null) {
    swRegistration = reg;
    pushState = { kind: "registered" };
    // The new subscription's tag at once, or the server sees this browser as two profiles until
    // a reload.
    try {
      await adoptPushSubscription(await reg.pushManager.getSubscription());
    } catch (err: unknown) {
      console.debug("sse: push subscription not adopted for the presence tag", err);
    }
  } else {
    pushState = { kind: "failed" };
  }
}
