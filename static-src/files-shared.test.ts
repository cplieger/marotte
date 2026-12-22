import { describe, it, expect } from "vitest";
import { formatSize, joinPath, parentPath, sortEntries } from "./files-shared.js";

describe("formatSize", () => {
  const cases: [number, string][] = [
    [0, "0 B"],
    [1, "1 B"],
    [512, "512 B"],
    [1023, "1023 B"],
    [1024, "1.0 KB"],
    [1536, "1.5 KB"],
    [10240, "10.0 KB"],
    [1048576, "1.0 MB"],
    [1572864, "1.5 MB"],
    [1073741824, "1.0 GB"],
    [1610612736, "1.5 GB"],
  ];

  for (const [input, expected] of cases) {
    it(`formats ${String(input)} bytes as "${expected}"`, () => {
      expect(formatSize(input)).toBe(expected);
    });
  }
});

// The space is container-absolute, not rootless.
describe("joinPath", () => {
  const cases: [string, string, string][] = [
    ["/", "workspace", "/workspace"],
    ["/", "file.txt", "/file.txt"],
    ["/workspace", "marotte", "/workspace/marotte"],
    ["/workspace/marotte", "static-src", "/workspace/marotte/static-src"],
    ["/workspace/", "marotte", "/workspace/marotte"],
    ["/workspace//", "marotte", "/workspace/marotte"],
  ];

  for (const [base, name, expected] of cases) {
    it(`joins "${base}" + "${name}" → "${expected}"`, () => {
      expect(joinPath(base, name)).toBe(expected);
    });
  }
});

describe("parentPath", () => {
  const cases: [string, string][] = [
    ["/", "/"],
    ["", "/"],
    ["/workspace", "/"],
    ["/workspace/marotte", "/workspace"],
    ["/workspace/marotte/static-src", "/workspace/marotte"],
    ["/a/b/c/d", "/a/b/c"],
  ];

  for (const [input, expected] of cases) {
    it(`parent of "${input}" → "${expected}"`, () => {
      expect(parentPath(input)).toBe(expected);
    });
  }
});

describe("sortEntries", () => {
  const cases: { desc: string; input: { name: string; isDir: boolean }[]; expected: string[] }[] = [
    {
      desc: "directories before files",
      input: [
        { name: "file.txt", isDir: false },
        { name: "dir", isDir: true },
      ],
      expected: ["dir", "file.txt"],
    },
    {
      desc: "alphabetical within same type",
      input: [
        { name: "banana", isDir: false },
        { name: "apple", isDir: false },
        { name: "cherry", isDir: false },
      ],
      expected: ["apple", "banana", "cherry"],
    },
    {
      desc: "dirs sorted among dirs, files among files",
      input: [
        { name: "z-file", isDir: false },
        { name: "b-dir", isDir: true },
        { name: "a-file", isDir: false },
        { name: "a-dir", isDir: true },
      ],
      expected: ["a-dir", "b-dir", "a-file", "z-file"],
    },
    {
      desc: "empty array",
      input: [],
      expected: [],
    },
    {
      desc: "single entry",
      input: [{ name: "only", isDir: false }],
      expected: ["only"],
    },
  ];

  for (const { desc, input, expected } of cases) {
    it(desc, () => {
      const result = sortEntries(input);
      expect(result.map((e) => e.name)).toEqual(expected);
    });
  }

  it("does not mutate the original array", () => {
    const original = [
      { name: "b", isDir: false },
      { name: "a", isDir: true },
    ];
    const copy = [...original];
    sortEntries(original);
    expect(original).toEqual(copy);
  });
});
