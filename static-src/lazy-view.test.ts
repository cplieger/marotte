import { ActionError } from "@cplieger/reactive/actions";
import { describe, expect, it, vi } from "vitest";

import { moduleNotLoaded } from "./lazy-view.js";

describe("moduleNotLoaded", () => {
  it("rejects a module that did not arrive as a network failure, which a switch tries again", async () => {
    const run = vi.fn();
    const load = Promise.reject(new TypeError("Failed to fetch")).then(run, moduleNotLoaded);
    await expect(load).rejects.toBeInstanceOf(ActionError);
    await expect(load).rejects.toMatchObject({ status: 0, code: "network" });
    expect(run).not.toHaveBeenCalled();
  });
});
