/**
 * What does not show as itself in text: controls (a tab renders as spaces), format characters (bidi overrides and
 * isolates, zero-width), private-use, lone surrogates, line and paragraph separators, every space but U+0020, the
 * default-ignorables (variation selectors, tags, fillers), and the Braille blank.
 */
const HIDDEN =
  "[\\p{Cc}\\p{Cf}\\p{Co}\\p{Cs}\\p{Zl}\\p{Zp}\\p{Default_Ignorable_Code_Point}]|[^\\P{Zs} ]|\\u2800";

export const HIDDEN_RUNE = new RegExp(HIDDEN, "u");

/** A symbol beyond those of a keyboard, whose `~`, `$` and `>` a shell reads. */
const PICTURED = "[^\\P{S}\\u0000-\\u007F]";

/** A colour selector right after a pictured symbol and a joiner between two only draw the emoji; the last group is what
 *  hides. */
const HIDDEN_OUTSIDE_EMOJI = new RegExp(
  `(?<=${PICTURED})\\uFE0F|(?<=${PICTURED}\\uFE0F?)\\u200D(?=${PICTURED})|(${HIDDEN})`,
  "gu",
);

/**
 * `s` with each character that does not show as itself written as its code point, `<U+202E>`, so what a person reads
 * before they allow it is what runs. LF and tab stay, but not in a `path`. The server's twin is `markHidden`
 * (`internal/translate/display_text.go`).
 */
export function markHidden(s: string, path = false): string {
  return s.replace(HIDDEN_OUTSIDE_EMOJI, (c: string, hidden: string | undefined) =>
    hidden === undefined || (!path && (c === "\n" || c === "\t"))
      ? c
      : `<U+${(c.codePointAt(0) ?? 0).toString(16).toUpperCase().padStart(4, "0")}>`,
  );
}
