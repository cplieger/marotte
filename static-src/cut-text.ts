const signs = new Intl.Segmenter(undefined, { granularity: "grapheme" });

/** `text`, cut after `max` signs with an ellipsis. A sign is what a reader sees as one: an emoji sequence, a flag or a
 *  letter with its marks counts once and is never cut inside. */
export function cutText(text: string, max: number): string {
  let n = 0;
  for (const { index } of signs.segment(text)) {
    if (n === max) {
      return `${text.slice(0, index).trimEnd()}…`;
    }
    n++;
  }
  return text;
}
