// A chat's own-turn liveness is ordered only if every statement goes through `turn-liveness.ts`'s revision-ordered
// writers. The state is that module's
// own, so the type checker refuses any other module that names it; this pins the module's surface and that only
// `store.ts` reaches past its clock, by any import form.

import { describe, expect, it } from "vitest";
import { readFileSync, readdirSync, statSync } from "node:fs";
import { dirname, join, relative, resolve } from "node:path";
import ts from "typescript";

import * as liveness from "./turn-liveness.js";

const ROOT = import.meta.dirname;

/** The `thinking` latch's clock every module may use: a stamp and the frame scope that carries one. */
const CLOCK = new Set(["stamp", "asOf"]);
/** The module that owns the statements' writers and the one Bot reader. */
const OWNER = "store.ts";

function sources(dir: string, out: string[] = []): string[] {
  for (const name of readdirSync(dir)) {
    const p = join(dir, name);
    if (statSync(p).isDirectory()) {
      if (name !== "node_modules" && name !== "__test-helpers__" && name !== "__mocks__") {
        sources(p, out);
      }
    } else if (name.endsWith(".ts") && !name.endsWith(".d.ts") && !name.endsWith(".test.ts")) {
      out.push(p);
    }
  }
  return out;
}

const MODULE = join(ROOT, "turn-liveness");

/** Whether `spec`, imported from `file`, resolves to this module, whatever extension it is written with. */
const targetsClock = (file: string, spec: string): boolean =>
  spec.startsWith(".") && resolve(dirname(file), spec).replace(/\.[cm]?[jt]s$/, "") === MODULE;

/** Each import of the module past its clock: a named import, a namespace or default import, a re-export, a dynamic
 *  `import()` or a `require`. */
function reaches(file: string, text: string): string[] {
  const rel = relative(ROOT, file);
  const out: string[] = [];
  const src = ts.createSourceFile(file, text, ts.ScriptTarget.Latest, true);
  const at = (n: ts.Node): string =>
    `${rel}:${String(src.getLineAndCharacterOfPosition(n.getStart(src)).line + 1)}`;
  const visit = (n: ts.Node): void => {
    if (
      (ts.isImportDeclaration(n) || ts.isExportDeclaration(n)) &&
      n.moduleSpecifier !== undefined &&
      ts.isStringLiteral(n.moduleSpecifier) &&
      targetsClock(file, n.moduleSpecifier.text)
    ) {
      const bindings = ts.isImportDeclaration(n) ? n.importClause?.namedBindings : n.exportClause;
      const named =
        bindings !== undefined && (ts.isNamedImports(bindings) || ts.isNamedExports(bindings));
      const names = named ? bindings.elements.map((e) => (e.propertyName ?? e.name).text) : ["*"];
      if (ts.isImportDeclaration(n) && n.importClause?.name !== undefined) {
        names.push("default");
      }
      for (const name of names) {
        if (!CLOCK.has(name)) {
          out.push(`${at(n)} takes ${name}`);
        }
      }
    }
    if (
      ts.isCallExpression(n) &&
      (n.expression.kind === ts.SyntaxKind.ImportKeyword ||
        (ts.isIdentifier(n.expression) && n.expression.text === "require"))
    ) {
      const arg = n.arguments[0];
      if (arg === undefined || !ts.isStringLiteralLike(arg) || targetsClock(file, arg.text)) {
        out.push(`${at(n)} imports it dynamically`);
      }
    }
    ts.forEachChild(n, visit);
  };
  visit(src);
  return out;
}

describe("own-turn liveness has one owner", () => {
  it("exports the latch's clock, revision-ordered writers, boolean readers and its test seams, nothing else", () => {
    expect(Object.keys(liveness).sort()).toEqual(
      [
        "_nextRevForTest",
        "_resetForTest",
        "_seedForTest",
        "asOf",
        "drawGap",
        "forgetChat",
        "forgetRow",
        "gapCount",
        "isLive",
        "latched",
        "noteHandshake",
        "notePage",
        "noteRevision",
        "noteThinking",
        "owed",
        "owedChats",
        "stamp",
        "statementStamp",
        "thinkingBefore",
        "thinkingOf",
        "thinkingOlderThan",
      ].sort(),
    );
  });

  it("answers booleans from every reader, never a statement object", () => {
    expect(liveness.isLive("absent")).toBe(false);
    expect(liveness.owed("absent")).toBe(false);
    expect(liveness.thinkingOf("absent")).toBe(false);
  });

  it("refuses to reset outside a test instance", () => {
    const text = readFileSync(join(ROOT, "turn-liveness.ts"), "utf8");
    const body =
      /export function _resetForTest\([^)]*\)[^{]*\{([\s\S]*?)\n\}/.exec(text)?.[1] ?? "";
    expect(body, "the reset checks it runs under vitest before touching state").toMatch(
      /import\.meta\.env\.MODE\s*!==\s*"test"|import\.meta\.vitest/,
    );
  });

  it("writes the latch through the one setter and seeds a fixture through the exported setters", () => {
    const text = readFileSync(join(ROOT, "turn-liveness.ts"), "utf8");
    const bodyOf = (name: string): string =>
      new RegExp(`export function ${name}\\([^)]*\\)[^{]*\\{([\\s\\S]*?)\\n\\}`).exec(text)?.[1] ??
      "";
    expect(bodyOf("noteThinking")).toMatch(/\bwrite\(/);
    const seed = bodyOf("_seedForTest");
    expect(seed).toMatch(/\b(noteHandshake|notePage|noteRevision|noteThinking)\(/);
    expect(seed, "no direct write of the module's state").not.toMatch(
      /\.(set|delete|clear)\(|\.value\s*=/,
    );
  });

  it("is reached past its clock only from the store", () => {
    const found = sources(ROOT)
      .filter((f) => relative(ROOT, f) !== OWNER && relative(ROOT, f) !== "turn-liveness.ts")
      .flatMap((f) => reaches(f, readFileSync(f, "utf8")));
    expect(found).toEqual([]);
  });

  it("sees every import form that reaches past the clock, by the module it resolves to", () => {
    // From handlers/planted.ts: `[line, reaches past the clock]`.
    const planted: readonly (readonly [string, boolean])[] = [
      ['import { noteRevision } from "../turn-liveness.js";', true],
      ['import { noteRevision as viaTs } from "../turn-liveness.ts";', true],
      ['import { noteRevision as bare } from "../turn-liveness";', true],
      ['import * as l from "../turn-liveness.js";', true],
      ['export { noteRevision } from "../turn-liveness.js";', true],
      ['export * from "../turn-liveness.js";', true],
      ['const m = await import("../turn-liveness.js");', true],
      ["const n = await import(spec);", true],
      ['import { stamp, asOf } from "../turn-liveness.js";', false],
      ['import { noteRevision as elsewhere } from "./turn-liveness.js";', false],
      ['import { noteRevision as pkg } from "turn-liveness";', false],
    ];
    const found = reaches(join(ROOT, "handlers", "planted.ts"), planted.map(([l]) => l).join("\n"));
    const lines = new Set(found.map((f) => Number(/:(\d+) /.exec(f)?.[1])));
    expect(planted.map(([, want], i) => lines.has(i + 1) === want)).not.toContain(false);
  });
});
