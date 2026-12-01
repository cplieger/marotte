// A write sent outside an action holds a pending reload until it settles, whatever its answer.

import { describe, it, expect } from "vitest";
import { sentWrite, writesUnanswered } from "./pending-writes.js";

describe("sentWrite", () => {
  it("counts a write until it is answered", async () => {
    let answer!: (r: Response) => void;
    const sending = sentWrite(
      new Promise<Response>((resolve) => {
        answer = resolve;
      }),
    );
    expect(writesUnanswered()).toBe(1);

    answer(new Response("{}", { status: 400 }));
    await expect(sending).resolves.toMatchObject({ status: 400 });
    expect(writesUnanswered()).toBe(0);
  });

  it("stops counting a write that failed, and passes its error on", async () => {
    let fail!: (e: Error) => void;
    const sending = sentWrite(
      new Promise<Response>((_resolve, reject) => {
        fail = reject;
      }),
    );
    expect(writesUnanswered()).toBe(1);

    fail(new TypeError("Failed to fetch"));
    await expect(sending).rejects.toThrow("Failed to fetch");
    expect(writesUnanswered()).toBe(0);
  });
});
