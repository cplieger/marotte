// What the inline block and the full-screen view share about a pele-drawn SVG (https://pele.run): the render options
// that meet the "App responsibilities" of pele's security policy, the post-render pass over the inserted SVG, and
// the export.

import type * as PeleModule from "pele/lazy";
import type { MountOptions, Mounted, RenderResult } from "pele/lazy";
import { el } from "@cplieger/reactive";
import { gate } from "./url-safety.js";
import { formDiagramLink } from "./link-guard.js";

export type Pele = typeof PeleModule;

/** A mount that drew its text. pele's `result` is undefined only "if nothing could be drawn yet"
 *  (https://pele.run/api), so once set it stays set: a failed redraw keeps the last drawing. */
export type DrawnMount = Mounted & { readonly result: RenderResult };

/** pele's `mount` reports a text it cannot draw on the handle (`error`), never by throwing. */
export function isDrawn(mounted: Mounted): mounted is DrawnMount {
  return mounted.result !== undefined;
}

let pele: Pele | null = null;

/** pele's lazy entry once imported, else null; a diagram type's own chunk still needs `load`. */
export function loadedPele(): Pele | null {
  return pele;
}

/** Import pele's lazy entry. The page's module map makes a repeat call free once it has loaded, and refetches
 *  after a failed fetch, so nothing here caches either outcome. */
export async function loadPele(): Promise<Pele> {
  pele = await import("pele/lazy");
  return pele;
}

/** Constant and trusted (pele's security policy: never fill `options` or `options.config` from the diagram). No `icons`
 *  resolver, because pele inserts its markup unfiltered. `imageSchemes: []` keeps only relative images, which the
 *  page CSP's `img-src 'self' data:` would hold to this origin anyway. `linkSchemes` are the schemes `adoptSvg`'s link gate
 *  admits (pele's default adds `tel`), and `adoptSvg` still gates each link. */
export const RENDER_OPTIONS = {
  imageSchemes: [],
  linkSchemes: ["http", "https", "mailto"],
  linkRel: "noopener noreferrer",
  // The chat's prose size (`--fs-md`), where pele's 16px default drew labels a size above the text around them.
  fontSize: 14,
} as const satisfies MountOptions;

let idSeq = 0;

/** A prefix no element id the app owns starts with, unique per drawing. */
export function nextIdPrefix(): string {
  idSeq++;
  return `mmd${String(idSeq)}-`;
}

/** The accessible name a diagram with no `accTitle` gets; pele's `aria-roledescription` names the kind beside it. */
const UNTITLED_LABEL = "Mermaid diagram";

/** The diagram's `accTitle`, or null when it has none. */
export function diagramTitle(svg: SVGSVGElement): string | null {
  const title = svg.querySelector(":scope > title")?.textContent.trim() ?? "";
  return title === "" ? null : title;
}

/**
 * Make the SVG pele just inserted into `host` safe and nameable in this page; returns it, or null when there is none.
 * Every id is prefixed: pele copies diagram names into ids (a click target, a node), and an untrusted `id="composer"`
 * would shadow the app's own element for `getElementById` and on `window`. Run synchronously after each insert.
 */
export function adoptSvg(host: HTMLElement, prefix: string): SVGSVGElement | null {
  const svg = host.querySelector(":scope > svg");
  if (!(svg instanceof SVGSVGElement)) {
    return null;
  }
  for (const node of svg.querySelectorAll("[id]")) {
    node.id = prefix + node.id;
  }
  for (const attr of ["aria-labelledby", "aria-describedby"]) {
    const refs = svg.getAttribute(attr);
    if (refs !== null) {
      svg.setAttribute(
        attr,
        refs
          .split(/\s+/)
          .filter((r) => r !== "")
          .map((r) => prefix + r)
          .join(" "),
      );
    }
  }
  // `img` makes every child presentational: a drawing with links keeps pele's `graphics-document` role, or its links
  // could be focused but never announced.
  if (svg.querySelector("a") === null) {
    svg.setAttribute("role", "img");
  }
  if (!svg.hasAttribute("aria-labelledby")) {
    svg.setAttribute("aria-label", UNTITLED_LABEL);
  }
  for (const a of gateReferences(svg, true)) {
    formDiagramLink(a, a.getAttribute("href") ?? "");
  }
  return svg;
}

const XLINK = "http://www.w3.org/1999/xlink";

/**
 * The link gate over a drawing's references, for the page's copy and the downloaded file alike. Each link or image
 * keeps one address, the plain `href` (the one an SVG 2 viewer follows first), written as the gate's absolute URL: a
 * link's gated address, opened in a new tab as a markdown link is, and, with images, an image's only when it resolves
 * to this origin, as the page CSP allows. Without images (a saved file) every image loses its address, since this
 * origin's would name a private instance to whoever opens the file. A refused reference keeps none. It answers the
 * links that kept one.
 */
function gateReferences(svg: Element, images: boolean): SVGAElement[] {
  const base = new URL(document.baseURI);
  const links: SVGAElement[] = [];
  for (const node of svg.querySelectorAll<SVGElement>("a, image")) {
    const link = node.localName === "a";
    const raw = node.getAttribute("href") ?? node.getAttributeNS(XLINK, "href");
    node.removeAttribute("href");
    node.removeAttributeNS(XLINK, "href");
    const live = raw === null ? null : gate(raw, { base, mailto: link });
    if (live === null || (!link && (!images || live.origin !== location.origin))) {
      continue;
    }
    node.setAttribute("href", live.href);
    if (link) {
      node.setAttribute("target", "_blank");
      links.push(node as SVGAElement);
    }
  }
  return links;
}

const PELE_VAR = /var\(\s*(--pele-[\w-]+)\s*(?:,([^()]*))?\)/g;
const PRIVATE_DECL = /(--_[\w-]+)\s*:\s*((?:&[a-z]+;|[^;"])+)/g;
const PRIVATE_VAR = /var\(\s*(--_[\w-]+)\s*\)/g;

let probeCtx: CanvasRenderingContext2D | null | undefined;

function colourProbe(): CanvasRenderingContext2D | null {
  if (probeCtx === undefined) {
    const canvas = document.createElement("canvas");
    canvas.width = 1;
    canvas.height = 1;
    probeCtx = canvas.getContext("2d", { willReadFrequently: true });
  }
  return probeCtx;
}

/** `value` as sRGB hex when it is a colour, as `scope` paints it, so an `oklch()` or `color-mix()` token survives an
 *  editor that predates them; anything else, or a page with no 2D canvas, is returned unchanged. */
function srgb(value: string, scope: Element): string {
  const probe = CSS.supports("color", value) ? colourProbe() : null;
  if (probe === null) {
    return value;
  }
  // A canvas has no colour scheme to resolve `light-dark()` by (the library's surfaces are written in it), so the
  // colour is first computed on an element inside `scope`.
  const span = document.createElement("span");
  span.style.color = value;
  scope.append(span);
  const used = getComputedStyle(span).color;
  span.remove();
  probe.clearRect(0, 0, 1, 1);
  probe.fillStyle = used;
  probe.fillRect(0, 0, 1, 1);
  const [r = 0, g = 0, b = 0, a = 0] = probe.getImageData(0, 0, 1, 1).data;
  const hex = (n: number): string => n.toString(16).padStart(2, "0");
  return `#${hex(r)}${hex(g)}${hex(b)}${a === 255 ? "" : hex(a)}`;
}

/** A CSS value inside a double-quoted attribute: a quoted font family takes single quotes. */
function attrSafe(value: string): string {
  return value.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/"/g, "'");
}

/**
 * pele's SVG text with every `var()` resolved against `scope`'s computed theme, so the file draws the diagram as the
 * reader saw it in any viewer; the root also gets the theme's background, or a dark theme's light ink lands on white.
 * null when the text does not parse as SVG, so nothing unchecked is saved.
 */
export function exportableSvg(svg: string, scope: Element): string | null {
  const style = getComputedStyle(scope);
  const peleValue = (name: string, fallback: string | undefined): string =>
    srgb(style.getPropertyValue(name).trim() || (fallback ?? "").trim(), scope);
  let out = svg.replace(PELE_VAR, (_m, name: string, fallback: string | undefined) =>
    attrSafe(peleValue(name, fallback)),
  );
  const privates = new Map<string, string>();
  for (const [, name = "", value = ""] of out.matchAll(PRIVATE_DECL)) {
    if (!privates.has(name)) {
      privates.set(name, value.trim());
    }
  }
  out = out.replace(PRIVATE_VAR, (whole, name: string) => privates.get(name) ?? whole);
  const bg = attrSafe(peleValue("--pele-bg", undefined));
  return gatedText(
    bg === "" ? out : out.replace(/^(<svg\b[^>]*?\sstyle=")/, `$1background-color:${bg};`),
  );
}

/** svg's text with its references through the link gate (gateReferences); null for text that does not parse. */
function gatedText(svg: string): string | null {
  const doc = new DOMParser().parseFromString(svg, "image/svg+xml");
  if (doc.getElementsByTagName("parsererror").length > 0) {
    return null;
  }
  gateReferences(doc.documentElement, false);
  return new XMLSerializer().serializeToString(doc);
}

/** Save `svg` (pele's text, not the page's adopted copy) as `diagram.svg`, resolved against `scope`; text that does
 *  not parse saves nothing, since pele writes well-formed SVG and no empty file should stand for a diagram. */
export function downloadSvg(svg: string, scope: Element): void {
  const text = exportableSvg(svg, scope);
  if (text === null) {
    return;
  }
  const blob = new Blob([text], { type: "image/svg+xml" });
  const url = URL.createObjectURL(blob);
  const a = el("a", { href: url, download: "diagram.svg", rel: "noopener" });
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => {
    URL.revokeObjectURL(url);
  }, 0);
}
