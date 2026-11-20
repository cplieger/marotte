// A reload cuts every request off and drops every queued write, and the fields unsaved.node.test.ts
// lists as saved as they change are exempt from holding the page only because their write is sent
// first. page-reload.ts is the one place that sends, waits and asks, so the page reloads nowhere
// else, and every reloadPage call but the hidden page's own says a person asked, so it asks before
// it drops input.

import { describe, it, expect } from "vitest";
import { readFileSync, readdirSync, statSync } from "node:fs";
import { join, relative } from "node:path";

const ROOT = import.meta.dirname;
const OWNER = "page-reload.ts";
// The one reload no person starts: it never asks, so it waits while input is held.
const AUTOMATIC = ["build-check.ts"];

function productionSources(dir: string, out: string[] = []): string[] {
  for (const name of readdirSync(dir)) {
    const p = join(dir, name);
    if (statSync(p).isDirectory()) {
      if (!["node_modules", "__test-helpers__", "perf", "e2e-sse", "scripts"].includes(name)) {
        productionSources(p, out);
      }
    } else if (name.endsWith(".ts") && !name.endsWith(".test.ts") && !name.endsWith(".d.ts")) {
      out.push(p);
    }
  }
  return out;
}

/** Each way a page script reloads its document. */
function reloads(src: string): boolean {
  return /\blocation\s*\.\s*reload\b|\blocation\s*\[\s*["']reload["']\s*\]|\bhistory\s*\.\s*go\s*\(\s*0?\s*\)/.test(
    src,
  );
}

function sources(): { name: string; src: string }[] {
  return productionSources(ROOT).map((p) => ({
    name: relative(ROOT, p),
    src: readFileSync(p, "utf8"),
  }));
}

describe("the page reloads only through page-reload.ts", () => {
  it("has no other reload in a production module or in index.html", () => {
    const all = sources();
    all.push({
      name: "../static/index.html",
      src: readFileSync(join(ROOT, "..", "static", "index.html"), "utf8"),
    });

    const others = all.filter((s) => s.name !== OWNER && reloads(s.src)).map((s) => s.name);
    expect(others).toEqual([]);
    expect(all.find((s) => s.name === OWNER)?.src).toMatch(/\blocation\.reload\(\)/);
  });

  it("names who asks at every reloadPage call, with one call no person asked for", () => {
    const calls = sources()
      .filter((s) => s.name !== OWNER)
      .flatMap((s) =>
        [...s.src.matchAll(/\breloadPage\s*\(\s*([^,)]*)/g)].map((m) => ({
          name: s.name,
          by: m[1]?.trim() ?? "",
        })),
      );
    expect(calls.every((c) => c.by === '"person"' || c.by === '"page"')).toBe(true);
    expect(calls.filter((c) => c.by === '"page"').map((c) => c.name)).toEqual(AUTOMATIC);
    expect([...new Set(calls.map((c) => c.name))].sort()).toEqual(["boot.ts", "build-check.ts"]);
  });

  it("recognises each reload spelling and nothing else", () => {
    expect(reloads("location.reload();")).toBe(true);
    expect(reloads("window.location.reload()")).toBe(true);
    expect(reloads("const r = location.reload;")).toBe(true);
    expect(reloads('location["reload"]()')).toBe(true);
    expect(reloads("history.go(0)")).toBe(true);
    expect(reloads("history.go()")).toBe(true);
    expect(reloads("history.go(-1)")).toBe(false);
    expect(reloads("ctx.reload();")).toBe(false);
    expect(reloads('reloadPage("page", () => true);')).toBe(false);
  });
});
