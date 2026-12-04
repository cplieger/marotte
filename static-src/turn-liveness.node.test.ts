// A chat's own-turn liveness is ordered only if every statement goes through `turn-liveness.ts`'s stamped writers and
// every Bot read through `store.ts` `botTurnLive` (redesign note "Bot turn liveness"). The state is that module's
// own, so the type checker refuses any other module that names it; this pins the module's surface and that only
// `store.ts` reaches past its clock, by any import form.

import { describe, expect, it } from "vitest";
import { readFileSync, readdirSync, statSync } from "node:fs";
import { join, relative } from "node:path";
import ts from "typescript";

import * as liveness from "./turn-liveness.js";

const ROOT = import.meta.dirname;

/** The clock every module may use: a stamp and the frame scope that carries one. */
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

const targetsClock = (spec: string): boolean => /(^|\/)turn-liveness(\.js)?$/.test(spec);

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
      targetsClock(n.moduleSpecifier.text)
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
      if (arg === undefined || !ts.isStringLiteralLike(arg) || targetsClock(arg.text)) {
        out.push(`${at(n)} imports it dynamically`);
      }
    }
    ts.forEachChild(n, visit);
  };
  visit(src);
  return out;
}

describe("own-turn liveness has one owner", () => {
  it("exports the clock, the statements' writers and readers, and its test seams, nothing else", () => {
    expect(Object.keys(liveness).sort()).toEqual(
      [
        "_pageForTest",
        "_resetForTest",
        "_seedForTest",
        "asOf",
        "drawGap",
        "dropSeat",
        "forgetChat",
        "forgetRow",
        "latched",
        "newestStatement",
        "noteFrame",
        "noteHandshake",
        "notePage",
        "noteSeat",
        "noteThinking",
        "pageSaysLive",
        "stamp",
        "statementStamp",
        "thinkingBefore",
        "thinkingOf",
        "thinkingOlderThan",
      ].sort(),
    );
  });

  it("is reached past its clock only from the store", () => {
    const found = sources(ROOT)
      .filter((f) => relative(ROOT, f) !== OWNER && relative(ROOT, f) !== "turn-liveness.ts")
      .flatMap((f) => reaches(f, readFileSync(f, "utf8")));
    expect(found).toEqual([]);
  });

  it("sees every import form that reaches past the clock", () => {
    const planted = [
      'import { noteFrame } from "./turn-liveness.js";',
      'import { noteFrame as nf } from "../turn-liveness.js";',
      'import * as l from "./turn-liveness.js";',
      'export { noteSeat } from "./turn-liveness.js";',
      'export * from "./turn-liveness.js";',
      'const m = await import("./turn-liveness.js");',
      "const n = await import(spec);",
      'import { stamp, asOf } from "./turn-liveness.js";',
    ].join("\n");
    expect(reaches(join(ROOT, "planted.ts"), planted)).toHaveLength(7);
  });
});
