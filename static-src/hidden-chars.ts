/**
 * What does not show as itself in text: controls (a tab renders as spaces), format characters (bidi overrides and
 * isolates, zero-width), private-use, lone surrogates, line and paragraph separators, every space but U+0020, and the
 * default-ignorables (variation selectors, tags, fillers).
 */
const HIDDEN =
  "[\\p{Cc}\\p{Cf}\\p{Co}\\p{Cs}\\p{Zl}\\p{Zp}\\p{Default_Ignorable_Code_Point}]|[^\\P{Zs} ]";

export const HIDDEN_RUNE = new RegExp(HIDDEN, "u");

/** A colour selector right after a symbol and a joiner between two only draw the emoji; the last group is what hides. */
const HIDDEN_OUTSIDE_EMOJI = new RegExp(
  `(?<=\\p{S})\\uFE0F|(?<=[\\p{S}\\uFE0F])\\u200D(?=\\p{S})|(${HIDDEN})`,
  "gu",
);

/**
 * `s` with each character that does not show as itself written as its code point, `<U+202E>`, so what a person reads
 * before they allow it is what runs. LF and tab stay, CRLF becomes LF. The server's twin is `markHidden`
 * (`internal/translate/display_text.go`).
 */
export function markHidden(s: string): string {
  return s
    .replaceAll("\r\n", "\n")
    .replace(HIDDEN_OUTSIDE_EMOJI, (c: string, hidden: string | undefined) =>
      hidden === undefined || c === "\n" || c === "\t"
        ? c
        : `<U+${(c.codePointAt(0) ?? 0).toString(16).toUpperCase().padStart(4, "0")}>`,
    );
}
