import { readFileSync, readdirSync, statSync } from "node:fs";
import { join, relative } from "node:path";
import { describe, it, expect } from "vitest";
import { ActionError } from "@cplieger/reactive/actions";
import { INVALID_PATH_SEGMENT, seg } from "./path-segment.js";

describe("seg", () => {
  for (const value of ["", ".", "..", "a/b", "a\\b"]) {
    it(`refuses ${JSON.stringify(value)} with a typed error`, () => {
      let thrown: unknown;
      try {
        seg(value);
      } catch (e) {
        thrown = e;
      }
      expect(thrown).toBeInstanceOf(ActionError);
      expect(thrown).toMatchObject({ code: INVALID_PATH_SEGMENT });
    });
  }

  it("encodes an ordinary value once", () => {
    expect(seg("a b#c")).toBe("a%20b%23c");
    expect(seg("%2e%2e")).toBe("%252e%252e");
    expect(seg("...")).toBe("...");
  });
});

const ROOT = import.meta.dirname;

function sourceFiles(dir: string, out: string[] = []): string[] {
  for (const name of readdirSync(dir)) {
    const p = join(dir, name);
    if (statSync(p).isDirectory()) {
      if (name !== "node_modules" && name !== "__test-helpers__" && !name.startsWith(".")) {
        sourceFiles(p, out);
      }
    } else if (name.endsWith(".ts") && !name.endsWith(".test.ts") && !name.endsWith(".d.ts")) {
      out.push(p);
    }
  }
  return out;
}

// The path part of an /api URL starts after a literal "/api/" or an `*_API` base.
const API_START = /\/api\/|_API\}/g;

function closingBrace(line: string, from: number): number {
  let depth = 1;
  for (let i = from; i < line.length; i++) {
    if (line[i] === "{") {
      depth++;
    } else if (line[i] === "}" && --depth === 0) {
      return i;
    }
  }
  return line.length;
}

// Each whole `${…}` expression in the path part, which ends at the template's backtick or the
// query's "?" outside any interpolation: a ternary's "?" must not end it.
function pathInterpolations(line: string, start: number): string[] {
  const out: string[] = [];
  for (let i = start; i < line.length && line[i] !== "`" && line[i] !== "?"; i++) {
    if (line[i] === "$" && line[i + 1] === "{") {
      const end = closingBrace(line, i + 2);
      out.push(line.slice(i + 2, end));
      i = end;
    }
  }
  return out;
}

// Interpolations that are no free-text segment, by file and expression: a typed union, a
// number, a literal verb from every caller, seg's own result, or a query suffix.
const NOT_A_SEGMENT = new Set([
  "actions/forge.ts kind",
  "forge-auth-oauth.ts kind",
  "actions/git-prs.ts args.pr_number",
  "actions/git-prs.ts action",
  "actions/runs.ts verb",
  "jobs-tracker.ts verb",
  "actions/tools.ts toolSeg",
  'actions/tools.ts force === true ? "?force=1" : ""',
  "editor-types.ts q",
  'forge-store.ts read.fresh ? "?refresh=1" : ""',
  "git-changes-tab.ts pathsQuery(moved)",
  "git-status-store.ts scopeQuery(paths)",
  "run-turn-range.ts params",
  "slash-menu.ts query",
  "store-load.ts params",
  'store-load.ts query === "" ? "" : `?${query}`',
]);

describe("every /api path segment", () => {
  it("goes through seg", () => {
    const raw: string[] = [];
    for (const file of sourceFiles(ROOT)) {
      const rel = relative(ROOT, file);
      readFileSync(file, "utf8")
        .split("\n")
        .forEach((line, i) => {
          for (const start of line.matchAll(API_START)) {
            for (const expr of pathInterpolations(line, start.index + start[0].length)) {
              if (!expr.startsWith("seg(") && !NOT_A_SEGMENT.has(`${rel} ${expr}`)) {
                raw.push(`${rel}:${String(i + 1)} \${${expr}}`);
              }
            }
          }
        });
    }
    expect(raw).toEqual([]);
  });
});
