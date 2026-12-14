// Starts the marotte binary named by SSE_FIXTURE and hands its origin and workspace through
// `inject("marotteURL")` and `inject("marotteWorkDir")`; a no-op when unset outside CI, an error inside it. The binary must be built with `-tags marotte_test`,
// the only build that mounts the SSE control surface, and serves the client bundled here from source.
import { type ChildProcess, execFileSync, spawn } from "node:child_process";
import { chmodSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import type { TestProject } from "vitest/node";

declare module "vitest" {
  export interface ProvidedContext {
    marotteURL: string;
    /** The spawned binary's KIRO_WORK_DIR, where a test writes the pages it previews. */
    marotteWorkDir: string;
  }
}

const READY_TIMEOUT_MS = 20_000;
const REPO_ROOT = fileURLToPath(new URL("../..", import.meta.url));
const EXIT_TIMEOUT_MS = 10_000;

// Never answers `initialize`, so the prompt's Mutate is the ONLY chat:X mutation: a missing
// kiro-cli appends a bridge-failure row ~1.5 s later and the digest would answer `changed`.
const STALLING_KIRO_CLI = '#!/bin/sh\ncase "$1" in acp) exec sleep 600 ;; *) exit 1 ;; esac\n';

function freePort(): Promise<number> {
  return new Promise((resolve, reject) => {
    const probe = createServer();
    probe.once("error", reject);
    probe.listen(0, "127.0.0.1", () => {
      const address = probe.address();
      probe.close(() => {
        if (address === null || typeof address === "string") {
          reject(new Error("could not read the probe listener's port"));
          return;
        }
        resolve(address.port);
      });
    });
  });
}

/** Polls the test route until it answers JSON. Not /healthz, which reports 503 until
 *  kiro-cli is installed. A 200 that is not JSON is the SPA shell: the binary was built
 *  without the tag and mounts no /api/test/ route. */
async function waitForReady(url: string, child: ChildProcess): Promise<void> {
  const deadline = Date.now() + READY_TIMEOUT_MS;
  let lastError = "not yet";
  while (Date.now() < deadline) {
    if (child.exitCode !== null) {
      throw new Error(`marotte exited with ${String(child.exitCode)} before listening`);
    }
    try {
      const res = await fetch(`${url}/api/test/sse`);
      if (res.status === 200 && res.headers.get("content-type")?.includes("json") === true) {
        return;
      }
      if (res.status === 200) {
        child.kill("SIGTERM");
        throw new Error(
          `${url}/api/test/sse answered the page shell, not JSON: SSE_FIXTURE names a binary built without -tags marotte_test`,
        );
      }
      lastError = `status ${String(res.status)}`;
    } catch (e: unknown) {
      if (e instanceof Error && e.message.startsWith(url)) {
        throw e;
      }
      lastError = e instanceof Error ? e.message : String(e);
    }
    await new Promise<void>((resolve) => {
      setTimeout(resolve, 100);
    });
  }
  child.kill("SIGTERM");
  throw new Error(
    `marotte did not answer /api/test/sse within ${String(READY_TIMEOUT_MS)} ms: ${lastError}`,
  );
}

function waitForExit(child: ChildProcess): Promise<void> {
  return new Promise((resolve) => {
    if (child.exitCode !== null) {
      resolve();
      return;
    }
    const timer = setTimeout(() => {
      child.kill("SIGKILL");
    }, EXIT_TIMEOUT_MS);
    child.once("exit", () => {
      clearTimeout(timer);
      resolve();
    });
  });
}

export default async function setup(
  project: TestProject,
): Promise<(() => Promise<void>) | undefined> {
  const binary = process.env["SSE_FIXTURE"];
  if (binary === undefined || binary === "") {
    // ts-ci builds the package.json `sseFixture` server and exports SSE_FIXTURE before the suite,
    // so an unset one in CI is a broken build step that would skip the suite and still pass.
    if (process.env["CI"] === "true") {
      throw new Error(
        "[e2e-sse] SSE_FIXTURE is unset in CI: the sseFixture build step did not export it, so the e2e-sse suite would skip",
      );
    }
    console.warn(
      "[e2e-sse] SSE_FIXTURE is unset, the suite skips itself: `go build -tags marotte_test -o /tmp/marotte-test .` then `SSE_FIXTURE=/tmp/marotte-test npx vitest --run --project e2e-sse`",
    );
    return undefined;
  }
  // ts-ci builds the fixture before any bundle exists, so the binary embeds no client.
  execFileSync("go", ["run", "./cmd/bundle"], { cwd: REPO_ROOT, stdio: "inherit" });
  const scratch = mkdtempSync(join(tmpdir(), "marotte-e2e-"));
  // The binary refuses to boot without its config dir and creates nothing above it.
  for (const dir of ["home", "config", "work", "bin"]) {
    mkdirSync(join(scratch, dir));
  }
  writeFileSync(join(scratch, "bin", "kiro-cli"), STALLING_KIRO_CLI);
  chmodSync(join(scratch, "bin", "kiro-cli"), 0o755);
  const port = await freePort();
  const url = `http://127.0.0.1:${String(port)}`;
  const child = spawn(binary, [], {
    env: {
      PATH: `${join(scratch, "bin")}:${process.env["PATH"] ?? ""}`,
      HOME: join(scratch, "home"),
      KIRO_HOME: join(scratch, "home", ".kiro"),
      KIRO_CONFIG_DIR: join(scratch, "config"),
      KIRO_WORK_DIR: join(scratch, "work"),
      LISTEN_ADDR: `127.0.0.1:${String(port)}`,
      // preview-open-in-browser.test.ts reaches marotte at this plain-HTTP name through a proxy.
      ALLOWED_HOSTS: "marotte.test",
      MAROTTE_TEST_STATIC_ROOT: REPO_ROOT,
    },
    stdio: ["ignore", "inherit", "inherit"],
  });
  try {
    await waitForReady(url, child);
  } catch (e: unknown) {
    await waitForExit(child);
    rmSync(scratch, { recursive: true, force: true });
    throw e;
  }
  project.provide("marotteURL", url);
  project.provide("marotteWorkDir", join(scratch, "work"));
  return async () => {
    child.kill("SIGTERM");
    await waitForExit(child);
    rmSync(scratch, { recursive: true, force: true });
  };
}
