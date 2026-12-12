import { defineAction, ActionError, apiAction, retryNetwork } from "./index.js";
import { apiGetOrError, apiPost } from "../api-client.js";
import { urlBase64ToUint8Array } from "../push-util.js";

const API_PUSH_SUBSCRIBE = "/api/push/subscribe";
const API_PUSH_UNSUBSCRIBE = "/api/push/unsubscribe";
const API_PUSH_VAPID_KEY = "/api/push/vapid-key";

/** Fire-and-forget unsubscribe from push notifications. No toast, no
 *  retry — best-effort cleanup when the user disables notifications. */
export const unsubscribePush = apiAction<{ endpoint: string }>({
  name: "notify.unsubscribe_push",
  effect: "write",
  request: ({ endpoint }) => ({
    method: "POST",
    path: API_PUSH_UNSUBSCRIBE,
    body: { endpoint },
  }),
  error: false,
  success: false,
});

/** The full push registration (SW register → VAPID key → pushManager.subscribe → POST subscribe),
 *  dispatched when the user toggles notifications on. Rollback unchecks the toggle. */
// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for action with no args/result
export const registerPush = defineAction<void, ServiceWorkerRegistration>({
  name: "notify.register_push",
  effect: "write",
  retryable: retryNetwork,
  run: async (_args, signal) => {
    if (!("serviceWorker" in navigator)) {
      throw new ActionError("Service workers not supported", { code: "unsupported" });
    }
    const reg = await navigator.serviceWorker.register("/sw.js");
    if (signal.aborted) {
      throw new ActionError("cancelled", { code: "cancelled" });
    }
    // pushManager.subscribe needs an activated worker; a fresh registration may still be installing.
    await navigator.serviceWorker.ready;
    // eslint-disable-next-line @typescript-eslint/no-unnecessary-condition -- defensive: signal can abort during await
    if (signal.aborted) {
      throw new ActionError("cancelled", { code: "cancelled" });
    }

    const key = await apiGetOrError<{ publicKey: string }>(API_PUSH_VAPID_KEY, signal);
    // eslint-disable-next-line @typescript-eslint/no-unnecessary-condition -- defensive: signal can abort during await
    if (signal.aborted) {
      throw new ActionError("cancelled", { code: "cancelled" });
    }
    if (key.data === null) {
      // The server holds no key until it restarts, so its refusal is not retried.
      throw new ActionError(
        key.error === "" ? "Could not fetch VAPID key" : key.error,
        key.status === 0
          ? { status: 0, code: key.code ?? "network" }
          : { status: key.status, final: true },
      );
    }

    const appServerKey = urlBase64ToUint8Array(key.data.publicKey);
    const sub = await reg.pushManager.subscribe({
      userVisibleOnly: true,
      applicationServerKey: appServerKey as BufferSource,
    });
    // eslint-disable-next-line @typescript-eslint/no-unnecessary-condition -- defensive: signal can abort during await
    if (signal.aborted) {
      try {
        await sub.unsubscribe();
      } catch {
        /* best-effort */
      }
      throw new ActionError("cancelled", { code: "cancelled" });
    }

    let posted: unknown;
    try {
      posted = await apiPost(API_PUSH_SUBSCRIBE, sub.toJSON(), signal);
    } catch (e) {
      try {
        await sub.unsubscribe();
      } catch {
        /* best-effort */
      }
      throw e;
    }
    // eslint-disable-next-line @typescript-eslint/no-unnecessary-condition -- defensive: signal can abort during await
    if (signal.aborted) {
      try {
        await sub.unsubscribe();
      } catch {
        /* best-effort */
      }
      void apiPost(API_PUSH_UNSUBSCRIBE, { endpoint: sub.endpoint });
      throw new ActionError("cancelled", { code: "cancelled" });
    }
    if (posted === null) {
      try {
        await sub.unsubscribe();
      } catch {
        /* best-effort */
      }
      throw new ActionError("Server rejected subscription", { code: "server_rejected" });
    }

    return reg;
  },
  rollback: () => {
    // An event, so this action is not coupled to a DOM element id.
    document.dispatchEvent(new CustomEvent("notify:registration-failed"));
  },
  error: "Could not enable push notifications",
});
