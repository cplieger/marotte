import { effect, el } from "@cplieger/reactive";
import { rovingFocus } from "./legacy-ui/roving-focus.js";
import { pollAction } from "./actions/index.js";
import { grantPreview, previewStamp } from "./actions/preview.js";
import { $, setAttr } from "./dom.js";
import { iconEl } from "./icon-el.js";
import {
  ICON_EDIT_UI,
  ICON_EXTERNAL,
  ICON_REFRESH,
  ICON_VIEWPORT_DESKTOP,
  ICON_VIEWPORT_FILL,
  ICON_VIEWPORT_PHONE,
  ICON_VIEWPORT_TABLET,
} from "./icons.js";
import { LS_WEB_VIEWPORT_KEY } from "./ls-keys.js";
import { openAtLine } from "./navigate.js";
import { readPerChat, updatePerChat } from "./per-chat-store.js";
import { getActiveTabKind } from "./tabs.js";
import { PHONE_LAYOUT_QUERY, PHONE_SHAPED_QUERY, phoneLayout } from "./screen-shape.js";
import {
  PRESET_WIDTH,
  frameGeometry,
  parseStoredPick,
  resolvePick,
  scaleReadout,
  type ResolvedViewport,
  type ViewportMode,
  type ViewportPick,
} from "./web-viewport.js";
import { relToWorkspace } from "./workspace.js";
import type { PreviewHint, PreviewStamp } from "./wire/types.gen.js";

/** Never `allow-same-origin`: the frame's opaque origin is what keeps a
 *  previewed page out of marotte's cookies, storage and API. */
const SANDBOX =
  "allow-scripts allow-forms allow-modals allow-popups allow-popups-to-escape-sandbox";
const LOADING_DELAY_MS = 150;
const POLL_MS = 1000;

type TabStatus = "idle" | "loading" | "loaded" | "error";

interface WebTab {
  readonly path: string;
  readonly wrapper: HTMLDivElement;
  frame: HTMLIFrameElement | null;
  status: TabStatus;
  hint: PreviewHint | undefined;
  epoch: string;
  /** The tab URL of the grant last mounted, "" while there is none; an in-frame navigation does not move it. */
  tabURL: string;
  /** Bumped by every load and unload, so a grant that lands late is dropped. */
  loadSeq: number;
  /** The stamp the grant for the document on screen was minted at, and a
   *  changed one awaiting a second identical reading before it reloads. */
  baseline: string;
  pending: string | undefined;
}

interface RadioSpec {
  readonly mode: ViewportMode;
  readonly label: string;
  readonly icon: string;
}

const tabs = new Map<string, WebTab>();
let shownPath: string | null = null;
let webActive = false;
/** False between pagehide and pageshow, when visibilityState may still read "visible". */
let pageShown = true;
let initialized = false;
let stopPoll: (() => void) | null = null;
let layoutFrame = 0;
let radiosSig: string | null = null;

// Read on every use rather than cached: the sign-out reset and other windows change the key,
// and a cached copy would keep the old picks active.
function storedPicks(): Record<string, ViewportPick> {
  return readPerChat(LS_WEB_VIEWPORT_KEY, parseStoredPick);
}

function phoneShaped(): boolean {
  return window.matchMedia(PHONE_SHAPED_QUERY).matches;
}

function resolved(tab: WebTab): ResolvedViewport {
  return resolvePick(storedPicks()[tab.path], tab.hint, phoneShaped());
}

function shownTab(): WebTab | undefined {
  return shownPath === null ? undefined : tabs.get(shownPath);
}

function basename(path: string): string {
  return path.slice(path.lastIndexOf("/") + 1);
}

/** Shows the preview for `path`, mounting it when it has no document. Runs on
 *  every activation, so it never reloads a document already on screen. A call
 *  that lands after the user left the web view mounts nothing: no onLeave
 *  would follow to unload it. */
export function showWebTab(path: string): void {
  ensureInit();
  if (getActiveTabKind() !== "web") {
    return;
  }
  const tab = tabs.get(path) ?? createTab(path);
  const prev = shownTab();
  if (prev !== undefined && prev !== tab) {
    hideTab(prev);
  }
  shownPath = path;
  webActive = true;
  tab.wrapper.hidden = false;
  paintPath(tab);
  paintRadios(tab);
  paintOpen(tab);
  stopPolling();
  reconcile();
  scheduleLayout();
}

/** Whether the reader can see the stage: the page is shown, and neither a full-screen Shell nor the
 *  open phone drawer covers it. A docked Shell leaves the stage in view. */
function stageInView(): boolean {
  if (!pageShown || document.visibilityState !== "visible") {
    return false;
  }
  const shell = $.shellPanel.classList;
  if (shell.contains("shell-fullscreen") && !shell.contains("shell-fullscreen-leaving")) {
    return false;
  }
  return !(phoneLayout() && $.sidebar.classList.contains("open"));
}

/** Runs the shown preview while the reader can see it and unloads it otherwise, because a
 *  backgrounded or covered frame keeps running its scripts. */
function reconcile(): void {
  const tab = shownTab();
  if (!webActive || tab === undefined) {
    return;
  }
  if (!stageInView()) {
    stopPolling();
    if (tab.status !== "idle") {
      unload(tab);
      paintOpen(tab);
    }
    return;
  }
  if (tab.status === "idle") {
    void load(tab);
  }
  if (stopPoll === null) {
    startPoll(tab);
  }
}

/** Drops the tab's frame and every piece of its state. */
export function releaseWebTab(path: string): void {
  const tab = tabs.get(path);
  if (tab === undefined) {
    return;
  }
  tab.loadSeq++;
  tab.wrapper.remove();
  tabs.delete(path);
  if (shownPath === path) {
    stopPolling();
    shownPath = null;
  }
}

function createTab(path: string): WebTab {
  const wrapper = document.createElement("div");
  wrapper.className = "web-frame";
  wrapper.hidden = true;
  $.webStage.append(wrapper);
  const tab: WebTab = {
    path,
    wrapper,
    frame: null,
    status: "idle",
    hint: undefined,
    epoch: "",
    tabURL: "",
    loadSeq: 0,
    baseline: "",
    pending: undefined,
  };
  tabs.set(path, tab);
  return tab;
}

function hideTab(tab: WebTab): void {
  tab.wrapper.hidden = true;
  unload(tab);
}

/** Removing the iframe ends its document and everything it runs, whichever
 *  renderer process hosts it, so a tab off screen holds no document; showing
 *  it again loads a fresh grant. The loadSeq bump also drops a grant still in
 *  flight. */
function unload(tab: WebTab): void {
  tab.loadSeq++;
  tab.frame = null;
  tab.status = "idle";
  tab.tabURL = "";
  tab.baseline = "";
  tab.pending = undefined;
  tab.wrapper.replaceChildren();
}

/** Leaving the web view entirely; web-to-web switches go through showWebTab
 *  instead. */
function onLeave(): void {
  if (!webActive) {
    return;
  }
  webActive = false;
  stopPolling();
  const tab = shownTab();
  shownPath = null;
  if (tab !== undefined) {
    hideTab(tab);
    paintOpen(tab);
  }
}

function ensureInit(): void {
  if (initialized) {
    return;
  }
  initialized = true;
  window.matchMedia(PHONE_SHAPED_QUERY).addEventListener("change", () => {
    scheduleLayout();
  });
  $.webReloadBtn.replaceChildren(iconEl(ICON_REFRESH));
  $.webReloadBtn.addEventListener("click", () => {
    const tab = shownTab();
    if (tab !== undefined) {
      void load(tab);
    }
  });
  $.webOpenBtn.replaceChildren(iconEl(ICON_EXTERNAL));
  $.webEditBtn.replaceChildren(iconEl(ICON_EDIT_UI));
  $.webEditBtn.addEventListener("click", () => {
    const tab = shownTab();
    if (tab !== undefined) {
      openAtLine(tab.path);
    }
  });
  $.webScaleBtn.addEventListener("click", () => {
    const tab = shownTab();
    if (tab === undefined) {
      return;
    }
    const r = resolved(tab);
    storePick(tab, { mode: r.mode, fit: !r.fit });
  });
  const viewport = $.webViewport;
  rovingFocus(viewport, '[role="radio"]', { orientation: "horizontal" });
  viewport.addEventListener("click", (e) => {
    choose(e.target);
  });
  // Selection follows focus, so the arrow keys pick; a mode already in force
  // is not re-stored, which keeps a Tab into the group from writing a pick.
  viewport.addEventListener("focusin", (e) => {
    choose(e.target);
  });
  new ResizeObserver(() => {
    scheduleLayout();
  }).observe($.webStage);
  document.addEventListener("visibilitychange", reconcile);
  window.addEventListener("pagehide", () => {
    pageShown = false;
    reconcile();
  });
  window.addEventListener("pageshow", () => {
    pageShown = true;
    reconcile();
  });
  window.matchMedia(PHONE_LAYOUT_QUERY).addEventListener("change", reconcile);
  const covers = new MutationObserver(reconcile);
  covers.observe($.shellPanel, { attributeFilter: ["class"] });
  covers.observe($.sidebar, { attributeFilter: ["class"] });
  effect(() => {
    if (getActiveTabKind() !== "web") {
      onLeave();
    }
  });
}

function choose(target: EventTarget | null): void {
  const tab = shownTab();
  if (tab === undefined || !(target instanceof Element)) {
    return;
  }
  const radio = target.closest<HTMLElement>('[role="radio"]');
  const mode = radio?.dataset["mode"] as ViewportMode | undefined;
  if (mode === undefined) {
    return;
  }
  const r = resolved(tab);
  if (mode !== r.mode) {
    storePick(tab, { mode, fit: r.fit });
  }
}

function storePick(tab: WebTab, pick: ViewportPick): void {
  updatePerChat(LS_WEB_VIEWPORT_KEY, tab.path, parseStoredPick, () => pick);
  layout();
}

/** The ONE load operation, whatever triggered it: a fresh grant, so the hint
 *  is the document's current one; then the hint, the radios, the frame and
 *  the layout, in that order. No grant is ever reused. */
async function load(tab: WebTab): Promise<void> {
  // A Reload or Retry still on screen during a view swap reaches here after leave.
  if (!webActive || shownTab() !== tab || !stageInView()) {
    return;
  }
  const seq = ++tab.loadSeq;
  tab.status = "loading";
  const slow = setTimeout(() => {
    if (tab.loadSeq === seq && tab.frame === null) {
      tab.wrapper.replaceChildren(el("div", { className: "web-frame-status" }, "Loading preview…"));
    }
  }, LOADING_DELAY_MS);
  const outcome = await grantPreview.dispatch(tab.path);
  clearTimeout(slow);
  // Hiding, leaving and releasing the tab all bump loadSeq, so an outcome that
  // gets past this belongs to the tab on screen.
  if (tab.loadSeq !== seq) {
    return;
  }
  if (outcome === null) {
    showError(tab, "The preview could not be loaded.");
    return;
  }
  if (outcome.kind === "refused") {
    showError(tab, outcome.message);
    return;
  }
  const { grant } = outcome;
  tab.hint = grant.hint;
  tab.epoch = grant.epoch;
  paintRadios(tab);
  mountFrame(tab, grant.url);
  tab.tabURL = grant.tab_url;
  paintOpen(tab);
  tab.status = "loaded";
  tab.baseline = grant.stamp;
  tab.pending = undefined;
  layout();
}

function mountFrame(tab: WebTab, url: string): void {
  const frame = document.createElement("iframe");
  frame.title = `Preview of ${basename(tab.path)}`;
  frame.setAttribute("sandbox", SANDBOX);
  frame.src = url;
  // Replacing the element rather than assigning `src` on a connected frame
  // keeps a reload out of the session history.
  if (tab.frame === null) {
    tab.wrapper.replaceChildren(frame);
  } else {
    tab.frame.replaceWith(frame);
  }
  tab.frame = frame;
}

function showError(tab: WebTab, message: string): void {
  tab.frame = null;
  tab.status = "error";
  tab.tabURL = "";
  paintOpen(tab);
  const retry = el("button", { type: "button", className: "btn btn-small" }, "Retry");
  retry.addEventListener("click", () => {
    void load(tab);
  });
  tab.wrapper.replaceChildren(
    el("div", { className: "web-frame-status", role: "alert" }, el("p", {}, message), retry),
  );
}

function startPoll(tab: WebTab): void {
  stopPolling();
  stopPoll = pollAction(previewStamp, tab.path, {
    interval: POLL_MS,
    pauseWhenHidden: true,
    refreshOnFocus: true,
    onSuccess: (s) => {
      onStamp(tab, s);
    },
  });
}

function stopPolling(): void {
  stopPoll?.();
  stopPoll = null;
}

/** A changed stamp reloads once it reads the same twice (changed, then stable
 *  for one interval); a new epoch means the grant's token died with the
 *  server, so it reloads at once. */
function onStamp(tab: WebTab, s: PreviewStamp): void {
  if (!webActive || shownPath !== tab.path || tab.status !== "loaded") {
    return;
  }
  if (s.epoch !== tab.epoch) {
    void load(tab);
    return;
  }
  if (s.stamp === tab.baseline) {
    tab.pending = undefined;
    return;
  }
  if (s.stamp === tab.pending) {
    void load(tab);
    return;
  }
  tab.pending = s.stamp;
}

function paintPath(tab: WebTab): void {
  const path = $.webPath;
  path.replaceChildren(el("bdi", {}, relToWorkspace(tab.path)));
  path.dataset["tooltip"] = tab.path;
}

/** internal/preview setPreviewHeaders owns which route may download. */
function paintOpen(tab: WebTab): void {
  const open = $.webOpenBtn;
  if (tab.tabURL === "") {
    open.removeAttribute("href");
    open.removeAttribute("target");
    open.removeAttribute("rel");
    open.setAttribute("aria-disabled", "true");
    return;
  }
  open.setAttribute("href", tab.tabURL);
  open.target = "_blank";
  open.rel = "noopener noreferrer";
  open.removeAttribute("aria-disabled");
}

function radioSpecs(hint: PreviewHint | undefined): RadioSpec[] {
  const specs: RadioSpec[] = [
    { mode: "fill", label: "Fill", icon: ICON_VIEWPORT_FILL },
    { mode: "phone", label: `Phone, ${String(PRESET_WIDTH.phone)} px`, icon: ICON_VIEWPORT_PHONE },
    {
      mode: "tablet",
      label: `Tablet, ${String(PRESET_WIDTH.tablet)} px`,
      icon: ICON_VIEWPORT_TABLET,
    },
    {
      mode: "desktop",
      label: `Desktop, ${String(PRESET_WIDTH.desktop)} px`,
      icon: ICON_VIEWPORT_DESKTOP,
    },
  ];
  if (hint?.width !== undefined && hint.width > 0) {
    specs.push({
      mode: "page",
      label: `Page width (${String(hint.width)} px)`,
      icon: ICON_VIEWPORT_DESKTOP,
    });
  }
  return specs;
}

function paintRadios(tab: WebTab): void {
  const specs = radioSpecs(tab.hint);
  const sig = specs.map((s) => s.label).join("|");
  if (sig === radiosSig) {
    syncRadios(tab);
    return;
  }
  radiosSig = sig;
  const viewport = $.webViewport;
  const hadFocus = viewport.contains(document.activeElement);
  viewport.replaceChildren(
    ...specs.map((s) => {
      const icon = iconEl(s.icon);
      icon.classList.add("seg-icon");
      return el(
        "button",
        {
          type: "button",
          className: "seg",
          role: "radio",
          "aria-label": s.label,
          "data-tooltip": s.label,
          "data-mode": s.mode,
        },
        icon,
      );
    }),
  );
  syncRadios(tab);
  if (hadFocus) {
    viewport.querySelector<HTMLElement>('[aria-checked="true"]')?.focus();
  }
}

function syncRadios(tab: WebTab): void {
  const mode = resolved(tab).mode;
  for (const radio of $.webViewport.querySelectorAll<HTMLElement>('[role="radio"]')) {
    const on = radio.dataset["mode"] === mode;
    setAttr(radio, "aria-checked", String(on));
    radio.classList.toggle("active", on);
    setAttr(radio, "tabindex", on ? "0" : "-1");
  }
}

function scheduleLayout(): void {
  if (layoutFrame !== 0) {
    return;
  }
  // One frame behind the observer, because a layout write can change the
  // observed box through the stage's scrollbars.
  layoutFrame = requestAnimationFrame(() => {
    layoutFrame = 0;
    layout();
  });
}

function layout(): void {
  const tab = shownTab();
  if (tab === undefined) {
    return;
  }
  const stage = $.webStage;
  const stageW = stage.clientWidth;
  const stageH = stage.clientHeight;
  syncRadios(tab);
  if (stageW === 0 || stageH === 0) {
    return;
  }
  const r = resolved(tab);
  const geo = frameGeometry(stageW, stageH, r.width, r.fit);
  const style = tab.wrapper.style;
  style.setProperty("--web-frame-w", `${String(geo.frameW)}px`);
  style.setProperty("--web-frame-h", `${String(geo.frameH)}px`);
  style.setProperty("--web-scale", String(geo.scale));
  tab.wrapper.dataset["mode"] = r.mode;
  stage.toggleAttribute("data-overflow", geo.overflows);
  const btn = $.webScaleBtn;
  const tooWide = r.width !== null && r.width > stageW;
  btn.disabled = !tooWide;
  btn.setAttribute("aria-pressed", String(r.fit));
  const readout = btn.querySelector(".web-scale-readout");
  if (readout !== null) {
    readout.textContent = scaleReadout(tooWide && r.fit ? geo.scale : 1);
  }
}

/** @internal Test seam: forget every tab and the poll. The listeners stay,
 *  because the toolbar elements they sit on persist. */
// deadset:ignore DS1102 -- test seam: resets the web tabs, poll and shown path
export function _resetForTest(): void {
  for (const path of [...tabs.keys()]) {
    releaseWebTab(path);
  }
  stopPolling();
  shownPath = null;
  webActive = false;
  pageShown = true;
  radiosSig = null;
  if (layoutFrame !== 0) {
    cancelAnimationFrame(layoutFrame);
    layoutFrame = 0;
  }
}
