// Public surface of the actions framework: re-exports @cplieger/reactive/actions for local imports.

import {
  apiAction as libApiAction,
  defineAction as libDefineAction,
  transportAction as libTransportAction,
  type Action,
  type ActionDefinition,
  type ActionInstance,
  type ApiActionDefinition,
  type TransportActionDefinition,
} from "@cplieger/reactive/actions";
import { flushFrames } from "../frame-dispatch.js";
import { readSignal, readsStopped } from "../read-gate.js";
import { failedTo } from "./server-sentence.js";
import { captureSubjectNames } from "./subject.js";

/** An action decides from every frame the page has received: its first step (`optimistic`, run
 *  after any scope wait) and each attempt's body apply the queued frames first. */
function afterFrames<D extends { optimistic?: ((args: never) => unknown) | undefined }>(def: D): D {
  const { optimistic } = def;
  return {
    ...def,
    optimistic: (args: never) => {
      flushFrames();
      return optimistic?.(args);
    },
  };
}

/** reactive shows a string `error` as given, so marotte turns it into the {@link failedTo} lead: the failure's own
 *  sentence after it, or marotte's in-doubt words when the write may have run. */
function wordedError<D extends { readonly error?: unknown }>(def: D): D {
  return typeof def.error === "string" ? { ...def, error: failedTo(def.error) } : def;
}

/** What a dispatch does to the server. `"write"`: it changes what the server keeps (a setting, a
 *  file, a chat, a run, a tab, a sign-in), so its failure is a change the person would lose, and it
 *  fails a pending reload (page-reload.ts). `"read"`: it only loads, checks or refreshes what the
 *  page shows, which a reload does again. Required, with no default, on every action. */
type Effect = "read" | "write";

/** A defineAction may also be `"local"`: it runs in the page (a copy, a tab switch), so stopped
 *  reads leave it running; a server read inside it goes through api-client, which they stop. */
type DefineEffect = Effect | "local";

/** How long a keyed write may be resent under its key: the server's idempotencyTTL
 *  (internal/server/idempotency.go), which counts from the first copy's arrival, after the
 *  client's first send. Pinned against it by internal/server/testdata/client_replay_window.json. */
export const REPLAY_WINDOW_MS = 300_000;

/** A keyed write's `replay`, declared only by a write whose second apply is harmless (a delete, a
 *  sign-out, a set-to-value): the server keeps only a 2xx answer, and none across its restart,
 *  so a replay can run the write again. A create with an error notification declares it with no
 *  `retry`, so only the person's Retry resends it; one whose form shows its failure takes
 *  `pressAgainReplays` (press-again.ts) instead. */
export const REPLAY = { windowMs: REPLAY_WINDOW_MS } as const;

/** internal/httpreply EngineDown's code: no agent engine ran, so the request reached nothing. Spread into a request. */
export const ENGINE_DOWN = { noEffect: ["engine_down"], preLookup: ["engine_down"] } as const;

/** internal/command ReasonChatUnreadable: the chat's record could not be read, so the command ran nothing. Spread
 *  into a chat write's definition. */
export const CHAT_UNREADABLE = {
  noEffect: ["chat_unreadable"],
  preLookup: ["chat_unreadable"],
} as const;

/** A defineAction's definition with its effect. */
export type EffectDefinition<TArgs, TResult, TOp = unknown> = ActionDefinition<
  TArgs,
  TResult,
  TOp
> & {
  readonly effect: DefineEffect;
};

const effects = new Map<string, DefineEffect>();

/** Whether `instance` is a dispatch of an action declared `effect: "write"`. */
export function isWrite(instance: ActionInstance): boolean {
  return effects.get(instance.name) === "write";
}

/** A read settles cancelled once reads stop (read-gate.ts): unsent after, aborted in flight then,
 *  with no notification and neither `onSuccess` nor `onError`. */
export function defineAction<TArgs, TResult, TOp = unknown>(
  def: EffectDefinition<TArgs, TResult, TOp>,
): Action<TArgs, TResult> {
  const { run, effect, ...rest } = def;
  effects.set(def.name, effect);
  const action = libDefineAction(
    captureSubjectNames<TArgs, ActionDefinition<TArgs, TResult, TOp>>(
      afterFrames({
        ...wordedError(rest),
        run: (args, signal, ctx) => {
          flushFrames();
          return run(args, signal, ctx);
        },
      }),
    ),
  );
  return effect === "read" ? joiningReads(action, () => true) : action;
}

/** A read dispatched once reads stop (read-gate.ts) settles cancelled, unsent, whatever its method,
 *  which fires no notification and neither `onSuccess` nor `onError`; a GET in flight then is
 *  aborted to the same. A POST read in flight is left to answer: the library reads any aborted POST
 *  as a write that may have run and says so (reactive actions/api.ts `leavesUnknown`). `request`
 *  also runs at dispatch, to read the method, so it must build the spec and nothing else. */
export function apiAction<TArgs, TResult = unknown, TOp = unknown>(
  def: ApiActionDefinition<TArgs, TResult, TOp> & { readonly effect: Effect },
): Action<TArgs, TResult> {
  const { request, effect, ...rest } = def;
  effects.set(def.name, effect);
  const action = libApiAction(
    captureSubjectNames<TArgs, ApiActionDefinition<TArgs, TResult, TOp>>(
      afterFrames({
        ...wordedError(rest),
        request: (args) => {
          flushFrames();
          return request(args);
        },
      }),
    ),
  );
  return effect === "read"
    ? joiningReads(action, (args) => readsStopped() || buildsGet(request, args))
    : action;
}

/** `action` with each dispatch `joins` picks sent under the read gate's signal. */
function joiningReads<TArgs, TResult>(
  action: Action<TArgs, TResult>,
  joins: (args: TArgs) => boolean,
): Action<TArgs, TResult> {
  return {
    name: action.name,
    cancel: () => {
      action.cancel();
    },
    dispatch: (args, opts) =>
      joins(args)
        ? action.dispatch(args, { ...opts, signal: readSignal(opts?.signal) })
        : action.dispatch(args, opts),
  };
}

/** Whether `request` builds a GET for `args`. A throwing `request` (a refused path segment) is not
 *  one, so the throw reaches the library's own call, which settles the dispatch as its error. */
function buildsGet<TArgs>(
  request: (args: TArgs) => { readonly method?: string },
  args: TArgs,
): boolean {
  try {
    return request(args).method === "GET";
  } catch {
    return false;
  }
}

export function transportAction<TArgs, TResult = void, TOp = unknown>(
  def: TransportActionDefinition<TArgs, TResult, TOp> & { readonly effect: Effect },
): Action<TArgs, TResult> {
  const { command, effect, ...rest } = def;
  effects.set(def.name, effect);
  return libTransportAction(
    captureSubjectNames<TArgs, TransportActionDefinition<TArgs, TResult, TOp>>(
      afterFrames({
        ...wordedError(rest),
        command: (args: TArgs) => {
          flushFrames();
          return command(args);
        },
      } as TransportActionDefinition<TArgs, TResult, TOp>),
    ),
  );
}

export {
  ActionError,
  hasErrorString,
  classifyFetchError,
  retryNetwork,
  subscribeToActions,
  subscribeByName,
  isPending,
  pendingCount,
  bindLoadingState,
  registerCleanup,
  debouncedDispatch,
  pollAction,
  pollUntil,
  RETRY_STANDARD,
  IDEMPOTENCY_HEADER,
  IDEMPOTENCY_COMMAND_FIELD,
} from "@cplieger/reactive/actions";

export { withTimeout, API_TIMEOUT_MS } from "@cplieger/reactive/fetch";

export type {
  ActionContext,
  ActionErrorLike,
  ActionInstance,
  ActionOutcome,
  DebouncedDispatch,
  ApiErrorInfo,
  ErrorDecision,
} from "@cplieger/reactive/actions";
