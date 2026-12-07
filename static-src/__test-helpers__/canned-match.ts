// How the canned set matches a replayed request to a recorded answer where a query value is a set: the answer
// depends on its members, never their order, so neither a reordering nor another set may reuse a recording.

/** Each path's set-valued query key, comma-separated on the wire. */
const SET_VALUED: ReadonlyMap<string, string> = new Map([["/api/kiro-settings", "keys"]]);

/** The request's path and query with each set-valued value's members sorted. */
export function cannedURLKey(url: string, origin: string): string {
  const u = new URL(url, origin);
  const key = SET_VALUED.get(u.pathname);
  const value = key === undefined ? null : u.searchParams.get(key);
  if (key !== undefined && value !== null) {
    u.searchParams.set(key, value.split(",").sort().join(","));
  }
  return u.pathname + u.search;
}

/** Whether a route-wide answer may stand in for a request the recording never sent: not where the query is a set. */
export function routeFallbackAllowed(url: string, origin: string): boolean {
  return !SET_VALUED.has(new URL(url, origin).pathname);
}
