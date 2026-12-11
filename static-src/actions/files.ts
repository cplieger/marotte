import {
  apiAction,
  defineAction,
  ActionError,
  hasErrorString,
  retryNetwork,
  REPLAY,
  withTimeout,
  API_TIMEOUT_MS,
  type ApiErrorDecision,
  type ApiErrorInfo,
} from "./index.js";

import { readDownload } from "./download.js";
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
  decodeError: (info: ApiErrorInfo): ApiErrorDecision<CreateOutcome> | undefined =>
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
    const timedSignal = withTimeout(signal, API_TIMEOUT_MS);
    const results = await Promise.all(
      args.names.map((name) => {
        const init: RequestInit = {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ action: "delete", path: joinPath(args.dir, name) }),
          signal: timedSignal,
        };
        return epochFetch(API_FILES_ACTION, init).then(
          async (r) => {
            if (!r.ok) {
              let serverError = "";
              try {
                const body: unknown = await r.json();
                if (hasErrorString(body)) {
                  serverError = body.error;
                }
              } catch {
                /* ignore */
              }
              return {
                ok: false as const,
                name,
                error: serverError || `HTTP ${String(r.status)}`,
                status: r.status,
              };
            }
            return { ok: true as const, name };
          },
          (e: unknown) => {
            if (signal.aborted) {
              return { ok: false as const, name, error: "cancelled", status: 0 };
            }
            if (e instanceof DOMException) {
              return { ok: false as const, name, error: "Request timed out", status: 0 };
            }
            return { ok: false as const, name, error: "network error", status: 0 };
          },
        );
      }),
    );
    const failed = results.filter(
      (r): r is { ok: false; name: string; error: string; status: number } => !r.ok,
    );
    if (failed.length > 0) {
      const allNetwork = failed.every((f) => f.status === 0);
      // eslint-disable-next-line @typescript-eslint/no-non-null-assertion -- guarded by failed.length > 0
      const firstErr = failed[0]!.error;
      if (signal.aborted) {
        throw new ActionError("cancelled", { code: "cancelled" });
      }
      const names = failed.map((f) => f.name).join(", ");
      const word =
        failed.length === 1
          ? "Could not delete"
          : `Could not delete ${String(failed.length)} items`;
      throw new ActionError(`${word} (${names}): ${firstErr}`, {
        // eslint-disable-next-line @typescript-eslint/no-non-null-assertion -- guarded by failed.length > 0
        status: failed[0]!.status,
        ...(allNetwork ? { code: firstErr === "Request timed out" ? "timeout" : "network" } : {}),
      });
    }
  },
  optimistic: (args) => {
    for (const row of [...args.listEl.children]) {
      if (!(row instanceof HTMLDivElement)) {
        continue;
      }
      if (args.names.includes(row.dataset["name"] ?? "")) {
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
    if (signal.aborted) {
      return;
    }
    const url = URL.createObjectURL(blob);
    try {
      // eslint-disable-next-line @typescript-eslint/no-unnecessary-condition -- defensive check after async
      if (signal.aborted) {
        return;
      }
      const a = document.createElement("a");
      a.href = url;
      a.download = "download.zip";
      document.body.appendChild(a);
      a.click();
      a.remove();
    } finally {
      URL.revokeObjectURL(url);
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
