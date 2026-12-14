// Banner stack: persistent, acknowledgeable conditions above the transcript. Keyed on
// (chat_id, code), so a re-assert replaces in place (what a toast cannot do). Banners and
// their DISMISSALS are per device (dismissals per chat in localStorage): an
// acknowledgement is the viewer's. One bindList over a computed active-chat view renders
// every add, remove and chat switch.

import { $ } from "./dom.js";
import { activeSession } from "./store.js";
import { LS_DISMISSED_BANNERS_KEY } from "./ls-keys.js";
import { readPerChat, updatePerChat } from "./per-chat-store.js";
import { ICON_CLOSE } from "./icons.js";
import { iconEl } from "./icon-el.js";
import { el, createCollection, bindList, computed } from "@cplieger/reactive";
import { gate } from "@cplieger/ui/link";
import { join, split } from "@cplieger/keyenc";
import type { BannerLevel } from "./types.js";

/** `href` is an EXTERNAL navigation: a server-supplied URL that `gate` admits opens in a new tab.
 *  `onClick` is an IN-APP jump, a button with no URL, since `gate` refuses a relative path without a
 *  base. `onClick` wins if both are set. */
interface BannerLink {
  readonly label: string;
  readonly href?: string;
  readonly onClick?: () => void;
}

interface BannerEntry {
  readonly code: string;
  readonly chatID: string;
  el: HTMLDivElement;
}

const banners = createCollection<BannerEntry>((e) => bannerKey(e.chatID, e.code));

/**
 * Sentinel chatID for app-global banners, visible on EVERY chat and the empty state.
 * Cleared via `clearBannerCodes(GLOBAL_BANNER, [...])`, never by chat switches.
 */
export const GLOBAL_BANNER = "*";

// Visible banners: the active chat's plus the app-global ones, shallow-equal so a no-op
// recompute does not reconcile.
const visibleIds = computed<readonly string[]>(
  () => {
    const activeID = activeSession.value?.id ?? "";
    return banners
      .items()
      .filter((e) => e.chatID === activeID || e.chatID === GLOBAL_BANNER)
      .map((e) => bannerKey(e.chatID, e.code));
  },
  { equals: (a, b) => a.length === b.length && a.every((x, i) => x === b[i]) },
);

let bound = false;

/** Mount and bind the banner stack; idempotent (`bound`). */
export function ensureBound(): void {
  if (bound) {
    return;
  }
  bound = true;
  const container = $.bannerStack;
  container.setAttribute("aria-label", "Notifications");
  // The container is the SINGLE live region; banner nodes carry no role/aria-live, so each
  // announces once.
  container.setAttribute("aria-live", "polite");
  // Reuse the entry-owned element so banner identity (and any ongoing
  // transitions / focus) persists across re-renders.
  bindList(
    container,
    { ids: visibleIds, signalFor: (id) => banners.signalFor(id) },
    { mount: (e) => e.el },
  );
}

/**
 * The COLLECTION key for one banner, built with keyenc `join` because
 * `clearBannersForChat` scans by chat prefix: it keeps a separator-bearing code from
 * reading as another chat's. Byte-identical to `${chatID}:${code}` for today's ids
 * (ids.ValidChatID) and call-site codes.
 */
function bannerKey(chatID: string, code: string): string {
  return join(chatID, code);
}

/** Read the dismissals, per chat. Codes only: the CHAT is the map key now, so a
 *  composite key has nothing to compose and no boundary anything could forge. */
function dismissals(): Record<string, string[]> {
  return readPerChat(LS_DISMISSED_BANNERS_KEY, validCodes);
}

/** Validate one chat's dismissed codes, dropping anything that is not a
 *  non-empty string. */
function validCodes(v: unknown): string[] | undefined {
  if (!Array.isArray(v)) {
    return undefined;
  }
  const out = v.filter((c): c is string => typeof c === "string" && c !== "");
  return out.length > 0 ? out : undefined;
}

function isDismissed(chatID: string, code: string): boolean {
  return (dismissals()[chatID] ?? []).includes(code);
}

function persistDismiss(chatID: string, code: string): void {
  updatePerChat(LS_DISMISSED_BANNERS_KEY, chatID, validCodes, (prev) =>
    prev?.includes(code) === true ? prev : [...(prev ?? []), code],
  );
}

/** An emptied list is a delete, so a chat with nothing dismissed keeps no slot. */
function clearDismiss(chatID: string, code: string): void {
  updatePerChat(LS_DISMISSED_BANNERS_KEY, chatID, validCodes, (prev) => {
    if (prev?.includes(code) !== true) {
      return prev;
    }
    const kept = prev.filter((c) => c !== code);
    return kept.length > 0 ? kept : undefined;
  });
}

/**
 * Build the banner's affordance: a button for an in-app jump, an anchor for a safe
 * external URL, or null (an unsafe href is dropped). Both carry `btn-small`, the shared
 * button, and `.banner-link` is layout only: 02-reset.css's `* { padding: 0 }` would
 * otherwise strip a button's padding.
 */
function buildBannerLink(link: BannerLink): HTMLElement | null {
  if (link.onClick !== undefined) {
    const btn = el("button", { type: "button", className: "btn-small banner-link" }, link.label);
    btn.addEventListener("click", link.onClick);
    return btn;
  }
  const live = link.href === undefined ? null : gate(link.href);
  if (live === null) {
    return null;
  }
  return el(
    "a",
    {
      className: "btn-small banner-link",
      href: live.url.href,
      target: "_blank",
      rel: "noopener noreferrer",
    },
    link.label,
  );
}

/** Insert/replace the banner link on an existing banner node, before the
 *  dismiss button when present. */
function updateBannerLink(node: HTMLDivElement, link: BannerLink): void {
  node.querySelector(".banner-link")?.remove();
  const a = buildBannerLink(link);
  if (a === null) {
    return;
  }
  const dismissBtn = node.querySelector(".banner-dismiss");
  if (dismissBtn !== null) {
    node.insertBefore(a, dismissBtn);
  } else {
    node.appendChild(a);
  }
}

/**
 * One glyph per severity, as CHARACTERS: a banner is a text notice with no icon slot, and
 * the three differ in SHAPE so a level is never hue-only (WCAG 1.4.1). U+2139 for `info`
 * has text presentation, so it takes the banner's colour. Not `applyOutcome`, which
 * requires a `.tool-icon` and overwrites `aria-label`.
 */
const LEVEL_GLYPH: Readonly<Record<BannerLevel, string>> = {
  error: "\u2717",
  warning: "\u26A0",
  info: "\u2139",
};

/** `detail` is a control on its own line under the row (the sign-in banner's paste box); a repeat call that
 *  passes one replaces the last. */
export function showBanner(
  chatID: string,
  code: string,
  message: string,
  level: BannerLevel,
  dismissible: boolean,
  link?: BannerLink,
  detail?: HTMLElement,
): void {
  const key = bannerKey(chatID, code);
  if (isDismissed(chatID, code)) {
    // A dismissal another tab wrote leaves this tab's row mounted; it goes rather than keep what this call replaces.
    banners.remove(key);
    return;
  }
  const existing = banners.get(key);
  if (existing !== undefined) {
    // Replace message and level in place on the entry-owned element (the row's identity is
    // unchanged, so no structural reconcile is needed).
    const msg = existing.el.querySelector(".banner-msg");
    if (msg !== null) {
      msg.textContent = message;
    }
    existing.el.className = `banner banner-${level}`;
    const glyph = existing.el.querySelector(".banner-glyph");
    if (glyph !== null) {
      glyph.textContent = LEVEL_GLYPH[level];
    }
    if (link !== undefined) {
      updateBannerLink(existing.el, link);
    }
    if (detail !== undefined) {
      existing.el.querySelector(".banner-detail")?.remove();
      existing.el.appendChild(withDetailClass(detail));
    }
    return;
  }
  const msg = el("span", { className: "banner-msg" }, message);
  // The severity's non-colour channel (WCAG 1.4.1); 40-a11y.css's forced-colors block does
  // not cover banners. aria-hidden: the stack's live region announces the message text.
  const glyph = el(
    "span",
    { className: "banner-glyph", "aria-hidden": "true" },
    LEVEL_GLYPH[level],
  );
  // No per-banner role/aria-live: a live child inside the live container double-announces.
  // Same decoupling as toast.ts.
  const node = el(
    "div",
    {
      className: `banner banner-${level}`,
    },
    glyph,
    msg,
  ) as HTMLDivElement;
  if (link !== undefined) {
    const a = buildBannerLink(link);
    if (a !== null) {
      node.appendChild(a);
    }
  }
  if (dismissible) {
    // `icon-btn` plus the registry's close mark leave nothing for a local rule. An SVG, not
    // `\u00d7`: `align-items` centres a text node's line box, not its ink (close-mark.test.ts).
    // The class stays for `updateBannerLink` and the tests.
    const btn = el(
      "button",
      { type: "button", className: "icon-btn banner-dismiss", "aria-label": "Dismiss" },
      iconEl(ICON_CLOSE),
    );
    btn.addEventListener("click", () => {
      removeBanner(chatID, code);
      persistDismiss(chatID, code);
    });
    node.appendChild(btn);
  }
  if (detail !== undefined) {
    node.appendChild(withDetailClass(detail));
  }
  const entry: BannerEntry = { code, chatID, el: node };
  ensureBound();
  banners.upsert(entry);
}

function withDetailClass(detail: HTMLElement): HTMLElement {
  detail.classList.add("banner-detail");
  return detail;
}

function removeBanner(chatID: string, code: string): void {
  const key = bannerKey(chatID, code);
  if (banners.has(key)) {
    banners.remove(key);
  }
  // A dismissed banner is no longer in `banners`, and its condition clearing must still forget the dismissal.
  clearDismiss(chatID, code);
}

/** Remove all banners matching any of the given codes for a chat and forget their dismissals, so the
 *  condition's next showBanner shows again. */
export function clearBannerCodes(chatID: string, codes: string[]): void {
  for (const code of codes) {
    removeBanner(chatID, code);
  }
}

/** A code `family` names: the family itself, or a keyenc join whose first part it is. A hashed code is no member. */
function inFamily(code: string, family: string): boolean {
  if (code === family) {
    return true;
  }
  try {
    const parts = split(code);
    return parts.length > 1 && parts[0] === family;
  } catch {
    return false;
  }
}

/** Clear every code of `family` for a chat except `keep`, in memory and dismissed, so a condition whose code carries
 *  its subject (`join(family, subject)`) shows again for a new subject and for one it moved off and back to. */
export function clearBannerFamily(chatID: string, family: string, keep: string | null): void {
  const codes = new Set<string>(dismissals()[chatID] ?? []);
  for (const e of banners.items()) {
    if (e.chatID === chatID) {
      codes.add(e.code);
    }
  }
  for (const code of codes) {
    if (code !== keep && inFamily(code, family)) {
      removeBanner(chatID, code);
    }
  }
}

/** Hide banners without forgetting their dismissals: the condition is gone for now, and a dismissed code stays
 *  dismissed when it returns. */
export function hideBannerCodes(chatID: string, codes: readonly string[]): void {
  for (const code of codes) {
    banners.remove(bannerKey(chatID, code));
  }
}

/** The codes this device dismissed for a chat. */
export function dismissedCodes(chatID: string): readonly string[] {
  return dismissals()[chatID] ?? [];
}

/**
 * Drop every in-memory banner for a deleted chat (the chat_deleted bus handler), so
 * orphan entries and their nodes do not accumulate. Dismissals are bounded per chat by
 * per-chat-store.ts.
 */
export function clearBannersForChat(chatID: string): void {
  // keyenc has no prefix primitive, so the separator is written out. Correct because chat
  // ids contain neither reserved character (ids.ValidChatID); the trailing ":" keeps "abc"
  // from clearing "abcd". If ids ever admit ":" or "\\", split each key instead.
  const prefix = `${chatID}:`;
  // bindList detaches the removed entries' elements reactively.
  for (const key of banners.ids.peek()) {
    if (key.startsWith(prefix)) {
      banners.remove(key);
    }
  }
}
