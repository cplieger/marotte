// The link gate: the verdict on an address marotte does not control (an agent's markdown, a diagram, an MCP server,
// a forge's API answer, a repository's remote, a kiro-cli notice) before it becomes an `href`. Every such link writes
// the gated URL, never the raw string. The server checks the schemes it hands out too; this is the client's layer.

/** An address the gate admitted. */
export interface Gated {
  /** The URL the gate checked; a link writes its `href`. */
  readonly url: URL;
  /** The address named no scheme and no host, and resolved against `base`. */
  readonly relative: boolean;
}

const WEB = new Set(["http:", "https:"]);
const SCHEME = /^([a-z][a-z0-9+.-]*):/i;
// The URL parser deletes a tab or newline and reads a backslash as a slash, so the host it finds can differ from the
// one a reader sees; the other C0 and C1 controls and the bidi controls hide or reorder what the reader sees.
// eslint-disable-next-line no-control-regex -- the control ranges are the point.
const REFUSED = /[\u0000-\u001f\u007f-\u009f\u061c\u200e\u200f\u202a-\u202e\u2066-\u2069\\]/;
// The URL Standard's single- and double-dot path segments, lowercased.
const DOT_SEGMENTS = new Set([".", "%2e", "..", ".%2e", "%2e.", "%2e%2e"]);

function surrounding(c: string): boolean {
  return c <= " " || /\s/.test(c);
}

// A scan, not an anchored regex, which backtracks over a long inner run of whitespace in time quadratic in its length.
function trimmed(raw: string): string {
  let start = 0;
  let end = raw.length;
  while (start < end && surrounding(raw.charAt(start))) {
    start += 1;
  }
  while (end > start && surrounding(raw.charAt(end - 1))) {
    end -= 1;
  }
  return raw.slice(start, end);
}

// `new URL` in a try, not `URL.parse`, which Safari has only since 18.
function parse(text: string, base?: URL): URL | null {
  let url: URL;
  try {
    url = new URL(text, base);
  } catch {
    return null;
  }
  return url.username === "" && url.password === "" ? url : null;
}

// The parser splits user info off at an `@` in the authority, and an empty one leaves `username` and `password`
// empty, so the text itself is read for it. A web scheme's authority starts after any run of slashes, none included.
function holdsUserInfo(text: string, scheme: string): boolean {
  let rest = text.slice(scheme.length + 1);
  if (WEB.has(`${scheme}:`)) {
    rest = rest.replace(/^\/*/, "");
  } else if (rest.startsWith("//")) {
    rest = rest.slice(2);
  } else {
    return false;
  }
  const end = rest.search(/[/?#]/);
  return (end < 0 ? rest : rest.slice(0, end)).includes("@");
}

function hasDotSegment(text: string): boolean {
  const end = text.search(/[?#]/);
  const path = end < 0 ? text : text.slice(0, end);
  return path.split("/").some((segment) => DOT_SEGMENTS.has(segment.toLowerCase()));
}

/**
 * Judges an address as written: `null` refuses it. Surrounding whitespace and controls are trimmed; a C0 or C1
 * control, DEL, a bidi control or a backslash left anywhere refuses it, as does an `@` before the host, even with no
 * user name or password. Only `http:` and `https:` pass, and `mailto:` with `mailto`; `//host` reads as `https:`. A
 * relative address passes only with `base`, and never with a `.` or `..` segment in any spelling the URL Standard
 * reads as one, since resolving would hide it.
 */
export function gate(
  raw: string,
  options: { readonly base?: URL; readonly mailto?: boolean } = {},
): Gated | null {
  const text = trimmed(raw);
  if (text === "" || REFUSED.test(text)) {
    return null;
  }
  const scheme = SCHEME.exec(text)?.[1]?.toLowerCase();
  if (scheme !== undefined) {
    const admitted = WEB.has(`${scheme}:`) || (scheme === "mailto" && options.mailto === true);
    const url = admitted && !holdsUserInfo(text, scheme) ? parse(text) : null;
    return url === null ? null : { url, relative: false };
  }
  if (text.startsWith("//")) {
    const absolute = `https:${text}`;
    const url = holdsUserInfo(absolute, "https") ? null : parse(absolute);
    return url === null ? null : { url, relative: false };
  }
  if (options.base === undefined || hasDotSegment(text)) {
    return null;
  }
  const url = parse(text, options.base);
  // A `file:` or other non-web base would carry the address off the web.
  return url === null || !WEB.has(url.protocol) ? null : { url, relative: true };
}
