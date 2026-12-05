import { expect, test } from "vitest";

import config from "./vitest.config.js";

function project(cfg: unknown, name: string): Record<string, unknown> {
  const projects = (cfg as { test?: { projects?: unknown } }).test?.projects;
  if (!Array.isArray(projects)) {
    throw new Error("test.projects is not an array");
  }
  for (const p of projects as unknown[]) {
    const t = (p as { test?: Record<string, unknown> }).test;
    if (t?.["name"] === name) {
      return t;
    }
  }
  throw new Error(`no project named '${name}'`);
}

function launchOptions(t: Record<string, unknown>): Record<string, unknown> | undefined {
  const provider = (t["browser"] as { provider?: Record<string, unknown> } | undefined)?.provider;
  return (provider?.["options"] as { launchOptions?: Record<string, unknown> } | undefined)
    ?.launchOptions;
}

function browserLaunchArgs(cfg: unknown): unknown {
  return launchOptions(project(cfg, "browser"))?.["args"];
}

// Nothing distinguishes the flag being honoured from it being absent until the
// throttle fires, so asserting the line is the only guard against losing it.
test("the browser project passes the frame-rate flag to Chromium", () => {
  const args = browserLaunchArgs(config);
  expect(Array.isArray(args)).toBe(true);
  expect(args as unknown[]).toContain("--disable-frame-rate-limit");
});

// The default project excludes `*.scrollbars.test.ts`, so losing this project runs those files nowhere, green.
test("the browser-scrollbars project runs its files with Chromium's scrollbars shown", () => {
  const t = project(config, "browser-scrollbars");
  expect(t["include"]).toEqual(["**/*.scrollbars.test.ts"]);
  expect(launchOptions(t)?.["ignoreDefaultArgs"]).toEqual(["--hide-scrollbars"]);
});
