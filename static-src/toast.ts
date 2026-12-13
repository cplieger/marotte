// Ephemeral toasts: a thin wrapper over legacy-ui/toast's default `toast` singleton keeping marotte's
// surface (`info` / `success` / `error` / `showToast`). Announcement goes through the shared
// announce() live region, not a role on the stack. Visuals: the .uip-toast skin (04-uip-skin.css).

import { toast, _resetForTest as uipResetToast } from "./legacy-ui/toast/index.js";
import type { ToastLevel, ToastRetry } from "./legacy-ui/toast/index.js";
import type { NoticeLevel } from "./wire/types.gen.js";
import { queryAll } from "./dom.js";

export type { ToastLevel, ToastRetry };

/** The dismiss function a toast call returns. `update` rewrites the toast's message in place and
 *  does not announce it again; an update made while the toast waits in the queue shows when it
 *  mounts. */
export interface ToastDismiss {
  (): void;
  readonly update: (message: string) => void;
}

/** Show an info-level toast. Auto-dismisses after 4s (paused on hover/focus). */
export function info(message: string): () => void {
  return track(null, () => toast.info(message));
}

/** Show a success-level toast. Auto-dismisses after 4s (paused on hover/focus). */
export function success(message: string): () => void {
  return track(null, () => toast.success(message));
}

/** How long an error toast stays up; legacy-ui's default (sticky) would stack unread errors for
 *  the session. The stack pauses on hover/focus. A RETRYABLE error stays sticky: its button is the
 *  only way to take the action. MAX_STICKY bounds those. */
const ERROR_DURATION_MS = 12_000;

/** How many sticky toasts may be live at once. The stack shows 3 (legacy-ui/toast's
 *  DEFAULT_MAX_VISIBLE, unexported, restated) and promotes only on dismiss or expiry, so a third
 *  sticky holds the last slot and queues everything else unseen. One fault is reported per chat, so
 *  three chats raise three copies. */
const MAX_STICKY = 2;

/** An entry leaves only by being dismissed, which is the whole bound; a hand-dismissed toast stays
 *  and costs a no-op eviction. */
const sticky: (() => void)[] = [];

/** legacy-ui has no warning level, so `info` and `warning` notices ride its info
 *  level and take a marotte class. */
const NOTICE_CLASS: Record<Exclude<NoticeLevel, "error">, string> = {
  info: "uip-toast--notice-info",
  warning: "uip-toast--notice-warning",
};

/** legacy-ui's DEFAULT_MAX_QUEUE, restated because it is not exported: past it
 *  the stack drops its oldest queued toast, which then never mounts. */
const MAX_QUEUE = 20;

interface Owed {
  readonly cls: string | null;
  /** The action button's accessible name, when its one-word label alone does not name its target. */
  readonly actionName: string | null;
  mounted: boolean;
  /** The mounted toast's message element, once it has mounted. */
  msg: Element | null;
  /** The latest `update` made before the toast mounted. */
  text: string | null;
}

/** One entry per toast shown and not yet mounted, in show order. The stack's queue is FIFO, so the
 *  Nth unseen node is the Nth entry; show returns no node and text matching would mis-tag. */
const owed: Owed[] = [];
const observed = new WeakSet<Element>();
const SEEN_ATTR = "data-toast-seen";

function tagMounted(): void {
  for (const stack of queryAll(".uip-toast-stack")) {
    if (!observed.has(stack)) {
      observed.add(stack);
      new MutationObserver(tagMounted).observe(stack, { childList: true });
    }
    for (const node of stack.querySelectorAll(`.uip-toast:not([${SEEN_ATTR}])`)) {
      node.setAttribute(SEEN_ATTR, "");
      const entry = owed.shift();
      if (entry === undefined) {
        continue;
      }
      entry.mounted = true;
      entry.msg = node.querySelector(".uip-toast-msg");
      if (entry.text !== null && entry.msg !== null) {
        entry.msg.textContent = entry.text;
      }
      if (entry.cls !== null) {
        node.classList.add(entry.cls);
      }
      if (entry.actionName !== null) {
        node.querySelector(".uip-toast-retry")?.setAttribute("aria-label", entry.actionName);
      }
    }
  }
}

function track(
  cls: string | null,
  show: () => () => void,
  actionName: string | null = null,
): ToastDismiss {
  const entry: Owed = { cls, actionName, mounted: false, msg: null, text: null };
  owed.push(entry);
  const dismiss = show();
  tagMounted();
  while (owed.length > MAX_QUEUE) {
    owed.shift();
  }
  const close = (): void => {
    tagMounted();
    if (!entry.mounted) {
      const at = owed.indexOf(entry);
      if (at >= 0) {
        owed.splice(at, 1);
      }
    }
    dismiss();
  };
  return Object.assign(close, {
    update(message: string): void {
      tagMounted();
      if (entry.msg !== null) {
        entry.msg.textContent = message;
      } else {
        entry.text = message;
      }
    },
  });
}

/** Raise a notice that never expires, dropping the OLDEST one past the cap: the
 *  reader has had longest to act on that, and the newest says what is wrong now. */
function showSticky(
  message: string,
  retry: ToastRetry,
  closing: { onClose?: () => void },
): ToastDismiss {
  while (sticky.length >= MAX_STICKY) {
    sticky.shift()?.();
  }
  const dismiss = track(null, () => toast.show(message, { level: "error", retry, ...closing }));
  sticky.push(dismiss);
  return dismiss;
}

/** Show an error-level toast. Auto-dismisses after 12s (paused on hover/focus);
 *  click or press Escape to dismiss sooner. Optionally accepts a retry config;
 *  the toast renders a button that invokes onClick + dismisses, and stays put
 *  until answered or until MAX_STICKY newer ones displace it. `onClose` runs once
 *  when the toast goes, however it goes. */
export function error(message: string, retry?: ToastRetry, onClose?: () => void): ToastDismiss {
  const closing = onClose !== undefined ? { onClose } : {};
  if (retry !== undefined) {
    return showSticky(message, retry, closing);
  }
  return track(null, () =>
    toast.show(message, { level: "error", duration: ERROR_DURATION_MS, ...closing }),
  );
}

/** An error toast whose ACTION button is a convenience, so it keeps the 12s timeout. Sticky is for
 *  an action offered nowhere else; failure-notice.ts's jump target is one click away anyway.
 *  `onClose` as `error`'s. */
export function errorWithAction(
  message: string,
  action: ToastRetry,
  onClose?: () => void,
): () => void {
  return track(null, () =>
    toast.show(message, {
      level: "error",
      duration: ERROR_DURATION_MS,
      retry: action,
      ...(onClose !== undefined ? { onClose } : {}),
    }),
  );
}

/** Show a notice at its own level: info blue, warning amber, error red, success
 *  green. An `action` keeps it up as long as an error, because its button is the
 *  point. */
export function notice(
  message: string,
  level: NoticeLevel | "success",
  action?: ToastRetry,
): () => void {
  if (level === "error") {
    return action === undefined ? error(message) : errorWithAction(message, action);
  }
  const long = level === "warning" || action !== undefined;
  return track(level === "success" ? null : NOTICE_CLASS[level], () =>
    toast.show(message, {
      level: level === "success" ? "success" : "info",
      ...(long ? { duration: ERROR_DURATION_MS } : {}),
      ...(action !== undefined ? { retry: action } : {}),
    }),
  );
}

/** An action that takes the reader to what a toast reports. `name` is the button's accessible
 *  name, which must contain the visible `label` (WCAG 2.5.3). */
export interface ToastJump extends ToastRetry {
  readonly name: string;
}

/** Show a toast at `level` offering `jump`, kept up as long as an error like `notice`'s action;
 *  with no jump it is `showToast` at that level. */
export function jumpToast(message: string, level: ToastLevel, jump?: ToastJump): () => void {
  if (jump === undefined) {
    return showToast(message, level);
  }
  return track(
    null,
    () => toast.show(message, { level, duration: ERROR_DURATION_MS, retry: jump }),
    jump.name,
  );
}

/** Show a toast with explicit level + duration. Use durationMs=0 for a sticky
 *  toast that requires manual dismissal. Pass undefined to use marotte's level
 *  default (4s for info/success, 12s for error — see error() above). */
export function showToast(
  message: string,
  level: ToastLevel = "info",
  durationMs?: number,
): ToastDismiss {
  if (durationMs !== undefined) {
    return track(null, () => toast.show(message, { level, duration: durationMs }));
  }
  return level === "error" ? error(message) : track(null, () => toast.show(message, { level }));
}

/** Test-only: clear all visible + queued toasts and remove the stack. */
// deadset:ignore DS1102 -- test seam: resets the sticky and owed toasts and the stack
export function _resetForTest(): void {
  sticky.length = 0;
  owed.length = 0;
  uipResetToast();
}
