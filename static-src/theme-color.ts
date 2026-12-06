// Imports nothing, dom.ts included: prepaint-steps.ts bundles this into the blocking /prepaint.js.
// The lookup reads <head> alone, which holds no parked surface for dom.ts to cover.

const COLOR: Record<"light" | "dark", string> = {
  light: __THEME_COLOR_LIGHT__,
  dark: __THEME_COLOR_DARK__,
};

/** Write the resolved theme's page colour to `<meta name="theme-color">`, which browsers re-read on
 *  change for the PWA title bar and the mobile toolbar
 *  (https://html.spec.whatwg.org/multipage/semantics.html#meta-theme-color). No meta, no write. */
export function applyThemeColor(resolved: "light" | "dark"): void {
  document.head
    .querySelector<HTMLMetaElement>('meta[name="theme-color"]')
    ?.setAttribute("content", COLOR[resolved]);
}
