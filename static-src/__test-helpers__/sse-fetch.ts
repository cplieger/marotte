// A scripted `fetch`: each `/api/events` GET is a stream the test writes frames into, every other
// request goes to an installed handler. Install with `vi.stubGlobal("fetch", scripted.fetch)`.

interface SSEConnection {
  readonly url: string;
  readonly headers: Headers;
  hello(over?: Partial<HelloFields>): void;
  /** Write one application frame: the envelope as JSON, unnamed, with an optional id. */
  frame(envelope: unknown, id?: string): void;
  named(event: string, data: string): void;
  close(): void;
  aborted(): boolean;
}

interface HelloFields {
  wire: number;
  epoch: string;
  floor: string;
  head: string;
  resumed: boolean;
  verdict: string;
  keepalive_ms: number;
  keepalive_event: string;
  /** The id the scope endpoint rescopes this connection by; marotte's hub names every connection,
   *  and "" leaves it out. */
  conn: string;
}

export interface ScriptedRequest {
  readonly url: string;
  readonly method: string;
  readonly headers: Headers;
  readonly body: string | null;
  readonly signal: AbortSignal | null | undefined;
}

type Responder = (req: ScriptedRequest) => Response | Promise<Response>;

export interface ScriptedFetch {
  readonly fetch: typeof fetch;
  readonly connections: SSEConnection[];
  readonly requests: ScriptedRequest[];
  /** Answer requests whose URL starts with `prefix`. Later installs win. */
  respond(prefix: string, responder: Responder): void;
}

export const EPOCH_A = "0123456789abcdef";
export const EPOCH_B = "fedcba9876543210";

const encoder = new TextEncoder();

/** The request's URL, a same-origin one as its path, since reactive's actions fetch an absolute URL
 *  and responders match a path prefix. */
function requestURL(input: RequestInfo | URL): string {
  const url =
    typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
  const origin = (globalThis as { readonly location?: Location }).location?.origin;
  return origin !== undefined && url.startsWith(`${origin}/`) ? url.slice(origin.length) : url;
}

function requestHeaders(input: RequestInfo | URL, init: RequestInit | undefined): Headers {
  if (input instanceof Request) {
    return new Headers(input.headers);
  }
  return new Headers(init?.headers);
}

async function requestBody(
  input: RequestInfo | URL,
  init: RequestInit | undefined,
): Promise<string | null> {
  if (init?.body !== undefined && init.body !== null) {
    return typeof init.body === "string" ? init.body : String(init.body);
  }
  if (input instanceof Request && input.body !== null) {
    return input.text();
  }
  return null;
}

export function json(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "content-type": "application/json" },
  });
}

export function createScriptedFetch(): ScriptedFetch {
  const connections: SSEConnection[] = [];
  const requests: ScriptedRequest[] = [];
  const responders: { prefix: string; responder: Responder }[] = [];

  function openStream(url: string, headers: Headers, signal: AbortSignal | null | undefined) {
    const index = connections.length;
    let controller: ReadableStreamDefaultController<Uint8Array> | null = null;
    let closed = false;
    const body = new ReadableStream<Uint8Array>({
      start(c) {
        controller = c;
      },
      cancel() {
        closed = true;
      },
    });
    const write = (text: string): void => {
      if (closed || controller === null) {
        return;
      }
      controller.enqueue(encoder.encode(text));
    };
    const conn: SSEConnection = {
      url,
      headers,
      hello(over = {}) {
        const fields: HelloFields = {
          wire: 1,
          epoch: EPOCH_A,
          floor: "0",
          head: "0",
          resumed: false,
          verdict: "fresh",
          keepalive_ms: 15_000,
          keepalive_event: "heartbeat",
          conn: `conn-${String(index).padStart(17, "0")}`,
          ...over,
        };
        const { conn: id, ...rest } = fields;
        const data = id === "" ? rest : fields;
        write(`retry: 1500\nevent: sse:hello\ndata: ${JSON.stringify(data)}\n\n`);
      },
      frame(envelope, id) {
        const idLine = id === undefined ? "" : `id: ${id}\n`;
        write(`${idLine}data: ${JSON.stringify(envelope)}\n\n`);
      },
      named(event, data) {
        write(`event: ${event}\ndata: ${data}\n\n`);
      },
      close() {
        if (!closed && controller !== null) {
          closed = true;
          controller.close();
        }
      },
      aborted: () => signal?.aborted === true,
    };
    signal?.addEventListener("abort", () => {
      closed = true;
    });
    connections.push(conn);
    return new Response(body, { status: 200, headers: { "content-type": "text/event-stream" } });
  }

  const scripted: typeof fetch = async (input, init) => {
    const url = requestURL(input);
    const headers = requestHeaders(input, init);
    const signal = init?.signal ?? (input instanceof Request ? input.signal : undefined);
    const method = init?.method ?? (input instanceof Request ? input.method : "GET");
    if (method === "GET" && url.split("?")[0] === "/api/events") {
      return openStream(url, headers, signal);
    }
    const req: ScriptedRequest = {
      url,
      method,
      headers,
      body: await requestBody(input, init),
      signal,
    };
    requests.push(req);
    for (let i = responders.length - 1; i >= 0; i--) {
      const entry = responders[i];
      if (entry !== undefined && url.startsWith(entry.prefix)) {
        return entry.responder(req);
      }
    }
    return new Response("not scripted", { status: 404 });
  };

  return {
    fetch: scripted,
    connections,
    requests,
    respond(prefix, responder) {
      responders.push({ prefix, responder });
    },
  };
}
