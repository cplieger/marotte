import { describe, it, expect } from "vitest";
import fc from "fast-check";
import { gate } from "./url-safety.js";

const base = new URL("https://marotte.example/chat/c1");

describe("gate", () => {
  it("admits http and https, and links the parsed address", () => {
    expect(gate("https://auth.example.com/oauth?code=1")?.url.href).toBe(
      "https://auth.example.com/oauth?code=1",
    );
    expect(gate("http://localhost:8080/callback")?.url.href).toBe("http://localhost:8080/callback");
    expect(gate("HTTPS://Example.com")?.url.href).toBe("https://example.com/");
    expect(gate("  https://example.com/a  ")?.url.href).toBe("https://example.com/a");
    expect(gate("\u0001https://example.com/a\r\n")?.url.href).toBe("https://example.com/a");
  });

  it("reads //host as https", () => {
    expect(gate("//cdn.example.com/x")?.url.href).toBe("https://cdn.example.com/x");
  });

  it("refuses every other scheme and an empty address", () => {
    for (const u of [
      "file:///etc/passwd",
      "javascript:alert(1)",
      "JavaScript:void(0)",
      "data:text/html,<script>",
      "vbscript:MsgBox",
      "ftp://example.com",
      "vscode://open",
      "blob:https://example.com/id",
      "tel:+1234567890",
      "",
      "   ",
    ]) {
      expect(gate(u), u).toBeNull();
    }
  });

  it("admits mailto only when asked", () => {
    expect(gate("mailto:user@example.com")).toBeNull();
    expect(gate("mailto:user@example.com", { mailto: true })?.url.href).toBe(
      "mailto:user@example.com",
    );
  });

  // The host a reader sees must be the host that opens.
  it("refuses an address whose authority holds user info, even empty", () => {
    for (const u of [
      "https://github.com@evil.example/",
      "https://user:pw@example.com/",
      "https://@evil.example/",
      "https:@evil.example/",
      "https:///@evil.example/",
      "//github.com@evil.example/",
    ]) {
      expect(gate(u), u).toBeNull();
    }
    expect(gate("https://example.com/path@x?q=a@b#c@d")?.url.host).toBe("example.com");
  });

  it("refuses a backslash, a control character or a bidi control anywhere", () => {
    for (const u of [
      "https://good.example\\@evil.example/",
      "https:\\\\evil.example/x",
      "https://git\thub.com/",
      "https://a\nb.example/",
      "https://exa\u0001mple.com/",
      "https://example.com/a\u0001b",
      "https://example.com/\u007f",
      "https://example.com/\u0085",
      "https://example.com/\u202egnp.exe",
      "https://example.com/\u2066x",
      "java\tscript:alert(1)",
    ]) {
      expect(gate(u), JSON.stringify(u)).toBeNull();
    }
  });

  it("resolves a relative address only against a web base, never with a dot segment", () => {
    expect(gate("/api/x")).toBeNull();
    expect(gate("/api/x", { base })).toEqual({
      url: new URL("https://marotte.example/api/x"),
      relative: true,
    });
    expect(gate("#end", { base })?.url.href).toBe("https://marotte.example/chat/c1#end");
    for (const u of ["../x", "./x", "a/../b", "/a/%2e%2e/b", "/a/.%2E/b"]) {
      expect(gate(u, { base }), u).toBeNull();
    }
    expect(gate("x", { base: new URL("file:///tmp/") })).toBeNull();
  });
});

describe("gate properties", () => {
  const blocked = ["javascript:", "vbscript:", "data:", "file:"] as const;

  it("refuses a blocked scheme after any lead of controls or spaces", () => {
    const lead = fc
      .array(
        fc.integer({ min: 0x00, max: 0x20 }).map((c) => String.fromCharCode(c)),
        { maxLength: 8 },
      )
      .map((chars) => chars.join(""));
    fc.assert(
      fc.property(lead, fc.constantFrom(...blocked), fc.string(), (pre, scheme, rest) => {
        expect(gate(pre + scheme + rest, { base, mailto: true })).toBeNull();
      }),
      { numRuns: 500 },
    );
  });

  it("refuses any absolute scheme outside http, https and mailto", () => {
    const alpha = fc.constantFrom(..."abcdefghijklmnopqrstuvwxyz".split(""));
    const schemeChar = fc.constantFrom(..."abcdefghijklmnopqrstuvwxyz0123456789+.-".split(""));
    const scheme = fc
      .tuple(alpha, fc.array(schemeChar, { maxLength: 12 }))
      .map(([head, rest]) => head + rest.join(""))
      .filter((s) => s !== "http" && s !== "https" && s !== "mailto");
    fc.assert(
      fc.property(scheme, fc.string(), (s, rest) => {
        expect(gate(`${s}:${rest}`, { base, mailto: true })).toBeNull();
      }),
      { numRuns: 1000 },
    );
  });

  it("refuses a web address with a refused character inside it", () => {
    const refused = fc.constantFrom(
      "\\",
      "\t",
      "\n",
      "\r",
      "\u0000",
      "\u001f",
      "\u007f",
      "\u009f",
      "\u061c",
      "\u200f",
      "\u202a",
      "\u2069",
    );
    const part = fc.stringMatching(/^[a-z0-9./?#=&-]{0,12}$/);
    fc.assert(
      fc.property(part, refused, part, (a, c, b) => {
        expect(gate(`https://example.com/${a}${c}x${b}`, { base })).toBeNull();
      }),
      { numRuns: 500 },
    );
  });

  it("an admitted web address names the host its text names", () => {
    const label = fc.stringMatching(/^[a-z][a-z0-9-]{0,10}$/);
    const path = fc.stringMatching(/^[a-z0-9/._~-]{0,20}$/);
    fc.assert(
      fc.property(label, label, path, (sub, root, p) => {
        const host = `${sub}.${root}.example`;
        expect(gate(`https://${host}/${p}`)?.url.host).toBe(host);
      }),
      { numRuns: 500 },
    );
  });
});
