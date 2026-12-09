import { afterEach, describe, expect, it } from "vitest";

import { composerSource } from "./composer-state.js";
import { mountComposerSource } from "./composer-source.js";

afterEach(() => {
  composerSource.value = "";
  document.body.replaceChildren();
});

describe("the composer's source line", () => {
  it("names the app whose suggestion the draft is, and hides for the reader's own words", () => {
    const line = document.createElement("p");
    document.body.append(line);
    const stop = mountComposerSource(line);
    expect(line.hidden).toBe(true);
    composerSource.value = "weather";
    expect(line.hidden).toBe(false);
    expect(line.textContent).toBe("from weather app");
    composerSource.value = "";
    expect(line.hidden).toBe(true);
    stop();
  });
});
