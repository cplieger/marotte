import {
  apiAction,
  defineAction,
  ActionError,
  hasErrorString,
  retryNetwork,
  REPLAY,
  withTimeout,
  API_TIMEOUT_MS,
  type ErrorDecision,
  type ApiErrorInfo,
} from "./index.js";

import { readDownload, saveBlob } from "./download.js";
import { saidOr, serverSentence } from "./server-sentence.js";
import { joinPath } from "../files-shared.js";
import { uploadFiles } from "../upload.js";
import { epochFetch } from "../server-epoch.js";
// `joinKey` (not `joinPath`) builds the dedupe key, so no name's content can forge a component boundary.
import { join as joinKey } from "@cplieger/keyenc";

const API_FILES_ACTION = "/api/files/action";
const API_FILES_DOWNLOAD = "/api/files/download";
/** 2× standard timeout for large workspace archive downloads. */
const DOWNLOAD_TIMEOUT_MS = 60_000;
import { truncate } from "../strings.js";

interface CreateArgs {
  dir: string;
  name: string;
}

/** A create's answer: made, or refused because something already holds the name. */
export type CreateOutcome = "created" | "taken";

const HTTP_CONFLICT = 409;
/** The server's code on a create's 409 (actions.go codeNameTaken). The idempotency layer's own 409,
 *  a retry finding its first attempt still running, carries none and stays an error. */
const NAME_TAKEN = "name_taken";

const createdOrTaken = {
  decode: (): CreateOutcome => "created",
  decodeError: (info: ApiErrorInfo): ErrorDecision<CreateOutcome> | undefined =>
    info.status === HTTP_CONFLICT && info.code === NAME_TAKEN
      ? { kind: "success", value: "taken" }
      : undefined,
};

export const CREATE_FILE_ERROR = "Could not create file";
export const CREATE_FOLDER_ERROR = "Could not create folder";

// A create or a rename is resent only by the person's Retry (REPLAY), so none sets `retry`: a second
// apply would make a second entry or find the original gone.

export const createFile = apiAction<CreateArgs, CreateOutcome>({
  name: "files.create_file",
  effect: "write",
  scope: (args) => "dir:" + args.dir,
  retryable: retryNetwork,
  // One key per dispatch, never one per name: the server replays a key's cached answer
  // (idempotency.go idempotencyTTL), and two gestures can ask for the same name.
  idempotencyKey: true,
  request: (args) => ({
    method: "POST",
    path: API_FILES_ACTION,
    body: { action: "touch", path: joinPath(args.dir, args.name) },
    replay: REPLAY,
  }),
  ...createdOrTaken,
  error: CREATE_FILE_ERROR,
});

export const createFolder = apiAction<CreateArgs, CreateOutcome>({
  name: "files.create_folder",
  effect: "write",
  scope: (args) => "dir:" + args.dir,
  retryable: retryNetwork,
  idempotencyKey: true,
  request: (args) => ({
    method: "POST",
    path: API_FILES_ACTION,
    body: { action: "mkdir", path: joinPath(args.dir, args.name) },
    replay: REPLAY,
  }),
  ...createdOrTaken,
  error: CREATE_FOLDER_ERROR,
});

export const renameFile = apiAction<{ dir: string; original: string; newName: string }>({
  name: "files.rename",
  effect: "write",
  scope: (args) => "file:" + args.dir + "/" + args.original,
  idempotencyKey: true,
  request: ({ dir, original, newName }) => ({
    method: "POST",
    path: API_FILES_ACTION,
    body: { action: "rename", path: joinPath(dir, original), name: newName },
    replay: REPLAY,
  }),
  retryable: retryNetwork,
  error: (args, err) => {
    const what = `Could not rename "${truncate(args.original)}"`;
    return serverSentence(err, what, `${what}: `);
  },
});

interface DeleteArgs {
  dir: string;
  names: string[];
  listEl: HTMLElement;
}

/** Deletes in flight at once, the browser's HTTP/1.1 per-host cap: more only queue in the browser, and over HTTP/2
 *  a select-all of a large folder would reach the server all at once. Each delete has its own deadline, so a long
 *  batch's tail never times out waiting for its turn. */
const DELETE_CONCURRENCY = 6;
const DELETE_TIMED_OUT = "Request timed out";
/** Failed items a delete's notice names with their reasons. */
const DELETE_REASONS_SHOWN = 5;

interface DeleteFailure {
  name: string;
  error: string;
  status: number;
}

async function deleteOne(
  dir: string,
  name: string,
  signal: AbortSignal,
): Promise<DeleteFailure | null> {
  let r: Response;
  try {
    r = await epochFetch(API_FILES_ACTION, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ action: "delete", path: joinPath(dir, name) }),
      signal: withTimeout(signal, API_TIMEOUT_MS),
    });
  } catch (e: unknown) {
    if (signal.aborted) {
      return { name, error: "cancelled", status: 0 };
    }
    return {
      name,
      error: e instanceof DOMException ? DELETE_TIMED_OUT : "network error",
      status: 0,
    };
  }
  if (r.ok) {
    return null;
  }
  let serverError = "";
  try {
    const body: unknown = await r.json();
    if (hasErrorString(body)) {
      serverError = body.error;
    }
  } catch {
    /* ignore */
  }
  return { name, error: serverError || `HTTP ${String(r.status)}`, status: r.status };
}

/** Every item's delete, each with its own deadline; the failures in the order the names came. */
async function deleteEach(args: DeleteArgs, signal: AbortSignal): Promise<DeleteFailure[]> {
  const outcomes: (DeleteFailure | null)[] = [];
  let next = 0;
  const worker = async (): Promise<void> => {
    while (next < args.names.length && !signal.aborted) {
      const i = next++;
      // eslint-disable-next-line @typescript-eslint/no-non-null-assertion -- i < names.length
      outcomes[i] = await deleteOne(args.dir, args.names[i]!, signal);
    }
  };
  await Promise.all(
    Array.from({ length: Math.min(DELETE_CONCURRENCY, args.names.length) }, worker),
  );
  return outcomes.filter((o): o is DeleteFailure => o != null);
}

// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for action with no args/result
export const deleteFilesBatch = defineAction<DeleteArgs, void>({
  name: "files.delete",
  effect: "write",
  scope: (args) => "dir:" + args.dir,
  // Nested join: a comma-joined list could not distinguish ["a,b"] from ["a","b"].
  dedupe: (args) => joinKey("files.delete", joinKey(...args.names.slice().sort())),
  // Must NOT retry: a timeout may mean some items were already deleted. `listEl` is non-serializable,
  // which is safe only because retry is off and dedupe reads only `names`.
  run: async (args, signal) => {
    const failed = await deleteEach(args, signal);
    if (signal.aborted) {
      throw new ActionError("cancelled", { code: "cancelled" });
    }
    if (failed.length === 0) {
      return;
    }
    const lead =
      args.names.length === 1
        ? "Could not delete"
        : `Could not delete ${String(failed.length)} of ${String(args.names.length)} items:`;
    // The failed entries stay listed and selected, so past the first few the notice only counts them.
    const shown = failed.slice(0, DELETE_REASONS_SHOWN).map((f) => `${f.name}: ${f.error}`);
    const rest = failed.length - shown.length;
    const reasons =
      shown.join("; ") + (rest > 0 ? `; and ${String(rest)} more, still selected` : "");
    // eslint-disable-next-line @typescript-eslint/no-non-null-assertion -- failed.length > 0
    const first = failed[0]!;
    throw new ActionError(`${lead} ${reasons}`, {
      status: first.status,
      ...(failed.every((f) => f.status === 0)
        ? { code: first.error === DELETE_TIMED_OUT ? "timeout" : "network" }
        : {}),
    });
  },
  optimistic: (args) => {
    const exiting = new Set(args.names);
    for (const row of [...args.listEl.children]) {
      if (!(row instanceof HTMLDivElement)) {
        continue;
      }
      if (exiting.has(row.dataset["name"] ?? "")) {
        row.classList.add("fb-row-exiting");
      }
    }
    return undefined;
  },
  rollback: (args) => {
    // A no-op once loadDir() has replaced the rows; the fresh listing is the source of truth.
    for (const row of [...args.listEl.children]) {
      if (!(row instanceof HTMLDivElement)) {
        continue;
      }
      row.classList.remove("fb-row-exiting");
    }
  },
  error: (_args, err) => saidOr(err, "Could not delete"),
});

// eslint-disable-next-line @typescript-eslint/no-invalid-void-type -- void used as generic type argument for action with no args/result
export const downloadFiles = defineAction<{ paths: string[] }, void>({
  name: "files.download",
  effect: "read",
  retryable: retryNetwork,
  run: async (args, signal) => {
    const blob = await readDownload(
      { method: "POST", path: API_FILES_DOWNLOAD, body: { paths: args.paths } },
      signal,
      DOWNLOAD_TIMEOUT_MS,
    );
    if (!signal.aborted) {
      saveBlob(blob, "download.zip");
    }
  },
  error: "Download failed",
});

// --- files.upload ---

interface UploadArgs {
  files: FileList;
  targetDir: string;
}

/** The paths a failed upload batch DID write, on the rejection's `cause` (a partial batch is not
 *  rolled back). Read it with partialUploadOf: a rejection's cause is `unknown`. */
interface PartialUpload {
  uploaded: string[];
}

/** Recover the partial batch from a rejected upload's error. Returns [] for
 *  every other failure shape, so callers need no branch. */
export function partialUploadOf(cause: unknown): string[] {
  if (typeof cause !== "object" || cause === null || !("uploaded" in cause)) {
    return [];
  }
  const { uploaded } = cause;
  return Array.isArray(uploaded) ? uploaded.filter((p): p is string => typeof p === "string") : [];
}

export const upload = defineAction<UploadArgs, string[]>({
  name: "files.upload",
  effect: "write",
  scope: "upload",
  // Not retryable: a multipart XHR cannot safely retry after partial transmission. `scope: "upload"`
  // serializes dispatches, so two rapid drops cannot both pass or both reject.
  run: (args, signal) => {
    return new Promise<string[]>((resolve, reject) => {
      uploadFiles({
        files: args.files,
        targetDir: args.targetDir,
        signal,
        onComplete: (paths) => {
          resolve(paths);
        },
        onError: (msg, uploaded) => {
          const partial: PartialUpload = { uploaded };
          reject(new ActionError(msg, { cause: partial }));
        },
      });
    });
  },
  success: (_args, paths) =>
    paths.length === 1 ? "Uploaded 1 file" : `Uploaded ${String(paths.length)} files`,
  error: "Upload failed",
});
