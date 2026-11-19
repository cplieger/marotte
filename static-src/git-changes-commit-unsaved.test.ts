// A typed commit message holds the reload a page of an old build owes (build-check.ts), across a
// repaint that replaces the box, until the message is cleared or committed.
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { renderCommitArea, type CommitDeps } from "./git-changes-commit.js";
import { _resetForTest } from "./build-check.js";
import { _resetForTest as resetPageReload, _setReloadForTest } from "./page-reload.js";
import { connectTo, nextTask } from "./__test-helpers__/build-skew.js";
import { _resetForTest as resetUnsaved } from "./unsaved.js";
import type { GitRepoStatus } from "./git-types.js";

const SAVE_FIRST = "marotte was updated. Save your changes, then reload.";

let reloads = 0;
let visibility: DocumentVisibilityState = "visible";
let stack: HTMLElement;
let host: HTMLElement;
let commitMessages: Map<string, string>;

const repo: GitRepoStatus = {
  repo: "marotte",
  is_repo: true,
  branch: "main",
  ahead: 0,
  behind: 0,
  files: [],
  has_dirty: true,
  stashes: 0,
};

function paint(): HTMLTextAreaElement {
  const deps: CommitDeps = { commitMessages, diffAbort: null, press: (b) => b };
  host.replaceChildren(renderCommitArea(repo, deps, 1));
  const box = host.querySelector<HTMLTextAreaElement>(".git-commit-input");
  if (box === null) {
    throw new Error("no commit box");
  }
  return box;
}

function type(box: HTMLTextAreaElement, text: string): void {
  box.value = text;
  box.dispatchEvent(new Event("input", { bubbles: true }));
}

/** The stack banner-stack.ts binds once per document, so it is made once and kept. */
function bannerStack(): HTMLElement {
  const held = document.getElementById("banner-stack");
  if (held !== null) {
    return held;
  }
  const made = document.createElement("div");
  made.id = "banner-stack";
  document.body.appendChild(made);
  return made;
}

function setVisibility(v: DocumentVisibilityState): void {
  visibility = v;
  document.dispatchEvent(new Event("visibilitychange"));
}

beforeEach(() => {
  reloads = 0;
  visibility = "visible";
  commitMessages = new Map();
  vi.spyOn(document, "visibilityState", "get").mockImplementation(() => visibility);
  stack = bannerStack();
  host = document.createElement("div");
  document.body.append(host);
  _setReloadForTest(() => {
    reloads++;
  });
});

afterEach(() => {
  _resetForTest();
  resetPageReload();
  resetUnsaved();
  host.remove();
  vi.restoreAllMocks();
});

describe("a commit message on a page of another build", () => {
  it("holds the hidden reload and shows the save line when visible", async () => {
    type(paint(), "fix: the thing");
    setVisibility("hidden");
    connectTo("ffffffffffffffff");
    await nextTask();
    expect(reloads).toBe(0);

    setVisibility("visible");
    expect(stack.querySelector(".banner-msg")?.textContent).toBe(SAVE_FIRST);
  });

  it("keeps holding across a repaint that carries the message into a new box", async () => {
    const box = paint();
    type(box, "fix: the thing");
    commitMessages.set(repo.repo, box.value);
    paint();
    setVisibility("hidden");
    connectTo("ffffffffffffffff");
    await nextTask();
    expect(reloads).toBe(0);
  });

  it("reloads a hidden page at once when the message is cleared", async () => {
    const box = paint();
    type(box, "fix: the thing");
    setVisibility("hidden");
    connectTo("ffffffffffffffff");

    type(box, "");
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });

  it("holds nothing for an empty box", async () => {
    paint();
    setVisibility("hidden");
    connectTo("ffffffffffffffff");
    await vi.waitFor(() => {
      expect(reloads).toBe(1);
    });
  });
});
