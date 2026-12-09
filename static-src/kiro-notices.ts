// Kiro service notices (GET /api/kiro-notices and the kiro_notices event) as app-wide, dismissible banners.

import { apiGetTyped } from "./api-client.js";
import {
  GLOBAL_BANNER,
  clearBannerCodes,
  dismissedCodes,
  hideBannerCodes,
  showBanner,
} from "./banner-stack.js";
import { BUS_FRAME_GAP, BUS_RECONCILE, onBus, onSSE } from "./bus.js";
import type { BannerLevel } from "./types.js";
import { decodeKiroNoticesPayload } from "./wire/decoders.gen.js";
import type { KiroNotice, KiroNoticeSeverity, KiroNoticesPayload } from "./wire/types.gen.js";

const PREFIX = "kiro_notice:";

const LEVEL: Readonly<Record<KiroNoticeSeverity, BannerLevel>> = {
  info: "info",
  warning: "warning",
  critical: "error",
};

/** The newest list either path delivered; null until the first. */
let held: KiroNoticesPayload | null = null;

/** Counts the reads asked and the lists pushed, so a read's answer knows whether anything came after its ask. */
let asked = 0;

function code(n: KiroNotice): string {
  return PREFIX + n.id;
}

function isNewer(next: KiroNoticesPayload, prev: KiroNoticesPayload): boolean {
  if (next.version.boot_ms !== prev.version.boot_ms) {
    return next.version.boot_ms > prev.version.boot_ms;
  }
  return next.version.seq > prev.version.seq;
}

/**
 * Show `next` in place of the held list. An empty list (a Kiro sign-out, the flag withdrawn, an engine restart)
 * hides the banners and keeps every dismissal, so a dismissed notice stays dismissed when Kiro sends it again. A
 * non-empty list forgets the dismissal of every notice it no longer carries, which bounds the dismissed set by
 * Kiro's own list.
 */
function replace(next: KiroNoticesPayload): void {
  const prevCodes = held?.notices.map(code) ?? [];
  held = next;
  if (next.notices.length === 0) {
    hideBannerCodes(GLOBAL_BANNER, prevCodes);
    return;
  }
  const keep = new Set(next.notices.map(code));
  const dismissed = dismissedCodes(GLOBAL_BANNER).filter((c) => c.startsWith(PREFIX));
  const stale = new Set([...prevCodes, ...dismissed].filter((c) => !keep.has(c)));
  clearBannerCodes(GLOBAL_BANNER, [...stale]);
  for (const n of next.notices) {
    // The link object goes even without a URL, so a re-push drops a link the notice lost.
    showBanner(GLOBAL_BANNER, code(n), n.text, LEVEL[n.severity], true, {
      label: "Learn more",
      ...(n.learn_more_url === undefined ? {} : { href: n.learn_more_url }),
    });
  }
}

function adopt(p: KiroNoticesPayload): void {
  if (held !== null && !isNewer(p, held)) {
    return;
  }
  replace(p);
}

/** A different process (another boot_ms) answers for itself, so its list replaces the held one even where a
 *  stepped-back clock would order it older, unless a later read or push came first: then the answer is a replaced
 *  process's late one. Within one process the version orders the two. */
async function read(signal?: AbortSignal): Promise<void> {
  asked += 1;
  const mine = asked;
  const p = await apiGetTyped("/api/kiro-notices", decodeKiroNoticesPayload, signal);
  if (p === null) {
    return;
  }
  if (held !== null && p.version.boot_ms !== held.version.boot_ms) {
    if (mine === asked) {
      replace(p);
    }
    return;
  }
  adopt(p);
}

/** Read the list once and keep it current from the event and a re-read at every frame gap and reconcile. Once, from
 *  boot's post-auth fan-out: KAS never re-pushes an unchanged list, so the first read is what shows a list sent before
 *  this tab. The list has no digest subject, so a gap the digest finds clean (a same-epoch hello past the replay
 *  window) is re-read here too. */
export function initKiroNotices(): void {
  onSSE("kiro_notices", (_chatID, p) => {
    asked += 1;
    adopt(p);
  });
  onBus(BUS_FRAME_GAP, () => {
    void read();
  });
  onBus(BUS_RECONCILE, ({ signal }) => {
    void read(signal);
  });
  void read();
}

// deadset:ignore DS1102 -- test seam: awaits one read to completion, which the bus-driven re-reads cannot
export { read as _readForTest };
