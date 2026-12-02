// A refused launch's notice: @cplieger/ui's danger notice, the short line as its head and the refusal's full text
// under it, written as text.

import { describe, it, expect } from "vitest";
import { buildRefusalNotice } from "./refusal-notice.js";

const LONG = `destructive-guard: blocked [git-commit] ${"a commit needs a landing marker. ".repeat(20)}`;

describe("buildRefusalNotice", () => {
  it("heads a danger notice with the short line and puts every paragraph of the text under it", () => {
    const n = buildRefusalNotice(
      "Blocked by a hook: destructive-guard [git-commit]",
      `intro\n\n${LONG}\nline two`,
    );
    expect(n.classList.contains("cp-notice")).toBe(true);
    expect(n.dataset["tone"]).toBe("danger");
    expect(n.querySelector("strong")?.textContent).toBe(
      "Blocked by a hook: destructive-guard [git-commit]",
    );
    const paras = [...n.querySelectorAll("p")];
    expect(paras.map((p) => p.textContent)).toEqual(["intro", `${LONG}line two`]);
    // A single line break inside a paragraph stays a break.
    expect(paras[1]?.querySelectorAll("br")).toHaveLength(1);
  });

  it("writes markup in the text as text", () => {
    const n = buildRefusalNotice(
      "Blocked by a hook",
      "<HOOK_INSTRUCTION>\n<img src=x onerror=alert(1)>\n</HOOK_INSTRUCTION>",
    );
    expect(n.querySelector("img")).toBeNull();
    expect(n.querySelector("p")?.textContent).toBe(
      "<HOOK_INSTRUCTION><img src=x onerror=alert(1)></HOOK_INSTRUCTION>",
    );
  });

  it("holds the head alone when the text is empty", () => {
    const n = buildRefusalNotice("Blocked by a hook", " \n");
    expect(n.querySelectorAll("p")).toHaveLength(0);
    expect(n.textContent).toBe("Blocked by a hook");
  });
});
