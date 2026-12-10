import { dispatch } from "../bus.js";
import { checkingBuild } from "../build-check.js";

const route = checkingBuild(dispatch);

/** A `connected` frame from a server of `build`, routed as app.ts routes every frame. */
export function connectTo(build: string): void {
  route({ type: "connected", chat_id: "", payload: { build } });
}

/** The stack banner-stack.ts binds once per document, so it is made once and kept. */
export function ensureBannerStack(): void {
  if (document.getElementById("banner-stack") !== null) {
    return;
  }
  const made = document.createElement("div");
  made.id = "banner-stack";
  document.body.appendChild(made);
}

/** Resolves after page-reload.ts has decided a reload asked before this call with no write open. */
export function nextTask(): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, 0));
}
