import { ActionError } from "@cplieger/reactive/actions";
import { describe, expect, it, vi } from "vitest";

import { withModule } from "./lazy-view.js";

describe("withModule", () => {
  it("runs with the module", async () => {
    const run = vi.fn();
    await withModule(Promise.resolve({ a: 1 }), run);
    expect(run).toHaveBeenCalledWith({ a: 1 });
  });

  it("rejects a module that did not arrive as a network failure, which a switch tries again", async () => {
    const run = vi.fn();
    const load = withModule(Promise.reject(new TypeError("Failed to fetch")), run);
    await expect(load).rejects.toBeInstanceOf(ActionError);
    await expect(load).rejects.toMatchObject({ status: 0, code: "network" });
    expect(run).not.toHaveBeenCalled();
  });

  it("leaves a fault of the view itself as it is", async () => {
    const fault = new Error("a defect");
    await expect(
      withModule(Promise.resolve({}), () => {
        throw fault;
      }),
    ).rejects.toBe(fault);
  });
});
