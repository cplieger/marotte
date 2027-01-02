// The build check reloads a page of an old build automatically unless some surface reports typed
// input the server does not have (unsaved.ts). This keeps that list total: every text field a
// module builds, and every one index.html carries, is held through unsaved.ts by the module that
// owns it, or is named below with why a reload loses nothing.

import { describe, it, expect } from "vitest";
import { readFileSync, readdirSync, statSync } from "node:fs";
import { join, relative } from "node:path";

const ROOT = import.meta.dirname;

/** Fields whose text reaches the server as it changes, so a reload drops nothing: page-reload.ts
 *  blurs a focused field, which commits it, and sends every queued write before it reloads. */
const COMMITTED = "page-reload.ts commits a focused field before any reload";
const SAVES_AS_IT_CHANGES: Readonly<Record<string, string>> = {
  "#prompt-input":
    "composer-state.ts saves the draft 600 ms after the last keystroke, sent at once before a reload; a draft the server refused holds the reload (refused-saves.ts), and so does text or a file staged with no chat open",
  "#notify-contact": `server-options.ts saves it on change; ${COMMITTED}`,
  "#browse-roots": `server-options.ts saves it on change; ${COMMITTED}`,
  "#bridge-env": `server-options.ts saves it on change; ${COMMITTED}`,
  "#acp-args": `server-options.ts saves it on change; ${COMMITTED}`,
  "#tool-catalog-url": `server-options.ts saves it on change; ${COMMITTED}`,
  "#knowledge-include-patterns": `knowledge-tuning.ts saves it on change; ${COMMITTED}`,
  "#knowledge-exclude-patterns": `knowledge-tuning.ts saves it on change; ${COMMITTED}`,
  "#knowledge-chunk-size": `knowledge-tuning.ts saves it on change; ${COMMITTED}`,
  "#knowledge-chunk-overlap": `knowledge-tuning.ts saves it on change; ${COMMITTED}`,
  "#knowledge-max-files": `settings.ts saves it on change; ${COMMITTED}`,
  "#compaction-instructions": `settings.ts saves it on change; ${COMMITTED}`,
  "#chat-retention-days": `settings.ts saves it on change; ${COMMITTED}`,
  "#backups-nightly": `settings-backups.ts saves it on change; ${COMMITTED}`,
  "#backups-by-hand": `settings-backups.ts saves it on change; ${COMMITTED}`,
  "#chat-message-delivery-limit": `settings.ts saves it on change; ${COMMITTED}`,
  "#shell-command-timeout": `settings.ts saves it on change; ${COMMITTED}`,
  "#engine-heap-mib": `settings.ts saves it on change; ${COMMITTED}`,
  "#agent-command-memory-mib": `settings.ts saves it on change; ${COMMITTED}`,
};

/** Fields the person reads or copies and never types into. */
const READ_ONLY: Readonly<Record<string, string>> = {
  "settings.ts": "the diagnostics report, built read-only for copying",
};

/** Fields that only steer what the view shows (a search, a filter, a path to go to). */
const VIEW_QUERIES: Readonly<Record<string, string>> = {
  "search-shell.ts": "the search box every list and transcript search shares",
  "#fb-path": "the file browser's go-to path",
  "#filepicker-path": "the file picker's go-to path",
  "#tool-search": "the tool list's filter",
  "#mcp-search-input": "the MCP server list's filter",
  "#native-explain-resource": "the resource whose rule verdict is shown, asked again on each run",
  "#editor-goto-input": "the editor's go-to line",
  "rule-test.ts": "Test this rule's sample event, sent only to try the rule and never saved",
};

/** Modules whose fields are one form another module holds, by that module. */
const HELD_WITHIN: Readonly<Record<string, string>> = {
  "bot-rules.ts": "bot-advanced.ts",
  "rule-flow.ts": "bot-advanced.ts",
};

/** index.html's held fields, by the module that holds them. */
const HELD_BY: Readonly<Record<string, string>> = {
  "#editor-content": "editor-openers.ts",
  "#steering-input": "settings-steering.ts",
  "#pr-base": "git-prs-tab.ts",
  "#pr-head": "git-prs-tab.ts",
  "#pr-title": "git-prs-tab.ts",
  "#pr-body": "git-prs-tab.ts",
  "#run-composer-input": "run-view.ts",
  "#subagent-composer-input": "subagent-view.ts",
  "#modal-provider": "modals.ts",
  "#modal-api-key": "modals.ts",
  "#modal-region": "modals.ts",
  "#mcp-raw-input": "mcp-panels.ts",
  "#mcp-remote-name": "mcp-panels.ts",
  "#mcp-remote-url": "mcp-panels.ts",
  "#mcp-remote-oauth-client-id": "mcp-panels.ts",
  "#mcp-remote-oauth-issuer": "mcp-panels.ts",
  "#mcp-remote-oauth-client-secret": "mcp-panels.ts",
  "#mcp-npm-name": "mcp-panels.ts",
  "#mcp-npm-pkg": "mcp-panels.ts",
  "#mcp-disabled-input": "mcp-panels.ts",
  "#native-rule-match": "permissions-ui.ts",
  "#native-rule-exclude": "permissions-ui.ts",
  "#agent-ignore-input": "permissions-ui.ts",
  "#agent-dirs-input": "agent-dirs-ui.ts",
  "#ssh-generate-name": "ssh-hosts.ts",
  "#ssh-import-key": "ssh-hosts.ts",
  "#ssh-import-name": "ssh-hosts.ts",
  "#ssh-host-alias": "ssh-hosts.ts",
  "#ssh-host-hostname": "ssh-hosts.ts",
  "#ssh-host-user": "ssh-hosts.ts",
  "#ssh-host-port": "ssh-hosts.ts",
  "#ssh-host-note": "ssh-hosts.ts",
};

/** The input types a person types text into. A type the source computes counts as text. */
const TEXT_TYPES = new Set(["", "text", "search", "url", "email", "password", "tel", "number"]);

function productionModules(dir: string, out: string[] = []): string[] {
  for (const name of readdirSync(dir)) {
    const p = join(dir, name);
    if (statSync(p).isDirectory()) {
      if (
        ![
          ".stryker-tmp",
          "node_modules",
          "__test-helpers__",
          "perf",
          "e2e-sse",
          "scripts",
          "wire",
        ].includes(name)
      ) {
        productionModules(p, out);
      }
    } else if (name.endsWith(".ts") && !name.endsWith(".test.ts") && !name.endsWith(".d.ts")) {
      out.push(p);
    }
  }
  return out;
}

/** The literal `type` of each `el("input", {...})`, "" for none, null for a computed one. */
function inputTypes(src: string): (string | null)[] {
  const types: (string | null)[] = [];
  for (const m of src.matchAll(/el\(\s*"input"\s*(,\s*\{)?/g)) {
    if (m[1] === undefined) {
      types.push("");
      continue;
    }
    let depth = 1;
    let i = (m.index ?? 0) + m[0].length;
    const start = i;
    for (; i < src.length && depth > 0; i++) {
      depth += src[i] === "{" ? 1 : src[i] === "}" ? -1 : 0;
    }
    const attrs = src.slice(start, i);
    const t = /(?:^|[\s,{])type:\s*("([^"]*)"|[^,\s}]+)/.exec(attrs);
    types.push(t === null ? "" : (t[2] ?? null));
  }
  return types;
}

function buildsTextField(src: string): boolean {
  return (
    /el\(\s*"textarea"|createElement\(\s*"(textarea|input)"\s*\)/.test(src) ||
    inputTypes(src).some((t) => t === null || TEXT_TYPES.has(t))
  );
}

const holds = (src: string): boolean => /from "(\.\.?\/)+unsaved\.js"/.test(src);

const sources = new Map(
  productionModules(ROOT).map((p) => [relative(ROOT, p), readFileSync(p, "utf8")] as const),
);
/** dom.ts's `$` getters by the id they return, so a holder reading `$.editorContent` names its field. */
const domGetters = new Map(
  [
    ...(sources.get("dom.ts") ?? "").matchAll(/get (\w+)\(\)[^{]*\{\s*return byId\("([^"]+)"\)/g),
  ].map((m) => [m[2] ?? "", m[1] ?? ""] as const),
);
const namesField = (src: string, id: string): boolean => {
  const getter = domGetters.get(id);
  return src.includes(`"${id}"`) || (getter !== undefined && src.includes(`$.${getter}`));
};
const indexHtml = readFileSync(join(ROOT, "..", "static", "index.html"), "utf8");
const indexFields = [...indexHtml.matchAll(/<(textarea|input)\b([^>]*)>/g)]
  .filter(
    (m) => m[1] === "textarea" || TEXT_TYPES.has(/\btype="([^"]*)"/.exec(m[2] ?? "")?.[1] ?? ""),
  )
  .map((m) => `#${/\bid="([^"]*)"/.exec(m[2] ?? "")?.[1] ?? "(no id)"}`);
const listed = (key: string): string[] =>
  [
    [SAVES_AS_IT_CHANGES, "saves as it changes"],
    [READ_ONLY, "read-only"],
    [VIEW_QUERIES, "view query"],
    [HELD_BY, "held"],
    [HELD_WITHIN, "held within"],
  ].flatMap(([list, name]) => (Object.hasOwn(list as object, key) ? [name as string] : []));

describe("every text field holds the build reload or says why it need not", () => {
  it("each module building one imports unsaved.ts or is listed, never both", () => {
    const wrong: string[] = [];
    for (const [rel, src] of sources) {
      if (rel === "unsaved.ts" || !buildsTextField(src)) {
        continue;
      }
      const lists = listed(rel);
      if (holds(src) === lists.length > 0 || lists.length > 1) {
        wrong.push(
          `${rel}: holds=${String(holds(src))}, listed as ${lists.join(", ") || "nothing"}`,
        );
      }
    }
    expect(wrong).toEqual([]);
  });

  it("each module whose fields another module holds names a holder that imports unsaved.ts", () => {
    const wrong = Object.entries(HELD_WITHIN).filter(
      ([, holder]) => !holds(sources.get(holder) ?? ""),
    );
    expect(wrong).toEqual([]);
  });

  it("each index.html field is held by the module that owns it or is listed", () => {
    const wrong: string[] = [];
    for (const id of indexFields) {
      const lists = listed(id);
      if (lists.length !== 1) {
        wrong.push(`${id}: listed as ${lists.join(", ") || "nothing"}`);
        continue;
      }
      const holder = HELD_BY[id];
      if (holder === undefined) {
        continue;
      }
      const src = sources.get(holder) ?? "";
      if (!holds(src) || !namesField(src, id.slice(1))) {
        wrong.push(`${id}: ${holder} does not hold it through unsaved.ts`);
      }
    }
    expect(wrong).toEqual([]);
  });

  it("names no module or field that no longer exists", () => {
    const keys = [SAVES_AS_IT_CHANGES, READ_ONLY, VIEW_QUERIES, HELD_BY, HELD_WITHIN].flatMap(
      Object.keys,
    );
    const stale = keys.filter((k) =>
      k.startsWith("#") ? !indexFields.includes(k) : !buildsTextField(sources.get(k) ?? ""),
    );
    expect(stale).toEqual([]);
  });

  it("reads a field the source builds with no type, or a computed one, as text", () => {
    expect(inputTypes('el("input", { className: "x" })')).toEqual([""]);
    expect(inputTypes('el("input", { type: opts.type, id: "y" })')).toEqual([null]);
    expect(inputTypes('el("input", { type: "checkbox", onClick: () => { go(); } })')).toEqual([
      "checkbox",
    ]);
    expect(
      buildsTextField('el("input", { type: "checkbox" }); el("input", { type: "time" })'),
    ).toBe(false);
    expect(buildsTextField('el("input", { type: "number", min: "1" })')).toBe(true);
  });
});
