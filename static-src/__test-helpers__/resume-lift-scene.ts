/** A scroller holding a code block and a shown sticky resume control at its foot, as the run tab lays them out. */
export interface Scene {
  readonly box: HTMLElement;
  readonly pre: HTMLElement;
  readonly btn: HTMLElement;
  /** The scrollTop that puts the block's scrollbar band 20px over the scroller's foot, inside the control. */
  barUnderControl(): number;
  /** The block's horizontal scrollbar band in viewport coordinates. */
  bar(): { top: number; bottom: number };
  remove(): void;
}

export function scene(): Scene {
  document.documentElement.style.setProperty("--sp-2", "0.5rem");
  const box = document.createElement("div");
  // The transcript scrollers turn engine anchoring off (scroll-controller.ts init), so a resize fires no scroll.
  box.style.cssText = "height:200px;width:300px;overflow-y:auto;overflow-anchor:none";
  const spacer = (h: number): HTMLElement => {
    const d = document.createElement("div");
    d.style.height = `${String(h)}px`;
    return d;
  };
  const code = document.createElement("div");
  code.className = "cp-code";
  const pre = document.createElement("pre");
  pre.style.cssText = "margin:0;overflow-x:auto";
  pre.textContent = "x".repeat(400);
  code.append(pre);
  const btn = document.createElement("button");
  btn.style.cssText =
    "position:sticky;bottom:8px;display:block;margin-left:auto;width:40px;height:40px";
  box.append(spacer(300), code, spacer(1000), btn);
  document.body.append(box);
  return {
    box,
    pre,
    btn,
    barUnderControl: () => pre.offsetTop + pre.offsetHeight - box.clientHeight + 20,
    bar: () => {
      const bottom = pre.getBoundingClientRect().bottom;
      return { top: bottom - (pre.offsetHeight - pre.clientHeight), bottom };
    },
    remove: () => {
      box.remove();
      document.documentElement.style.removeProperty("--sp-2");
    },
  };
}

/** Two frames: the lift's queued frame, then one to read its write. */
export async function settled(): Promise<void> {
  for (let i = 0; i < 2; i++) {
    await new Promise<void>((resolve) => {
      requestAnimationFrame(() => {
        resolve();
      });
    });
  }
}
