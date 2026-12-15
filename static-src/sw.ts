// Service worker: Web Push, PWA installability, and the shell precache (content-hashed chunks served
// cache-first). Compiled to static/sw.js by tsconfig.sw.json.

// eslint-disable-next-line @typescript-eslint/triple-slash-reference
/// <reference path="sw-env.d.ts" />

import { type PrecacheManifest, fetchArm, parseManifest } from "./precache.js";
import { buildPath } from "./route-path.js";
import type { Route } from "./route-path.js";
import {
  type PushPageMessage,
  parsePushTarget,
  pushTargetRoute,
  pushTargetTag,
} from "./push-subject.js";

const sw = self as unknown as ServiceWorkerGlobalScope;

// The shell precache: content-hashed chunks only, never a stable name or the HTML (precache.ts
// `isShellPath` owns the rule). Most are on the first-paint path, so a resume skips ~50 304s.

/** Cache holding the precached chunks, with the manifest stored INSIDE it so the stamp travels
 *  with its assets. A deploy is never masked: index.html is `no-store`. `syncPrecache` runs off
 *  every navigation, since a byte-identical sw.js fires no `install`. */
const SHELL_CACHE = "marotte-shell";

/** Where the build's asset list lives (cmd/bundle writes it). */
const PRECACHE_URL = "/precache.json";

/** The manifest a document just served, or null when unusable (`parseManifest`); `no-store`. */
async function fetchManifest(): Promise<PrecacheManifest | null> {
  try {
    const r = await fetch(PRECACHE_URL, { cache: "no-store" });
    if (!r.ok) {
      return null;
    }
    return parseManifest(await r.json());
  } catch {
    // Offline. The cache already holds whatever the last successful sync put
    // there, which is the state this whole mechanism exists to serve.
    return null;
  }
}

let syncing: Promise<boolean> | null = null;

/** Bring the cache in line with the current build; reports whether it moved. ONE SYNC AT A TIME:
 *  two straddling a deploy let one's prune delete the other's chunks under the new stamp, which
 *  `fillPrecache`'s stamp check then never repairs. A second caller joins the first. */
function syncPrecache(): Promise<boolean> {
  if (syncing !== null) {
    return syncing;
  }
  const run = fillPrecache();
  syncing = run.finally(() => {
    syncing = null;
  });
  return syncing;
}

/** One sync pass; call `syncPrecache`. ORDER IS LOAD-BEARING: fill, record the stamp, then prune
 *  (an early stamp makes a crashed sync look complete; an early prune blanks a loading document). */
async function fillPrecache(): Promise<boolean> {
  const next = await fetchManifest();
  if (next === null) {
    return false;
  }
  const cache = await caches.open(SHELL_CACHE);
  const held = await cache.match(PRECACHE_URL);
  if (held !== undefined) {
    const heldDoc = parseManifest(await held.json().catch(() => null));
    if (heldDoc?.stamp === next.stamp) {
      return false;
    }
  }
  await cache.addAll([...next.assets]);
  await cache.put(PRECACHE_URL, new Response(JSON.stringify(next)));
  const wanted = new Set([...next.assets, PRECACHE_URL]);
  for (const req of await cache.keys()) {
    if (!wanted.has(new URL(req.url).pathname)) {
      await cache.delete(req);
    }
  }
  return true;
}

sw.addEventListener("install", ((event: ExtendableEvent) => {
  // NOT gated on success: a manifest the build did not write, or a network that
  // is down at install time, must still leave a working worker. The next
  // navigation syncs.
  event.waitUntil(
    syncPrecache().catch((err: unknown) => {
      console.warn("sw: precache install failed", err);
      return false;
    }),
  );
}) as EventListener);

sw.addEventListener("activate", ((event: ExtendableEvent) => {
  event.waitUntil(
    (async () => {
      // Any cache from an earlier naming scheme. Nothing else in this origin's
      // storage is this worker's.
      for (const name of await caches.keys()) {
        if (name !== SHELL_CACHE && name !== DRAIN_CACHE && name.startsWith("marotte-")) {
          await caches.delete(name);
        }
      }
      // No skipWaiting, so claiming cannot hand a document a graph its HTML did not ask for; it makes the
      // first registering page controlled without a reload.
      await sw.clients.claim();
    })(),
  );
}) as EventListener);

// The handler's presence also satisfies PWA installability; precache.ts `fetchArm` owns the routing.
sw.addEventListener("fetch", ((event: FetchEvent) => {
  switch (fetchArm(event.request, location.origin)) {
    case "untouched":
      return;
    case "navigation":
      event.respondWith(fetch(event.request));
      event.waitUntil(
        syncPrecache().catch((err: unknown) => {
          console.warn("sw: precache sync failed", err);
          return false;
        }),
      );
      return;
    case "shell":
      event.respondWith(
        (async () => {
          const cache = await caches.open(SHELL_CACHE);
          const hit = await cache.match(event.request);
          return hit ?? (await fetch(event.request));
        })(),
      );
      return;
  }
}) as EventListener);

/** The push is marotte.NotificationPayload as internal/notice wrote it: shown as sent, with at
 *  most ONE subject field (`chat_id`, or a kind-prefixed `subject`); the page owns routes. */
interface PushData {
  id?: string;
  title?: string;
  body?: string;
  kind?: string;
  chat_id?: string;
  subject?: string;
  pushed_at?: unknown;
}

/** A push the server sent longer ago than this reached a browser that was closed or asleep: the
 *  push service stores every push until its TTL and drains the queue at the next start. */
const LATE_AFTER_MS = 2 * 60_000;

/** The one tray slot every late push folds into. */
const AWAY_TAG = "marotte:away";

/** The throwaway slot of a push the page handles in-app. */
const RELAY_TAG = "marotte:relay";

/** A device clock behind the server's gives a negative age, which counts as fresh. */
function isLate(pushedAt: number): boolean {
  return Date.now() - pushedAt > LATE_AFTER_MS;
}

/** How long a batch stays open after its first push. A returning browser's stored pushes land a
 *  page at a time, one page within milliseconds: autopush sends at most 11 together
 *  (https://github.com/mozilla-services/autopush-rs/blob/531c91bf2/autoconnect/autoconnect-ws/autoconnect-ws-sm/src/identified/on_server_notif.rs#L272).
 *  A lone fresh push waits this long before it shows. */
const SETTLE_MS = 2_000;

/** How soon after a late batch's last push settled the next batch still belongs to its drain.
 *  Autopush sends the next page once every push of this one is acked
 *  (https://github.com/mozilla-services/autopush-rs/blob/531c91bf2/autoconnect/autoconnect-ws/autoconnect-ws-sm/src/identified/on_client_msg.rs#L273),
 *  and Firefox acks a push only once its waitUntil settles
 *  (https://github.com/mozilla-firefox/firefox/blob/c2d0c09e1578/dom/push/PushServiceWebSocket.sys.mjs#L765),
 *  so that page lands one ack, one storage read and one send after the last push settled. */
const NEXT_PAGE_MS = 2_000;

/** Where a late drain's state outlives the worker: a browser may stop it, or activate an updated
 *  one, between two pages of one drain. `activate` keeps it. */
const DRAIN_CACHE = "marotte-drain";
const DRAIN_KEY = "/drain";

/** A late drain as the next worker reads it. */
interface DrainRecord {
  /** When the drain's next page is overdue: NEXT_PAGE_MS after its last batch's last push settled. */
  until: number;
  /** Whether the drain posted its summary. Posting it again pops it again where a same-tag show is
   *  a new OS notification: Firefox's Linux backend closes the shown alert and posts another
   *  (https://github.com/mozilla-firefox/firefox/blob/021c73e978c5/toolkit/system/gnome/nsSystemAlertsService.cpp#L144). */
  summarized: boolean;
}

/** Storage failing reads as no drain: each batch is then judged on its own pushes. */
async function readDrain(): Promise<DrainRecord | null> {
  try {
    const held = await (await caches.open(DRAIN_CACHE)).match(DRAIN_KEY);
    const raw: unknown = await held?.json();
    const until = readField(raw, "until");
    const summarized = readField(raw, "summarized");
    return typeof until === "number" && typeof summarized === "boolean"
      ? { until, summarized }
      : null;
  } catch (err: unknown) {
    console.warn("sw: drain read failed", err);
    return null;
  }
}

async function writeDrain(record: DrainRecord): Promise<void> {
  try {
    await (await caches.open(DRAIN_CACHE)).put(DRAIN_KEY, new Response(JSON.stringify(record)));
  } catch (err: unknown) {
    console.warn("sw: drain write failed", err);
  }
}

/** A late drain in this worker. It ends on a timer, which a clock step does not move. */
interface Drain {
  /** The summary's post once a fold claimed it; already settled for a drain recorded as summarized. */
  summary: Promise<void> | null;
  /** Pushes of its batches still being handled: the end timer starts once they have settled. */
  pending: number;
  ends: ReturnType<typeof setTimeout> | undefined;
}

/** This worker's open drain, or null. Undefined until it judges its first batch: only then does the
 *  record a previous worker left decide. */
let drain: Drain | null | undefined;

interface Batch {
  late: boolean;
  size: number;
  readonly openedAt: number;
  /** `drain` when the batch opened: a drain ending while the batch settles still takes it. */
  readonly drainAtOpen: Drain | null | undefined;
  /** Resolves when the batch closes, to its drain, or null when it is not late. */
  readonly closed: Promise<Drain | null>;
}

let batch: Batch | null = null;

/** Orders every read and write of the drain record, so a batch is judged on the record its
 *  predecessor left. */
let drainQueue: Promise<unknown> = Promise.resolve();

function queueDrain<T>(step: () => Promise<T>): Promise<T> {
  const run = drainQueue.then(step);
  drainQueue = run.catch(() => undefined);
  return run;
}

/** The recorded drain a batch opened inside, by wall clock. The window is bounded on both sides, so
 *  a clock stepped back cannot reopen a drain that ended. */
function recordedDrain(held: DrainRecord | null, openedAt: number): Drain | null {
  if (held === null || openedAt >= held.until || held.until - openedAt > NEXT_PAGE_MS + SETTLE_MS) {
    return null;
  }
  return { summary: held.summarized ? Promise.resolve() : null, pending: 0, ends: undefined };
}

/** A batch continues the drain open when it opened or closed; it is late when it continues one or
 *  holds a late push. */
async function judge(b: Batch): Promise<Drain | null> {
  let open = drain ?? b.drainAtOpen;
  if (open === undefined) {
    open = recordedDrain(await readDrain(), b.openedAt);
  }
  if (!b.late && open === null) {
    drain = null;
    return null;
  }
  open ??= { summary: null, pending: 0, ends: undefined };
  clearTimeout(open.ends);
  open.pending += b.size;
  drain = open;
  return open;
}

/** Called once the drain's pushes have settled, which is what lets its next page arrive. */
function armDrainEnd(d: Drain): Promise<void> {
  d.ends = setTimeout(() => {
    if (drain === d) {
      drain = null;
    }
  }, NEXT_PAGE_MS);
  return queueDrain(() =>
    writeDrain({ until: Date.now() + NEXT_PAGE_MS, summarized: d.summary !== null }),
  );
}

function openBatch(): Batch {
  const opened: Batch = {
    late: false,
    size: 0,
    openedAt: Date.now(),
    drainAtOpen: drain,
    closed: new Promise<Drain | null>((resolve) => {
      setTimeout(() => {
        batch = null;
        resolve(queueDrain(() => judge(opened)));
      }, SETTLE_MS);
    }),
  };
  return opened;
}

/** Join the open batch, or open one, and resolve once it closes to its drain (null when it is not
 *  late). A worker holds every push's waitUntil through the window, so no restart splits a batch. */
async function settle(late: boolean): Promise<Drain | null> {
  batch ??= openBatch();
  const mine = batch;
  mine.late ||= late;
  mine.size++;
  return mine.closed;
}

/** One field off a stored bag: a notification's `data` or the drain record. The bag is whatever
 *  the browser round-tripped, so every field is checked rather than cast. */
function readField(raw: unknown, field: string): unknown {
  return typeof raw === "object" && raw !== null
    ? (raw as Record<string, unknown>)[field]
    : undefined;
}

/** An absent or wrong-typed field reads as "", which every consumer treats as unset. */
function readStringField(raw: unknown, field: string): string {
  const v = readField(raw, field);
  return typeof v === "string" ? v : "";
}

async function closeTag(tag: string): Promise<void> {
  for (const n of await sw.registration.getNotifications({ tag })) {
    n.close();
  }
}

/** A push the page handles still shows a notification: Safari revokes a subscription whose push
 *  shows none (https://webkit.org/blog/12945/meet-web-push/). Closed at once, so it never pops. */
async function showRelay(): Promise<void> {
  await sw.registration.showNotification("Marotte", { silent: true, tag: RELAY_TAG });
  await closeTag(RELAY_TAG);
}

/** Fold one push of a late drain. The drain's first fold claims the summary, then posts it: Firefox
 *  resolves showNotification only once it has fetched the icon
 *  (https://github.com/mozilla-firefox/firefox/blob/3cef7e8c27da/dom/notification/Notification.cpp#L815),
 *  and a batch judged meanwhile must see the claim. Every other fold shows the relay after the
 *  summary is up, so no relay reaches the OS ahead of it. */
async function foldAway(d: Drain): Promise<void> {
  if (d.summary === null) {
    d.summary = queueDrain(() =>
      writeDrain({ until: Date.now() + NEXT_PAGE_MS, summarized: true }),
    ).then(() =>
      sw.registration.showNotification("Marotte", {
        body: "Updates while you were away",
        icon: "/icon-192.png",
        badge: "/badge-96.png",
        tag: AWAY_TAG,
        silent: true,
        // No chat and no subject: a click opens the app's default route.
        data: { chatId: "", subject: "" },
      }),
    );
    await d.summary;
    return;
  }
  await d.summary.catch(() => undefined);
  await showRelay();
}

/** Whether this client is on the route's pathname, both through the URL parser. An unparseable
 *  client is simply not preferred. */
function samePath(clientURL: string, route: Route): boolean {
  try {
    const here = new URL(clientURL);
    return here.pathname === new URL(buildPath(route), here).pathname;
  } catch {
    return false;
  }
}

/** Window clients for this origin, newest API shape first. */
async function windowClients(): Promise<WindowClient[]> {
  const list = await sw.clients.matchAll({ type: "window", includeUncontrolled: true });
  return list.filter((c): c is WindowClient => "focus" in c);
}

sw.addEventListener("push", ((event: PushEvent) => {
  if (event.data === null) {
    event.waitUntil(showRelay());
    return;
  }
  let data: PushData;
  try {
    data = event.data.json() as PushData;
  } catch {
    data = { title: "Marotte", body: event.data.text() };
  }
  const id = data.id ?? "";
  const title = data.title ?? "Marotte";
  const body = data.body ?? "";
  const kind = data.kind ?? "";
  const chatID = data.chat_id ?? "";
  const subject = data.subject ?? "";
  const tag = pushTargetTag(parsePushTarget({ chatId: chatID, subject }));
  const pushLate = isLate(typeof data.pushed_at === "number" ? data.pushed_at : 0);

  event.waitUntil(
    (async () => {
      let fold: Drain | null = null;
      try {
        // A batch with one late push is a drain after an absence: all of it folds.
        fold = await settle(pushLate);
        const late = fold !== null;
        if (late) {
          await closeTag(tag);
        }
        // The focused page decides (only it knows which tab is on screen). Posting to every
        // window would let each one decide alone.
        const focused = (await windowClients()).find((c) => c.focused);
        if (focused !== undefined) {
          focused.postMessage({
            type: "push",
            reason: "arrived",
            id,
            chatId: chatID,
            subject,
            kind,
            title,
            body,
            late,
          } satisfies Required<PushPageMessage>);
          await showRelay();
          return;
        }
        if (fold !== null) {
          await foldAway(fold);
          return;
        }
        await sw.registration.showNotification(title, {
          body,
          // PNG: Chromium draws no SVG notification icon (https://issues.chromium.org/issues/41169211).
          icon: "/icon-192.png",
          // Android masks the badge to a monochrome silhouette from its alpha channel, so it is
          // the bare white mark (https://developer.mozilla.org/en-US/docs/Web/API/Notification/badge).
          badge: "/badge-96.png",
          tag,
          // A same-tag replacement is silent by default, and here a replacement always means the
          // chat moved to something else worth a glance.
          renotify: true,
          // Read back in notificationclick; the only place the target lives.
          data: { chatId: chatID, subject },
        });
      } catch (err: unknown) {
        console.error("sw: showNotification failed", err);
      } finally {
        if (fold !== null) {
          fold.pending--;
          if (fold.pending === 0) {
            await armDrainEnd(fold);
          }
        }
      }
    })(),
  );
}) as EventListener);

sw.addEventListener("notificationclick", ((event: NotificationEvent) => {
  event.notification.close();
  const raw: unknown = event.notification.data;
  const chatID = readStringField(raw, "chatId");
  const subject = readStringField(raw, "subject");
  // Named `route`, NOT `target`: `target` is already this block's name for the chosen
  // WindowClient, and two meanings of one word inside eight lines is how the next
  // reader gets it wrong.
  const route = pushTargetRoute(parsePushTarget({ chatId: chatID, subject }));

  event.waitUntil(
    (async () => {
      // Focus an existing page and post it the target: a single-page app's URLs never match exactly, and
      // WindowClient.navigate() is illegal for the uncontrolled clients included here.
      const clients = await windowClients();
      if (clients.length > 0) {
        const onTarget = clients.filter((c) => samePath(c.url, route));
        const target =
          onTarget.find((c) => c.focused) ?? // a matching window the reader is already in
          onTarget[0] ?? // any matching window
          clients.find((c) => c.focused) ??
          clients[0];
        if (target !== undefined) {
          target.postMessage({
            type: "push",
            reason: "clicked",
            id: "",
            chatId: chatID,
            subject,
            kind: "",
            title: event.notification.title,
            body: event.notification.body,
            late: false,
          } satisfies Required<PushPageMessage>);
          await target.focus();
          return;
        }
      }
      // No page open at all: this is the one path that needs a URL.
      await sw.clients.openWindow(buildPath(route));
    })(),
  );
}) as EventListener);

sw.addEventListener("pushsubscriptionchange", ((event: PushSubscriptionChangeEvent) => {
  const old = event.oldSubscription;
  event.waitUntil(
    resolveSubscribeOptions(old)
      .then((opts) => sw.registration.pushManager.subscribe(opts))
      .then((newSub: PushSubscription) =>
        fetch("/api/push/subscribe", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify(newSub.toJSON()),
        }),
      )
      // A rotated subscription is a new presence tag; until pages re-derive, a push to the new endpoint
      // is sent rather than suppressed (fail-open).
      .then(async () => {
        for (const c of await windowClients()) {
          c.postMessage({
            type: "push",
            reason: "subscription_changed",
            id: "",
            chatId: "",
            subject: "",
            kind: "",
            title: "",
            body: "",
            late: false,
          } satisfies Required<PushPageMessage>);
        }
      })
      .catch((err: unknown) => {
        console.error("sw: re-subscribe failed", err);
      }),
  );
}) as EventListener);

/** pushsubscriptionchange options: the old subscription's when supplied; otherwise (it can be
 *  null) a bare `{userVisibleOnly:true}` fails on VAPID-enforcing services, so fetch the VAPID key. */
async function resolveSubscribeOptions(
  old: PushSubscription | null,
): Promise<PushSubscriptionOptionsInit> {
  if (old !== null) {
    return old.options;
  }
  const r = await fetch("/api/push/vapid-key");
  if (!r.ok) {
    throw new Error(`vapid-key fetch failed: HTTP ${String(r.status)}`);
  }
  const d = (await r.json()) as { publicKey?: string };
  if (typeof d.publicKey !== "string" || d.publicKey === "") {
    throw new Error("no VAPID public key available for re-subscribe");
  }
  return { userVisibleOnly: true, applicationServerKey: urlBase64ToUint8Array(d.publicKey) };
}

/** Base64url → Uint8Array for applicationServerKey. Not push-util.ts's helper: its implicit buffer
 *  backing is rejected by `applicationServerKey`. */
function urlBase64ToUint8Array(base64String: string): Uint8Array<ArrayBuffer> {
  const padding = "=".repeat((4 - (base64String.length % 4)) % 4);
  const base64 = (base64String + padding).replace(/-/g, "+").replace(/_/g, "/");
  const raw = atob(base64);
  // Explicit ArrayBuffer backing so the result satisfies BufferSource
  // under TS's generic TypedArray types (applicationServerKey rejects
  // Uint8Array<ArrayBufferLike>).
  const arr = new Uint8Array(new ArrayBuffer(raw.length));
  for (let i = 0; i < raw.length; i++) {
    arr[i] = raw.charCodeAt(i);
  }
  return arr;
}
