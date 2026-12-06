const MINUTE_MS = 60_000;

const holders = new Set<{ readonly onTick: () => void }>();
let timer: ReturnType<typeof setTimeout> | null = null;

// Local minutes fall on epoch minutes: every current UTC offset is a whole number of minutes.
function arm(): void {
  timer = setTimeout(fire, MINUTE_MS - (Date.now() % MINUTE_MS));
}

function fire(): void {
  arm();
  tickAll();
}

function tickAll(): void {
  for (const h of [...holders]) {
    if (holders.has(h)) {
      h.onTick();
    }
  }
}

// A hidden page's timers are throttled, so a page coming back may be a minute or more behind.
function onVisibility(): void {
  if (document.visibilityState === "visible") {
    tickAll();
  }
}

/** Call `onTick` on every wall-clock minute, and once when the page becomes visible again, until
 *  the answered release is called. The first holder starts the timer and the last release stops
 *  it; a second call of one release does nothing. */
export function holdMinuteTick(onTick: () => void): () => void {
  const holder = { onTick };
  holders.add(holder);
  if (holders.size === 1) {
    arm();
    document.addEventListener("visibilitychange", onVisibility);
  }
  return () => {
    if (!holders.delete(holder) || holders.size > 0) {
      return;
    }
    if (timer !== null) {
      clearTimeout(timer);
      timer = null;
    }
    document.removeEventListener("visibilitychange", onVisibility);
  };
}
