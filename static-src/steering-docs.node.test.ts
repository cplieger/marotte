// The client names a steering document as the server's `steeringDocName` does
// (internal/translate/steering_inclusion_test.go holds the same table), or the box's title falls
// back to plain text.

import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { afterEach, describe, expect, it } from "vitest";
import { docName, docTarget } from "./steering-docs.js";
import {
  cleanAbsPath,
  isKiroSteeringDoc,
  setAdditionalDirectories,
  setKiroSteeringDir,
  setWorkspaceRoot,
  _resetForTest as resetWorkspace,
} from "./workspace.js";

describe("docName", () => {
  it.each([
    ["file:///w/.kiro/steering/go.md", "go.md"],
    ["file:///w/.kiro/steering/my%20notes.md", "my notes.md"],
    ["kiro-default-steering", "kiro-default-steering"],
    ["file:///", "file:///"],
    ["file://elsewhere/w/go.md", "file://elsewhere/w/go.md"],
    ["file://localhost/w/go.md", "go.md"],
    ["file:/w/go.md", "file:/w/go.md"],
    ["file:///w/.kiro/steering/", "steering"],
    ["client:sess_79643ff5-74a8-49d5-a321-6a3698d6d9ad:marotte", "marotte"],
    ["client:sess_1:", "client"],
    ["client:no-name", "client"],
    ["client:", "client"],
  ])("names %s as %s", (id, want) => {
    expect(docName(id)).toBe(want);
  });
});

describe("docTarget", () => {
  afterEach(() => {
    resetWorkspace();
  });

  it.each([
    ["file:///workspace/.kiro/steering/go.md", "/workspace/.kiro/steering/go.md"],
    ["file:///extra/.kiro/steering/go.md", "/extra/.kiro/steering/go.md"],
    [
      "file:///config/home/.kiro/steering/environment.md",
      "/config/home/.kiro/steering/environment.md",
    ],
    [
      "file:///config/home/.kiro/steering/team/my%20notes.md",
      "/config/home/.kiro/steering/team/my notes.md",
    ],
    [
      "file:///config/home/.kiro/steering//team/./notes/../environment.md",
      "/config/home/.kiro/steering/team/environment.md",
    ],
    ["file:///uploads/plan.md", "/uploads/plan.md"],
    ["file:///config/home/.kiro/steering/notes.txt", null],
    ["file:///workspace/..%2F..%2Fetc/x.md", null],
    ["file:///config/notes.md", null],
    ["file:///config/home/.kiro/steering/%2E%2E/settings/x.md", null],
    ["file:///config/home/.kiro/settings/x.md", null],
    ["file:///etc/go.md", null],
    ["client:sess_79643ff5-74a8-49d5-a321-6a3698d6d9ad:marotte", null],
    ["kiro-default-steering", null],
  ])("opens %s at %s", (id, want) => {
    setWorkspaceRoot("/workspace");
    setAdditionalDirectories(["/extra"]);
    setKiroSteeringDir("/config/home/.kiro/steering");
    expect(docTarget(id)).toBe(want);
  });

  it("opens no global steering document before the handshake names the folder", () => {
    setWorkspaceRoot("/workspace");
    expect(docTarget("file:///config/home/.kiro/steering/environment.md")).toBeNull();
  });

  it("treats a / work dir as no mount", () => {
    setWorkspaceRoot("/");
    expect(docTarget("file:///etc/go.md")).toBeNull();
  });
});

// The client half of the steering-shape contract; internal/filebrowse's TestKiroSteering_ShapesMatchTheContract
// reads the same file against the server's grant, cleaning each path as the file API does.
describe("isKiroSteeringDoc", () => {
  const here = dirname(fileURLToPath(import.meta.url));
  const shapes = JSON.parse(
    readFileSync(join(here, "../internal/filebrowse/testdata/kiro-steering-shapes.json"), "utf8"),
  ) as { steering_dir: string; paths: { path: string; granted: boolean }[] };

  afterEach(() => {
    resetWorkspace();
  });

  it.each(shapes.paths)("answers $path as the server does", ({ path, granted }) => {
    expect(isKiroSteeringDoc(cleanAbsPath(path), shapes.steering_dir)).toBe(granted);
    setKiroSteeringDir(shapes.steering_dir);
    expect(docTarget(`file://${encodeURI(path)}`)).toBe(granted ? cleanAbsPath(path) : null);
  });
});

describe("cleanAbsPath", () => {
  it.each([
    ["/a//b/./c/", "/a/b/c"],
    ["/a/b/../c", "/a/c"],
    ["/../../etc", "/etc"],
    ["", "/"],
    ["/", "/"],
  ])("cleans %s to %s", (raw, want) => {
    expect(cleanAbsPath(raw)).toBe(want);
  });
});
