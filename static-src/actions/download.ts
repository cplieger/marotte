import { apiBlobOrError } from "../api-client.js";
import { ActionError } from "./index.js";

/** A download: a GET, or a POST whose `body` is sent as JSON. */
interface DownloadRequest {
  readonly method: "GET" | "POST";
  readonly path: string;
  readonly body?: unknown;
}

/**
 * Read a download's 2xx body whole as a `Blob`, or throw the ActionError its action reports. A
 * transport failure carries `classifyFetchError`'s message and code, so `retryNetwork` reads it the
 * same way, a body cut off mid-read included; an HTTP refusal reads "Download failed" with its status,
 * or with `saysWhy` the server's own sentence when it sent one.
 */
export async function readDownload(
  req: DownloadRequest,
  signal: AbortSignal,
  timeoutMs: number,
  saysWhy = false,
): Promise<Blob> {
  const r = await apiBlobOrError(req.method, req.path, req.body, signal, timeoutMs);
  if (r.ok) {
    return r.data;
  }
  if (r.status !== 0) {
    throw new ActionError((saysWhy && r.error) || "Download failed", { status: r.status });
  }
  if (r.code === "cancelled") {
    throw new ActionError("Request cancelled", { code: "cancelled" });
  }
  if (r.code === "timeout") {
    throw new ActionError("Request timed out", { status: 0, code: "timeout" });
  }
  throw new ActionError(r.error, { status: 0, code: "network" });
}

/** Save `blob` as a download named `name`, through a blob link. */
export function saveBlob(blob: Blob, name: string): void {
  const url = URL.createObjectURL(blob);
  try {
    const a = document.createElement("a");
    a.href = url;
    a.download = name;
    document.body.appendChild(a);
    a.click();
    a.remove();
  } finally {
    URL.revokeObjectURL(url);
  }
}
