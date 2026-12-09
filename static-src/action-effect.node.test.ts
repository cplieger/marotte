// Only an action declared `effect: "write"` fails a pending reload (page-reload.ts), so a read
// declared a write cancels a reload when its load fails. The type checker refuses an action with
// no effect; this walk pins that each is a literal, and the effect of a read shaped like a write.

import { describe, it, expect } from "vitest";
import { readFileSync, readdirSync, statSync } from "node:fs";
import { join, relative } from "node:path";
import ts from "typescript";

const ROOT = import.meta.dirname;
const MAKERS = new Set(["defineAction", "apiAction", "transportAction"]);

function sources(dir: string, out: string[] = []): string[] {
  for (const name of readdirSync(dir)) {
    const p = join(dir, name);
    if (statSync(p).isDirectory()) {
      if (name !== "node_modules") {
        sources(p, out);
      }
    } else if (name.endsWith(".ts") && !name.endsWith(".d.ts")) {
      out.push(p);
    }
  }
  return out;
}

interface Declared {
  readonly file: string;
  readonly name: string;
  readonly effect: string;
}

function stringProp(obj: ts.ObjectLiteralExpression, key: string): string {
  for (const p of obj.properties) {
    if (ts.isPropertyAssignment(p) && ts.isIdentifier(p.name) && p.name.text === key) {
      return ts.isStringLiteralLike(p.initializer) ? p.initializer.text : "(not a literal)";
    }
  }
  return "(none)";
}

/** Every call to marotte's action makers (actions/index.ts), with the effect it declares. */
function declared(): Declared[] {
  const out: Declared[] = [];
  for (const path of sources(ROOT)) {
    const file = relative(ROOT, path);
    const sf = ts.createSourceFile(file, readFileSync(path, "utf8"), ts.ScriptTarget.Latest, true);
    const local = new Set<string>();
    for (const st of sf.statements) {
      const from =
        ts.isImportDeclaration(st) && ts.isStringLiteral(st.moduleSpecifier)
          ? st.moduleSpecifier.text
          : "";
      const ours =
        from.endsWith("/actions/index.js") ||
        (file.startsWith("actions/") && from === "./index.js");
      const named = ours ? (st as ts.ImportDeclaration).importClause?.namedBindings : undefined;
      if (named !== undefined && ts.isNamedImports(named)) {
        for (const el of named.elements) {
          if (MAKERS.has((el.propertyName ?? el.name).text)) {
            local.add(el.name.text);
          }
        }
      }
    }
    // A definition passed by name is the same file's `const` holding its object literal.
    const consts = new Map<string, ts.Expression>();
    const collect = (node: ts.Node): void => {
      if (
        ts.isVariableDeclaration(node) &&
        ts.isIdentifier(node.name) &&
        node.initializer !== undefined
      ) {
        consts.set(node.name.text, node.initializer);
      }
      ts.forEachChild(node, collect);
    };
    collect(sf);
    // A module namespace, as a test's dynamic import of actions/index.js gives, is called by property.
    const isMaker = (callee: ts.Expression): boolean =>
      ts.isIdentifier(callee)
        ? local.has(callee.text)
        : ts.isPropertyAccessExpression(callee) && MAKERS.has(callee.name.text);
    const visit = (node: ts.Node): void => {
      if (ts.isCallExpression(node) && isMaker(node.expression)) {
        const [arg] = node.arguments;
        const def = arg !== undefined && ts.isIdentifier(arg) ? consts.get(arg.text) : arg;
        out.push(
          def !== undefined && ts.isObjectLiteralExpression(def)
            ? { file, name: stringProp(def, "name"), effect: stringProp(def, "effect") }
            : { file, name: "(not a literal)", effect: "(not a literal)" },
        );
      }
      ts.forEachChild(node, visit);
    };
    visit(sf);
  }
  return out;
}

describe("every action declares its effect on the server", () => {
  const all = declared();

  it("finds the registry's actions", () => {
    expect(all.length).toBeGreaterThan(100);
  });

  it("declares read, write or local, as a literal, at every definition", () => {
    const undeclared = all
      .filter((d) => d.effect !== "read" && d.effect !== "write" && d.effect !== "local")
      .map((d) => `${d.file}: ${d.name} effect ${d.effect}`);
    expect(undeclared).toEqual([]);
  });

  it("declares local only what runs in the page: stopped reads must not stop them", () => {
    expect(
      all
        .filter((d) => d.effect === "local")
        .map((d) => d.name)
        .sort(),
    ).toEqual(["tabs.switch", "ui.copy_clipboard"]);
  });
});
