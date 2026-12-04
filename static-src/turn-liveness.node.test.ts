// A chat's own-turn liveness is ordered only if every statement goes through the stamped setters and every Bot
// reader through `store.ts` `botTurnLive` (redesign note "Bot turn liveness"). This walk fails on any other writer
// or reader of the stamps and statements, and on any other door into `turn-liveness.ts`.

import { describe, expect, it } from "vitest";
import { readFileSync, readdirSync, statSync } from "node:fs";
import { join, relative } from "node:path";
import ts from "typescript";

const ROOT = import.meta.dirname;

/** The fields only the liveness owners name. */
const STAMPED = new Set(["turn_open", "turn_open_at", "thinking_at", "seated_at"]);
/** The files that own them: the setters and the one Bot reader, the clock, and the declarations. */
const OWNERS = new Set(["store.ts", "turn-liveness.ts", "types.ts"]);
/** What another production file may take from the clock: a stamp and the frame scope. */
const CLOCK_DOOR = new Set(["stamp", "asOf"]);

function sources(dir: string, out: string[] = []): string[] {
  for (const name of readdirSync(dir)) {
    const p = join(dir, name);
    if (statSync(p).isDirectory()) {
      if (
        name !== "node_modules" &&
        name !== "wire" &&
        name !== "__test-helpers__" &&
        name !== "__mocks__"
      ) {
        sources(p, out);
      }
    } else if (name.endsWith(".ts") && !name.endsWith(".d.ts") && !name.endsWith(".test.ts")) {
      out.push(p);
    }
  }
  return out;
}

/** Each use of a stamped field outside its owners, and each import of the clock past its door. */
function violations(file: string, text: string): string[] {
  const rel = relative(ROOT, file);
  const out: string[] = [];
  const src = ts.createSourceFile(file, text, ts.ScriptTarget.Latest, true);
  const at = (n: ts.Node): string =>
    `${rel}:${String(src.getLineAndCharacterOfPosition(n.getStart(src)).line + 1)}`;
  const visit = (n: ts.Node): void => {
    if (ts.isImportDeclaration(n) && ts.isStringLiteral(n.moduleSpecifier)) {
      const from = n.moduleSpecifier.text;
      if (from.endsWith("/turn-liveness.js") && rel !== "store.ts") {
        const bindings = n.importClause?.namedBindings;
        const names =
          bindings !== undefined && ts.isNamedImports(bindings)
            ? bindings.elements.map((e) => (e.propertyName ?? e.name).text)
            : ["*"];
        for (const name of names) {
          if (!CLOCK_DOOR.has(name)) {
            out.push(`${at(n)} imports ${name} from turn-liveness.ts`);
          }
        }
      }
    }
    if (!OWNERS.has(rel)) {
      if (ts.isPropertyAccessExpression(n) && STAMPED.has(n.name.text)) {
        out.push(`${at(n)} reads or writes .${n.name.text}`);
      }
      if (
        (ts.isPropertyAssignment(n) || ts.isShorthandPropertyAssignment(n)) &&
        ts.isIdentifier(n.name) &&
        STAMPED.has(n.name.text)
      ) {
        out.push(`${at(n)} writes ${n.name.text}`);
      }
      if (
        ts.isBinaryExpression(n) &&
        n.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
        ts.isPropertyAccessExpression(n.left) &&
        n.left.name.text === "thinking"
      ) {
        out.push(`${at(n)} assigns .thinking`);
      }
    }
    ts.forEachChild(n, visit);
  };
  visit(src);
  return out;
}

describe("own-turn liveness has one set of writers and one Bot reader", () => {
  it("names the stamps and statements only in their owners", () => {
    const found = sources(ROOT).flatMap((f) => violations(f, readFileSync(f, "utf8")));
    expect(found).toEqual([]);
  });

  it("finds a direct write, a direct read and a clock import past its door", () => {
    const planted = [
      'import { noteFrame } from "./turn-liveness.js";',
      "s.turn_open_at = 1;",
      "const live = s.turn_open;",
      "const row = { thinking_at: 3 };",
      "s.thinking = true;",
    ].join("\n");
    expect(violations(join(ROOT, "planted.ts"), planted)).toHaveLength(5);
  });
});
