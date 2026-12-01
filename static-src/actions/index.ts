// Public surface of the actions framework: re-exports @cplieger/reactive/actions for local imports.

import {
  apiAction as libApiAction,
  defineAction as libDefineAction,
  transportAction as libTransportAction,
  type Action,
  type ActionDefinition,
  type ActionInstance,
  type ApiActionDefinition,
} from "@cplieger/reactive/actions";
import { flushFrames } from "../frame-dispatch.js";
import { readSignal } from "../read-gate.js";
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

/** What a dispatch does to the server. `"write"`: it changes what the server keeps (a setting, a
 *  file, a chat, a run, a tab, a sign-in), so its failure is a change the person would lose, and it
 *  fails a pending reload (page-reload.ts). `"read"`: it only loads, checks or refreshes what the
 *  page shows, which a reload does again. Required, with no default, on every action. */
type Effect = "read" | "write";

/** A defineAction's definition with its effect. */
export type EffectDefinition<TArgs, TResult, TOp = unknown> = ActionDefinition<
  TArgs,
  TResult,
  TOp
> & {
  readonly effect: Effect;
};

const effects = new Map<string, Effect>();

/** Whether `instance` is a dispatch of an action declared `effect: "write"`. */
export function isWrite(instance: ActionInstance): boolean {
  return effects.get(instance.name) === "write";
}

export function defineAction<TArgs, TResult, TOp = unknown>(
  def: EffectDefinition<TArgs, TResult, TOp>,
): Action<TArgs, TResult> {
  const { run, effect, ...rest } = def;
  effects.set(def.name, effect);
  return libDefineAction(
    captureSubjectNames<TArgs, ActionDefinition<TArgs, TResult, TOp>>(
      afterFrames({
        ...rest,
        run: (args, signal, ctx) => {
          flushFrames();
          return run(args, signal, ctx);
        },
      }),
    ),
  );
}

/** A GET's dispatch carries read-gate.ts's signal: once reads stop it settles cancelled, unsent or
 *  aborted, which fires no notification and neither `onSuccess` nor `onError`. `request` also runs
 *  at dispatch, to read the method, so it must build the spec and nothing else. */
export function apiAction<TArgs, TResult = unknown, TOp = unknown>(
  def: ApiActionDefinition<TArgs, TResult, TOp> & { readonly effect: Effect },
): Action<TArgs, TResult> {
  const { request, effect, ...rest } = def;
  effects.set(def.name, effect);
  const action = libApiAction(
    captureSubjectNames<TArgs, ApiActionDefinition<TArgs, TResult, TOp>>(
      afterFrames({
        ...rest,
        request: (args) => {
          flushFrames();
          return request(args);
        },
      }),
    ),
  );
  return {
    name: action.name,
    cancel: () => {
      action.cancel();
    },
    dispatch: (args, opts) =>
      buildsGet(request, args)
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

type TransportDefinition<TArgs, TOp> = Parameters<typeof libTransportAction<TArgs, TOp>>[0];

export function transportAction<TArgs, TOp = unknown>(
  def: TransportDefinition<TArgs, TOp> & { readonly effect: Effect },
): Action<TArgs, void> {
  const { command, effect, ...rest } = def;
  effects.set(def.name, effect);
  return libTransportAction(
    captureSubjectNames<TArgs, TransportDefinition<TArgs, TOp>>(
      afterFrames({
        ...rest,
        command: (args) => {
          flushFrames();
          return command(args);
        },
      }),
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
  ApiErrorDecision,
} from "@cplieger/reactive/actions";
