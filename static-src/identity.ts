// Who is signed in, as a three-state answer. `unavailable` must not read as a sign-out, or boot stalls behind the
// splash. One module because the boot chain and the login modal ask the same question; it maps, and what to render
// for `unavailable` is the boot chain's call.

import { apiGetTyped } from "./api-client.js";
import { decodeWhoamiResponse } from "./wire/decoders.gen.js";
import type { SignInHealth } from "./wire/types.gen.js";

/**
 * The three answers, plus the transport's. A discriminated union, so a branch over it is total and `unavailable`
 * cannot be mistaken for signed out.
 */
export type IdentityVerdict = (
  | ({ state: "signed_in" } & SignedInAccount)
  | { state: "signed_out" }
  | { state: "unavailable"; reason: string; apiKey?: boolean }
) & {
  /** The sign-in's health as whoami reported it; null when it named none, absent on a verdict built locally. */
  health?: SignInHealth | null;
};

/** The signed-in account as the account menu shows it; an empty string is a label the server did not report. */
export interface SignedInAccount {
  email: string;
  method: string;
  startUrl: string;
  region: string;
  /** The account's Kiro profile; empty for an account with none of its own. */
  profile: string;
  /** A saved API key signs in, not an account. */
  apiKey: boolean;
}

/**
 * A null response (fetch failed or did not decode) makes the same claim as the server's `unavailable`; only the
 * reason differs, since the remedies differ.
 */
const REASON_UNREACHABLE = "marotte could not be reached";

/** Read the current identity. Never rejects: every failure is the `unavailable` arm. */
export async function resolveIdentity(): Promise<IdentityVerdict> {
  const d = await apiGetTyped("/api/whoami", decodeWhoamiResponse);
  if (d === null) {
    return { state: "unavailable", reason: REASON_UNREACHABLE };
  }
  const health = d.health ?? null;
  switch (d.state) {
    case "signed_in":
      return {
        state: "signed_in",
        health,
        email: d.email ?? "",
        method: d.auth ?? "",
        startUrl: d.startUrl ?? "",
        region: d.region ?? "",
        profile: d.profile ?? "",
        apiKey: d.apiKey === true,
      };
    case "signed_out":
      return { state: "signed_out", health };
    case "unavailable":
      return {
        state: "unavailable",
        reason: d.reason ?? REASON_UNREACHABLE,
        health,
        ...(d.apiKey === true ? { apiKey: true } : {}),
      };
  }
}

// No email accessor: callers hand the whole verdict to `renderIdentity`, so the row says "unknown" for `unavailable`.
