import { ActionError } from "@cplieger/reactive/actions";
import { describe, expect, it, vi } from "vitest";

import { withModule } from "./lazy-view.js";

describe("withModule", () => {
  it("runs with the module", async () => {
    const run = vi.fn();
    await withModule(Promise.resolve({ a: 1 }), new AbortController().signal, run);
    expect(run).toHaveBeenCalledWith({ a: 1 });
  });

  it("runs nothing when the reader has gone on meanwhile", async () => {
    const run = vi.fn();
    const away = new AbortController();
    const load = withModule(Promise.resolve({}), away.signal, run);
    away.abort();
    await load;
    expect(run).not.toHaveBeenCalled();
  });

  it("rejects a module that did not arrive as a network failure, which a switch tries again", async () => {
    const run = vi.fn();
    const load = withModule(
      Promise.reject(new TypeError("Failed to fetch")),
      new AbortController().signal,
      run,
    );
    await expect(load).rejects.toBeInstanceOf(ActionError);
    await expect(load).rejects.toMatchObject({ status: 0, code: "network" });
    expect(run).not.toHaveBeenCalled();
  });

  it("leaves a fault of the view itself as it is", async () => {
    const fault = new Error("a defect");
    await expect(
      withModule(Promise.resolve({}), new AbortController().signal, () => {
        throw fault;
      }),
    ).rejects.toBe(fault);
  });
});
