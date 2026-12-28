// Tests for the Workflows sub-tab.

import { vi, describe, it, expect, beforeEach } from "vitest";
import { loadCSS, ruleBody } from "./__test-helpers__/css-rules.js";

const authoredSource = import.meta.glob<string>(
  ["./*.ts", "./actions/*.ts", "./handlers/*.ts", "./fundamentals/*.ts", "../static/index.html"],
  { query: "?raw", import: "default", eager: true },
);

const dispatched: { name: string; args: unknown }[] = [];
/** Holds the recipe read until released, with the reply it was asked under. */
let holdRecipes: Promise<void> | null = null;

vi.mock("./actions/runs.js", () => ({
  loadRecipes: {
    dispatch: vi.fn((args: unknown) => {
      dispatched.push({ name: "recipes", args });
      const reply = recipesReply;
      return holdRecipes === null ? Promise.resolve(reply) : holdRecipes.then(() => reply);
    }),
  },
}));

const standing = vi.hoisted(() => ({ files: new Map<string, ConfigStanding>() }));
vi.mock("./config-standing.js", async (importOriginal) => {
  const { signal } = await import("@cplieger/reactive");
  const view = signal({ files: standing.files, servers: new Map(), loadErrors: new Map() });
  return {
    ...(await importOriginal<typeof ConfigStandingModule>()),
    configStanding: view,
  };
});

import { renderRecipesPanel, setRecipeCountsListener } from "./recipes.js";
import { BUS_ENGINE_READY, dispatch, emitBus } from "./bus.js";
import type { RecipesResponse } from "./types.js";
import type { ConfigStanding } from "./wire/types.gen.js";
import type * as ConfigStandingModule from "./config-standing.js";

let recipesReply: RecipesResponse | null = { recipes: [] };

function recipe(name: string, inputs?: Record<string, string>): RecipesResponse["recipes"][0] {
  const base = { name, source: `bundled://${name}`, description: `${name} desc` };
  return inputs === undefined ? base : { ...base, inputs };
}

async function render(filter = ""): Promise<HTMLElement> {
  const panel = document.createElement("div");
  document.body.appendChild(panel);
  renderRecipesPanel(panel, filter);
  // renderRecipesPanel awaits its fetch before painting.
  await Promise.resolve();
  await Promise.resolve();
  await Promise.resolve();
  return panel;
}

function names(panel: HTMLElement): string[] {
  return [...panel.querySelectorAll(".entry-title")].map((e) => e.textContent ?? "");
}

beforeEach(() => {
  holdRecipes = null;
  document.body.replaceChildren();
  dispatched.length = 0;
  recipesReply = { recipes: [] };
});

// A read the server refused while no engine was ready is asked again when the engine is back.
describe("the engine's return", () => {
  async function flush(): Promise<void> {
    for (let i = 0; i < 4; i++) {
      await Promise.resolve();
    }
  }

  it("re-asks a refused recipe list while the tab is on screen", async () => {
    recipesReply = null;
    const panel = await render();
    recipesReply = { recipes: [recipe("goal")] };
    dispatched.length = 0;

    emitBus(BUS_ENGINE_READY);
    await flush();

    expect(dispatched.map((d) => d.name)).toEqual(["recipes"]);
    expect(names(panel)).toEqual(["goal"]);
    dispatched.length = 0;
    emitBus(BUS_ENGINE_READY);
    await flush();
    expect(dispatched, "a list that answered is not re-asked").toEqual([]);
  });

  it("reads the recipe list once more after the engine came back during its read", async () => {
    recipesReply = null;
    let release = (): void => undefined;
    holdRecipes = new Promise((r) => {
      release = r;
    });
    const panel = await render();
    dispatched.length = 0;
    emitBus(BUS_ENGINE_READY);
    emitBus(BUS_ENGINE_READY);
    await flush();
    expect(dispatched, "no second read beside the one out").toEqual([]);
    holdRecipes = null;
    recipesReply = { recipes: [recipe("goal")] };
    release();
    await flush();
    expect(dispatched.map((d) => d.name)).toEqual(["recipes"]);
    expect(names(panel)).toEqual(["goal"]);
  });

  it("asks nothing while the tab is off screen", async () => {
    recipesReply = null;
    const panel = await render();
    panel.classList.add("hidden");
    dispatched.length = 0;

    emitBus(BUS_ENGINE_READY);
    await flush();

    expect(dispatched).toEqual([]);
  });
});

describe("configuration standing", () => {
  const ROOT_A = "/workspace/a/.kiro/workflows/deploy.workflow.json";
  const ROOT_B = "/workspace/b/.kiro/workflows/deploy.workflow.json";

  function workspaceRecipe(source: string): RecipesResponse["recipes"][0] {
    return { name: "deploy", source, doc_key: source.slice(1) };
  }

  function badges(panel: HTMLElement, source: string): string[] {
    return [...panel.querySelectorAll(`[data-recipe="${source}"] .docs-badge-standing`)].map(
      (b) => b.textContent ?? "",
    );
  }

  beforeEach(() => {
    standing.files.clear();
  });

  it("badges only the row whose file kiro-cli replaced, not a same-named one in another root", async () => {
    standing.files.set(ROOT_A.slice(1), {
      type: "workflow",
      key: ROOT_A.slice(1),
      kind: "displaced",
      decided_by: "user-local",
      decided_by_name: "Local Settings (~/.kiro)",
    });
    recipesReply = { recipes: [workspaceRecipe(ROOT_A), workspaceRecipe(ROOT_B), recipe("goal")] };
    const panel = await render();
    expect(badges(panel, ROOT_A)).toEqual(["Replaced by Local Settings (~/.kiro)"]);
    expect(badges(panel, ROOT_B)).toEqual([]);
    expect(badges(panel, "bundled://goal")).toEqual([]);
    const rowB = panel.querySelector(`[data-recipe="${ROOT_B}"] .entry-badges`);
    expect(rowB?.classList.contains("hidden"), "a row with no badge shows no badge strip").toBe(
      true,
    );
  });

  it("adds and drops the badge on a kept row as the standing changes", async () => {
    recipesReply = { recipes: [workspaceRecipe(ROOT_A)] };
    const panel = await render();
    expect(badges(panel, ROOT_A)).toEqual([]);
    standing.files.set(ROOT_A.slice(1), {
      type: "workflow",
      key: ROOT_A.slice(1),
      kind: "disabled",
      decided_by: "workspace",
      decided_by_name: "Workspace",
    });
    renderRecipesPanel(panel);
    expect(badges(panel, ROOT_A)).toEqual(["Off by Workspace"]);
    const strip = panel.querySelector(`[data-recipe="${ROOT_A}"] .entry-badges`);
    expect(strip?.classList.contains("hidden")).toBe(false);
    standing.files.clear();
    renderRecipesPanel(panel);
    expect(badges(panel, ROOT_A)).toEqual([]);
  });
});

describe("a recipe KAS cannot launch", () => {
  const reason =
    "Invalid workflow: include 'review' (./review-seats.workflow.json): recipe was not resolved";

  it("says why on the row", async () => {
    recipesReply = { recipes: [{ ...recipe("fix-and-review"), validation_error: reason }] };
    const panel = await render();
    const line = panel.querySelector<HTMLElement>(
      '[data-recipe="bundled://fix-and-review"] [data-line="about"]',
    );
    expect(line?.textContent).toBe(reason);
    expect(line?.classList.contains("entry-sub-error")).toBe(true);
  });

  it("shows its description again once a re-read finds it fixed", async () => {
    recipesReply = { recipes: [{ ...recipe("fix-and-review"), validation_error: reason }] };
    const panel = await render();
    recipesReply = { recipes: [recipe("fix-and-review")] };
    dispatch({ type: "recipes_changed", chat_id: "" });
    await Promise.resolve();
    await Promise.resolve();
    const line = panel.querySelector<HTMLElement>(
      '[data-recipe="bundled://fix-and-review"] [data-line="about"]',
    );
    expect(line?.textContent).toBe("fix-and-review desc");
    expect(line?.classList.contains("entry-sub-error")).toBe(false);
  });

  it("a validation error adds its line above the inputs line, and a fixed recipe removes it", async () => {
    const { description: _d, ...bare } = recipe("fix-and-review", { prompt: "prompt" });
    recipesReply = { recipes: [{ ...bare, validation_error: reason }] };
    const panel = await render();
    const row = panel.querySelector<HTMLElement>('[data-recipe="bundled://fix-and-review"]');
    const lines = (): string[] =>
      [...(row?.querySelectorAll(".entry-sub") ?? [])].map((l) => l.textContent);
    expect(lines()).toEqual([reason, "Inputs: prompt"]);

    recipesReply = { recipes: [bare] };
    dispatch({ type: "recipes_changed", chat_id: "" });
    await Promise.resolve();
    await Promise.resolve();
    expect(panel.querySelector('[data-recipe="bundled://fix-and-review"]')).toBe(row);
    expect(lines()).toEqual(["Inputs: prompt"]);
    expect(row?.querySelector('[data-line="about"]')).toBeNull();
  });
});

describe("a recipes_changed invalidation", () => {
  it("re-reads the catalog while the list is on screen", async () => {
    recipesReply = { recipes: [recipe("goal")] };
    const panel = await render();
    expect(names(panel)).toEqual(["goal"]);

    recipesReply = { recipes: [recipe("goal"), recipe("review")] };
    dispatch({ type: "recipes_changed", chat_id: "" });
    await Promise.resolve();
    await Promise.resolve();
    expect(names(panel)).toEqual(["goal", "review"]);
  });

  it("does not re-read the catalog while the list is hidden", async () => {
    recipesReply = { recipes: [recipe("goal")] };
    const panel = await render();
    panel.classList.add("hidden");

    recipesReply = { recipes: [recipe("goal"), recipe("review")] };
    dispatch({ type: "recipes_changed", chat_id: "" });
    await Promise.resolve();
    await Promise.resolve();
    expect(names(panel)).toEqual(["goal"]);
  });
});

describe("the recipe row on the shared builder", () => {
  function rowFor(panel: HTMLElement, source: string): HTMLElement {
    const row = panel.querySelector<HTMLElement>(`[data-recipe="${source}"]`);
    if (row === null) {
      throw new Error(`no row rendered for ${source}`);
    }
    return row;
  }

  // Each case names its own recipe.

  it("is an inert entry whose two lines are the description and the declared inputs", async () => {
    // Not a door, and no button: the tab launches nothing itself.
    recipesReply = { recipes: [{ ...recipe("shape", { prompt: "prompt" }), built_in: true }] };
    const panel = await render();
    const row = rowFor(panel, "bundled://shape");

    expect(row.classList.contains("entry")).toBe(true);
    expect(row.querySelector(".entry-open")).toBeNull();
    expect(row.querySelector("button")).toBeNull();
    expect(row.querySelector(".entry-body")?.tagName).toBe("DIV");
    expect(row.querySelector(".entry-title")?.textContent).toBe("shape");
    expect(
      [...(row.querySelector(".entry-badges")?.children ?? [])].map((b) => b.textContent),
    ).toEqual(["bundled"]);
    expect(
      [...(row.querySelector(".entry-lines")?.children ?? [])].map((l) => l.textContent),
    ).toEqual(["shape desc", "Inputs: prompt"]);
  });

  it("a workflow with no description shows its inputs line alone", async () => {
    const { description: _d, ...bare } = recipe("no-desc", { tag: "string", branch: "string" });
    recipesReply = { recipes: [bare] };
    const panel = await render();
    const row = rowFor(panel, "bundled://no-desc");
    expect([...row.querySelectorAll(".entry-sub")].map((l) => l.textContent)).toEqual([
      "Inputs: tag, branch",
    ]);
  });

  it("draws the description alone when a recipe declares no inputs", async () => {
    recipesReply = { recipes: [recipe("plain")] };
    const panel = await render();
    const lines = [
      ...(rowFor(panel, "bundled://plain").querySelector(".entry-lines")?.children ?? []),
    ];
    expect(lines.map((l) => l.textContent)).toEqual(["plain desc"]);
  });
});

describe("the muted classes are gone rather than defined", () => {
  // `.text-muted` and `.text-sm` were on seven elements across four files and declared in no
  // stylesheet, so their text rendered at full primary ink. Each site takes its ink from its own
  // component rule instead.

  it("names neither class anywhere in authored source", () => {
    const offenders: string[] = [];
    for (const [path, text] of Object.entries(authoredSource)) {
      // The test file naming the classes in its own prose is not a use site.
      if (path.endsWith("recipes.test.ts")) {
        continue;
      }
      if (/\btext-muted\b|\btext-sm\b/.test(text)) {
        offenders.push(path.replace(/^\.\//, ""));
      }
    }
    expect(offenders).toEqual([]);
  });

  it("gives every former use site a component rule that carries its ink", () => {
    // `.run-id` and `.run-output-empty` were this page's own; the page renders the run CARD now, so
    // their equivalents live with the component. Both are still tertiary ink — that is what the
    // muted-class sweep is checking — they are just in the stylesheet that owns the element.
    expect(
      /color:\s*var\(--c-text-tertiary\)/.test(
        ruleBody(loadCSS("27-run-card.css"), ".run-output-val-empty"),
      ),
    ).toBe(true);
    // The run PAGE's note lives in the exec view, a different component with its own vocabulary
    // than the transcript's card.
    expect(
      /color:\s*var\(--c-text-tertiary\)/.test(
        ruleBody(loadCSS("31-exec-view.css"), ".ev-d-empty"),
      ),
    ).toBe(true);
    expect(
      /color:\s*var\(--c-text-tertiary\)/.test(ruleBody(loadCSS("24-find.css"), ".page-find-note")),
    ).toBe(true);
    expect(
      /color:\s*var\(--c-text-tertiary\)/.test(
        ruleBody(loadCSS("19-files.css"), ".fb-search-note"),
      ),
    ).toBe(true);
  });
});

// The filter, which this tab did not have.

describe("the filter", () => {
  it("narrows by name, case-insensitively", async () => {
    recipesReply = { recipes: [recipe("goal"), recipe("triage")] };
    expect(names(await render())).toEqual(["goal", "triage"]);
    expect(names(await render("GOA"))).toEqual(["goal"]);
  });

  it("reaches a description, a source and a declared input name", async () => {
    recipesReply = {
      recipes: [
        { name: "one", source: "bundled://one", description: "reviews a pull request" },
        { name: "two", source: "workspace/.kiro/flows/deploy.workflow.json" },
        { name: "three", source: "bundled://three", inputs: { branch: "string" } },
      ],
    };
    expect(names(await render("pull request"))).toEqual(["one"]);
    expect(names(await render("deploy.workflow"))).toEqual(["two"]);
    expect(names(await render("branch"))).toEqual(["three"]);
  });

  it("matches the badge a bundled row DISPLAYS", async () => {
    // Same rule docs.ts applies to its own badges: a reader types at what they can see.
    recipesReply = {
      recipes: [
        { name: "one", source: "bundled://one", built_in: true },
        { name: "two", source: "b://two" },
      ],
    };
    expect(names(await render("bundled"))).toEqual(["one"]);
  });

  it("cannot reach the node PLAN, which is raw JSON nobody types at", async () => {
    // Folding it in would match on punctuation and internal key names, so the box would be
    // answering a different question than it appears to ask.
    recipesReply = {
      recipes: [
        {
          name: "one",
          source: "bundled://one",
          plan: JSON.stringify({ nodeId: "n1", agentName: "reviewer" }),
        } as RecipesResponse["recipes"][0],
      ],
    };
    expect(names(await render("nodeId"))).toEqual([]);
    expect(names(await render(""))).toEqual(["one"]);
  });

  it("says NO MATCHES rather than claiming there are no workflows", async () => {
    // "No workflows available." under an active filter is the same lie docs.ts records for its
    // category text: they exist, they are one keystroke away.
    recipesReply = { recipes: [recipe("goal")] };
    const filtered = await render("zzzz");
    expect(filtered.textContent).toContain("No workflows match the filter");
    expect(filtered.textContent).not.toContain("No workflows available");
    recipesReply = { recipes: [] };
    expect((await render()).textContent).toContain("No workflows available");
  });

  it("reports its counts on every repaint, not only on the fetch", async () => {
    // The note describes what is on screen, so whichever caller changed what is on screen owes the
    // update — a filter change repaints too.
    const seen: { total: number; shown: number }[] = [];
    setRecipeCountsListener((c) => {
      seen.push(c);
    });
    recipesReply = { recipes: [recipe("goal"), recipe("triage")] };
    await render("goal");
    expect(seen.at(-1)).toEqual({ total: 2, shown: 1 });
    setRecipeCountsListener(() => undefined);
  });
});
