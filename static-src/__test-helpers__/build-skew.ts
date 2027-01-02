import { dispatch } from "../bus.js";
import { checkingBuild } from "../build-check.js";

const route = checkingBuild(dispatch);

/** A `connected` frame from a server of `build`, routed as app.ts routes every frame. */
export function connectTo(build: string): void {
  route({ type: "connected", chat_id: "", payload: { build } });
}

/** The page's one line (page-line.ts), as index.html has it. */
export function ensurePageLine(): void {
  if (document.getElementById("page-line") !== null) {
    return;
  }
  const made = document.createElement("div");
  made.id = "page-line";
  made.hidden = true;
  const text = document.createElement("span");
  text.id = "page-line-text";
  const button = document.createElement("button");
  button.id = "page-line-btn";
  const second = document.createElement("button");
  second.id = "page-line-second";
  made.append(text, button, second);
  document.body.appendChild(made);
}

/** What the line says, "" while it is hidden. */
export function pageLineText(): string {
  const line = document.getElementById("page-line");
  return line === null || line.hidden
    ? ""
    : (document.getElementById("page-line-text")?.textContent ?? "");
}

/** Resolves after page-reload.ts has decided a reload asked before this call with no write open. */
export function nextTask(): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, 0));
}
