// A page opened by a plain http address is not a secure context: crypto.randomUUID is missing there, so a call to it
// throws and the button that made it does nothing.

import { readdirSync, readFileSync } from "node:fs";
import { dirname, join, relative } from "node:path";
import { fileURLToPath } from "node:url";
import { expect, it } from "vitest";
import { randomID } from "./random-id.js";

const root = dirname(fileURLToPath(import.meta.url));

it("no module of the page calls crypto.randomUUID", () => {
  const callers = readdirSync(root, { recursive: true, encoding: "utf8" })
    .filter((f) => /\.ts$/.test(f) && !/\.test\.ts$|node_modules/.test(f))
    .filter((f) =>
      readFileSync(join(root, f), "utf8")
        .split("\n")
        .some((line) => line.includes("randomUUID") && !/^\s*(\/\/|\/?\*)/.test(line)),
    )
    .map((f) => relative(root, join(root, f)));
  expect(callers).toEqual([]);
});

it("answers 32 hex digits, another each time", () => {
  const a = randomID();
  expect(a).toMatch(/^[0-9a-f]{32}$/);
  expect(randomID()).not.toBe(a);
});
