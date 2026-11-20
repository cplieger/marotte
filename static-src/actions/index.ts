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

/** The defineActions declared `readOnly`. */
const readOnly = new Set<string>();
/** Each apiAction's test of whether a dispatch's request is a GET. */
const readsByRequest = new Map<string, (args: unknown) => boolean>();

/** Whether `instance` is a dispatch that can change the server: an apiAction whose request is not a
 *  GET, any transportAction, and any defineAction not declared `readOnly`. */
export function changesServer(instance: ActionInstance): boolean {
  const isRead = readsByRequest.get(instance.name);
  if (isRead !== undefined) {
    return instance.sensitive === true || !isRead(instance.args);
  }
  return !readOnly.has(instance.name);
}

/** `readOnly`: a dispatch changes nothing on the server, so its failure keeps no pending reload
 *  from happening (page-reload.ts). Without it the action counts as a write. */
export function defineAction<TArgs, TResult, TOp = unknown>(
  def: ActionDefinition<TArgs, TResult, TOp> & { readonly readOnly?: true },
): Action<TArgs, TResult> {
  const { run, readOnly: reads, ...rest } = def;
  if (reads === true) {
    readOnly.add(def.name);
  }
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
 *  at dispatch and at settle (`changesServer`), to read the method, so it must build the spec and
 *  nothing else. */
export function apiAction<TArgs, TResult = unknown, TOp = unknown>(
  def: ApiActionDefinition<TArgs, TResult, TOp>,
): Action<TArgs, TResult> {
  const { request } = def;
  readsByRequest.set(def.name, (args) => request(args as TArgs).method === "GET");
  const action = libApiAction(
    captureSubjectNames<TArgs, typeof def>(
      afterFrames({
        ...def,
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
      request(args).method === "GET"
        ? action.dispatch(args, { ...opts, signal: readSignal(opts?.signal) })
        : action.dispatch(args, opts),
  };
}

export function transportAction<TArgs, TOp = unknown>(
  def: Parameters<typeof libTransportAction<TArgs, TOp>>[0],
): Action<TArgs, void> {
  const { command } = def;
  return libTransportAction(
    captureSubjectNames<TArgs, typeof def>(
      afterFrames({
        ...def,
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
  ActionOutcome,
  DebouncedDispatch,
  ApiErrorInfo,
  ApiErrorDecision,
} from "@cplieger/reactive/actions";
