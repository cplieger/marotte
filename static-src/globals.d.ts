// Build-time constants esbuild's Define injects into the page bundle (cmd/bundle).

/**
 * The content-hashed SSE worker path (`/chunks/sse-worker-<hash>.js`), from the worker build that runs first. Empty
 * means no worker shipped, and the page runs the per-tab stream.
 */
declare const __SSE_WORKER_URL__: string;

/**
 * The build stamp: 16 hex over every script the app build emits, the value the server sends as
 * `connected.build` (build-check.ts).
 */
declare const __BUILD_STAMP__: string;
