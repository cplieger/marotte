import { afterEach, describe, expect, it } from "vitest";
import {
  holdOnPage,
  holdUnsaved,
  recheckUnsaved,
  unsavedOwners,
  _resetForTest,
} from "./unsaved.js";

const roots: Element[] = [];

function mountedRoot(): HTMLDivElement {
  const root = document.createElement("div");
  roots.push(root);
  return root;
}

afterEach(() => {
  for (const root of roots.splice(0)) {
    root.remove();
  }
  _resetForTest();
});

// A dropped hold's predicate is never asked again, even with its root back on the page. The
// caller's predicate keeps `root` reachable here, as the schedule picker's closures do.
describe("holdOnPage", () => {
  it("drops the hold once its root has left the page", async () => {
    const root = mountedRoot();
    let asked = 0;
    holdOnPage("a form", root, () => {
      asked++;
      return true;
    });
    document.body.append(root);
    await Promise.resolve();
    recheckUnsaved();
    expect(unsavedOwners()).toEqual(["a form"]);

    root.remove();
    recheckUnsaved();
    expect(unsavedOwners()).toEqual([]);
    asked = 0;
    document.body.append(root);
    holdUnsaved("another form", () => false);
    recheckUnsaved();
    expect(unsavedOwners()).toEqual([]);
    expect(asked).toBe(0);
  });

  it("drops the hold of a root mounted in the task that built it, at the next hold after removal", async () => {
    const root = mountedRoot();
    let asked = 0;
    holdOnPage("a form", root, () => {
      asked++;
      return true;
    });
    document.body.append(root);
    await Promise.resolve();
    root.remove();
    holdUnsaved("another form", () => false);

    document.body.append(root);
    recheckUnsaved();
    expect(unsavedOwners()).toEqual([]);
    expect(asked).toBe(0);
  });

  it("keeps the hold of a root not yet on the page", async () => {
    const root = mountedRoot();
    holdOnPage("a form", root, () => true);
    await Promise.resolve();
    holdUnsaved("another form", () => false);
    recheckUnsaved();
    expect(unsavedOwners()).toEqual([]);

    document.body.append(root);
    recheckUnsaved();
    expect(unsavedOwners()).toEqual(["a form"]);
  });
});
