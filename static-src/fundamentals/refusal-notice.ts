// The notice a card holds when a hook refused the call that would have started it: @cplieger/ui's danger notice,
// the short line as its head and the refusal's full text under it. A refused launch has no page of its own, so this
// is the one place a reader sees the whole text.

import { el } from "@cplieger/reactive";

/** Build the notice. Every part is written with `textContent`, so markup in a hook's message stays text. Blank lines
 *  split `text` into paragraphs; a single line break stays a break. */
export function buildRefusalNotice(head: string, text: string): HTMLDivElement {
  const body = el("div", {}, el("strong", {}, head));
  for (const para of text.trim().split(/\n\s*\n/)) {
    const lines = para.trim().split("\n");
    if (lines.length === 1 && lines[0] === "") {
      continue;
    }
    const p = el("p");
    lines.forEach((line, i) => {
      if (i > 0) {
        p.append(el("br"));
      }
      p.append(line);
    });
    body.append(p);
  }
  const notice = el("div", { className: "cp-notice" }, body) as HTMLDivElement;
  notice.dataset["tone"] = "danger";
  return notice;
}
