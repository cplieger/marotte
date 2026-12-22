// What the inline block and the full-screen view share about a pele-drawn SVG (https://pele.run): the render options
// that meet the "App responsibilities" of pele's security policy, the post-render pass over the inserted SVG, and
// the export.

import type * as PeleModule from "pele/lazy";
import type { MountOptions, Mounted, RenderResult } from "pele/lazy";
import { el } from "@cplieger/reactive";
import { gate } from "./url-safety.js";
import { formDiagramLink, payloadLink } from "./link-guard.js";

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
  // A paint naming a gradient follows its id (sankey's links), or it falls back to a flat colour.
  for (const node of svg.querySelectorAll("[fill^='url(#'], [stroke^='url(#']")) {
    for (const paint of ["fill", "stroke"]) {
      const value = node.getAttribute(paint);
      if (value?.startsWith("url(#") === true) {
        node.setAttribute(paint, `url(#${prefix}${value.slice(5)}`);
      }
    }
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
  for (const a of gateReferences(svg)) {
    formDiagramLink(a, a.getAttribute("href") ?? "");
  }
  return svg;
}

const XLINK = "http://www.w3.org/1999/xlink";

/**
 * The link gate over the page copy's references. Each link or image keeps one address, the plain `href` (the one an
 * SVG 2 viewer follows first), written as the gate's absolute URL: a link's gated address, opened in a new tab as a
 * markdown link is, and an image's only when it resolves to this origin, as the page CSP allows. A refused reference
 * keeps no `href`, plain or XLink (pele's own `data-href` copy of an internal link stays, which nothing here
 * follows). It answers the links that kept one. It reads `a` and `image` only: pele's own escaping and the page CSP
 * hold the rest of the markup pele inserted. A saved file has its own rule (exportableSvg).
 */
function gateReferences(svg: Element): SVGAElement[] {
  const base = new URL(document.baseURI);
  const links: SVGAElement[] = [];
  for (const node of svg.querySelectorAll<SVGElement>("a, image")) {
    const link = node.localName === "a";
    const raw = node.getAttribute("href") ?? node.getAttributeNS(XLINK, "href");
    node.removeAttribute("href");
    node.removeAttributeNS(XLINK, "href");
    const live = raw === null ? null : gate(raw, { base, mailto: link });
    if (live === null || (!link && live.origin !== location.origin)) {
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

const SVG_NS = "http://www.w3.org/2000/svg";
const XML_NS = "http://www.w3.org/XML/1998/namespace";

// A saved file holds only what pele 1.13.0 draws under RENDER_OPTIONS, read from its build: no math resolver, so no
// foreignObject. Anything else, in any namespace, goes with its subtree, since a viewer could load, run or animate it.
// A link's `href` and an element's `style` are not in FILE_ATTRIBUTES: each has its own rule (fileLink, fileStyle).
const FILE_ELEMENTS = new Set([
  "svg",
  "g",
  "title",
  "desc",
  "path",
  "rect",
  "circle",
  "ellipse",
  "polygon",
  "text",
  "tspan",
  "a",
  "image",
  "defs",
  "linearGradient",
  "stop",
]);
// Of the kept attributes and style properties only a paint can name a resource: a gradient the file keeps (sankey's,
// under the idPrefix pele's mount sets). No other one takes an address in SVG or CSS.
const PAINTS = new Set(["fill", "stroke", "stop-color", "color", "background-color"]);
const DRAWING = [
  "fill",
  "stroke",
  "stop-color",
  "color",
  "fill-opacity",
  "fill-rule",
  "stroke-width",
  "stroke-dasharray",
  "stroke-dashoffset",
  "stroke-linecap",
  "stroke-linejoin",
  "stroke-opacity",
  "stroke-miterlimit",
  "opacity",
  "font-size",
  "font-family",
  "font-weight",
  "font-style",
  "text-anchor",
  "dominant-baseline",
  "baseline-shift",
  "text-decoration",
  "letter-spacing",
  "white-space",
];
const FILE_ATTRIBUTES = new Set([
  ...DRAWING,
  ...[
    "x",
    "y",
    "cx",
    "cy",
    "r",
    "rx",
    "ry",
    "d",
    "points",
    "width",
    "height",
    "viewBox",
    "transform",
  ],
  ...["preserveAspectRatio", "overflow", "x1", "x2", "offset", "gradientUnits"],
  ...["class", "id", "role", "aria-roledescription", "aria-labelledby", "aria-describedby"],
  ...["aria-hidden", "aria-label", "data-id", "data-icon", "pointer-events", "target", "rel"],
]);
const FILE_STYLES = new Set([
  ...DRAWING,
  ...[
    "background-color",
    "line-height",
    "display",
    "align-items",
    "justify-content",
    "width",
    "height",
    "rx",
    "ry",
  ],
  ...["max-width", "word-spacing", "text-transform", "direction"],
  // The CSSOM lists a shorthand pele writes (`text-decoration`, `white-space`) by its longhands.
  ...[
    "text-decoration-line",
    "text-decoration-style",
    "text-decoration-color",
    "text-decoration-thickness",
  ],
  ...["white-space-collapse", "text-wrap-mode"],
]);

const VAR = /var\(\s*(--[\w-]+)\s*(?:,([^()]*))?\)/g;
const GRADIENT = /^url\(\s*#([^\s()'"]+)\s*\)(?:\s+(.+))?$/;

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
  // A canvas has no colour scheme to resolve `light-dark()` by (the library's surfaces are written in it), nor the
  // drawing's own variables, so the colour is first computed on an element inside `scope`, in its namespace.
  const span =
    scope instanceof SVGElement
      ? document.createElementNS(SVG_NS, "g")
      : document.createElement("span");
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

/** The drawing as the reader saw it: the mounted SVG, whose cascade holds the diagram's own overrides (an authored
 *  palette) and pele's private variables, and its computed style. */
interface Theme {
  readonly drawn: Element;
  readonly computed: CSSStyleDeclaration;
}

/** `value` with every `var()` read from the drawing, each colour as sRGB hex. */
function themed(value: string, theme: Theme): string {
  return value
    .replace(VAR, (_m, name: string, fallback: string | undefined) =>
      srgb(theme.computed.getPropertyValue(name).trim() || (fallback ?? "").trim(), theme.drawn),
    )
    .trim();
}

/** A paint a saved file may hold, or null: a colour as sRGB hex, a keyword such as `none` or `currentColor`, or
 *  `url(#id)` naming a gradient the file keeps, with an optional paint after it. */
function filePaint(value: string, theme: Theme, ids: ReadonlySet<string>): string | null {
  const v = themed(value, theme);
  const ref = GRADIENT.exec(v);
  if (ref !== null) {
    const [, id = "", after] = ref;
    const tail = after === undefined ? "" : filePaint(after, theme, ids);
    return ids.has(id) && tail !== null ? `url(#${id})${tail === "" ? "" : ` ${tail}`}` : null;
  }
  if (!v.includes("(")) {
    return v;
  }
  return CSS.supports("color", v) ? srgb(v, theme.drawn) : null;
}

/** el's style with only the declarations a saved file may hold, themed; empty when none is left. */
function fileStyle(el: SVGElement, theme: Theme, ids: ReadonlySet<string>): string {
  const kept: string[] = [];
  for (const name of [...el.style]) {
    const raw = el.style.getPropertyValue(name);
    const value = !FILE_STYLES.has(name)
      ? null
      : PAINTS.has(name)
        ? filePaint(raw, theme, ids)
        : themed(raw, theme);
    if (value !== null && value !== "") {
      kept.push(`${name}:${value}`);
    }
  }
  return kept.join(";");
}

/** A host as one identity: the URL parser's ASCII form (IDNA applied, lower case) less one final DNS dot, or ""
 *  when it does not parse as a host. */
function hostIdentity(host: string): string {
  let ascii: string;
  try {
    ascii = new URL(`http://${host}/`).hostname;
  } catch {
    return "";
  }
  return ascii.endsWith(".") ? ascii.slice(0, -1) : ascii;
}

/** Whether a link names this instance's host: a web link by its host, whatever the scheme or port, a mail link by any
 *  address at it, each compared as one identity (hostIdentity). */
function namesInstance(url: URL): boolean {
  const host = hostIdentity(location.hostname);
  if (url.protocol !== "mailto:") {
    return hostIdentity(url.hostname) === host;
  }
  let text = url.href.slice("mailto:".length);
  try {
    text = decodeURIComponent(text);
  } catch {
    // A stray `%` keeps the encoded text, which still spells an address at the host in plain.
  }
  return text
    .split(/[\s,;?&=<>]/)
    .some(
      (part) => part.includes("@") && hostIdentity(part.slice(part.lastIndexOf("@") + 1)) === host,
    );
}

/** The address a saved link keeps, or null: one its author wrote absolute (no base), that the gate admits, that names
 *  no part of this instance, and that is not payload-shaped. A file always withholds a payload link, whatever the
 *  page's switch, since its reader never chose to see one. */
function fileLink(raw: string | null): string | null {
  const live = raw === null ? null : gate(raw, { mailto: true });
  return live === null || namesInstance(live) || payloadLink(live) ? null : live.href;
}

/** Remove from node what a saved file may not hold: elements outside FILE_ELEMENTS, comments, processing
 *  instructions. */
function pruneNodes(node: Element): void {
  for (const child of [...node.childNodes]) {
    if (child instanceof Element) {
      if (child.namespaceURI === SVG_NS && FILE_ELEMENTS.has(child.localName)) {
        pruneNodes(child);
      } else {
        child.remove();
      }
    } else if (!(child instanceof Text)) {
      child.remove();
    }
  }
}

/** Keep only the attributes a saved file may hold on el: its link by fileLink (the plain `href`, the one pele writes),
 *  its style by fileStyle, every other value themed. */
function fileAttributes(el: SVGElement, theme: Theme, ids: ReadonlySet<string>): void {
  const href = el.localName === "a" ? fileLink(el.getAttribute("href")) : null;
  const style = fileStyle(el, theme, ids);
  for (const attr of [...el.attributes]) {
    if (attr.namespaceURI === XML_NS && attr.localName === "space") {
      continue;
    }
    const value =
      attr.namespaceURI !== null || !FILE_ATTRIBUTES.has(attr.localName)
        ? null
        : PAINTS.has(attr.localName)
          ? filePaint(attr.value, theme, ids)
          : themed(attr.value, theme);
    if (value === null) {
      el.removeAttributeNode(attr);
    } else {
      attr.value = value;
    }
  }
  if (style !== "") {
    el.setAttribute("style", style);
  }
  if (href !== null) {
    el.setAttribute("href", href);
  }
}

/**
 * pele's SVG text as a file that may leave this instance, or null when the text is not an SVG drawing, so nothing
 * unchecked is saved. The file holds only FILE_ELEMENTS and FILE_ATTRIBUTES; a link keeps its address only by
 * fileLink, and no image keeps one, so the file names no address of this instance (text its author wrote stays as
 * written). Theme variables and colours are resolved in the drawn diagram's own cascade (the `<svg>` in `scope`), so
 * the file needs no stylesheet to draw as the reader saw it; the root also gets the theme's background, or a dark
 * theme's light ink lands on white.
 */
export function exportableSvg(svg: string, scope: Element): string | null {
  const doc = new DOMParser().parseFromString(svg, "image/svg+xml");
  const root = doc.documentElement;
  if (
    doc.getElementsByTagName("parsererror").length > 0 ||
    !(root instanceof SVGSVGElement) ||
    root.namespaceURI !== SVG_NS
  ) {
    return null;
  }
  pruneNodes(root);
  const ids = new Set([...root.querySelectorAll("linearGradient[id]")].map((n) => n.id));
  const drawn = scope.querySelector(":scope > svg") ?? scope;
  const theme: Theme = { drawn, computed: getComputedStyle(drawn) };
  for (const el of [root, ...root.querySelectorAll<SVGElement>("*")]) {
    fileAttributes(el, theme, ids);
  }
  const bg = srgb(theme.computed.getPropertyValue("--pele-bg").trim(), drawn);
  if (bg !== "" && !bg.includes("(")) {
    const rest = root.getAttribute("style");
    root.setAttribute(
      "style",
      rest === null ? `background-color:${bg}` : `background-color:${bg};${rest}`,
    );
  }
  return new XMLSerializer().serializeToString(root);
}

/** Save `svg` (pele's text, not the page's adopted copy) as `diagram.svg`, themed from the drawing in `scope`; text
 *  that is not an SVG drawing saves nothing, since pele writes one and no empty file should stand for a diagram. */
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
