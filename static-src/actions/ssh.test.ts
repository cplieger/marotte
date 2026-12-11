import { describe, it, expect, vi, beforeEach } from "vitest";

vi.mock("../toast.js", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  info: vi.fn(),
  success: vi.fn(),
  error: vi.fn(),
  errorWithAction: vi.fn(),
  showToast: vi.fn(),
}));

import { resetActionFramework } from "./__test-helpers__/action-test-setup.js";
import { getActionLog } from "@cplieger/reactive/actions";
import {
  checkHost,
  createKey,
  removeHost,
  saveHost,
  scanHost,
  sshFailureOf,
  trustHost,
} from "./ssh.js";

const mockFetch = vi.fn();

beforeEach(() => {
  resetActionFramework();
  mockFetch.mockReset();
  vi.stubGlobal("fetch", mockFetch);
});

function answer(status: number, body?: unknown): void {
  mockFetch.mockResolvedValue(
    new Response(body === undefined ? null : JSON.stringify(body), {
      status,
      headers: { "Content-Type": "application/json" },
    }),
  );
}

function sent(): { url: string; method: string; body: unknown } {
  const [url, opts] = mockFetch.mock.calls[0]! as [string, RequestInit];
  const raw = opts.body;
  return {
    url,
    method: opts.method ?? "GET",
    body: typeof raw === "string" ? (JSON.parse(raw) as unknown) : undefined,
  };
}

const KEY = {
  name: "web1_ed25519",
  ref: "marotte-keys/web1_ed25519/id",
  location: "managed",
  status: "usable",
  type: "ssh-ed25519",
  fingerprint: "SHA256:" + "A".repeat(43),
  public_key: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIA web1_ed25519",
  used_by: [],
};
const SCAN = {
  state: "new",
  host_pattern: "10.0.0.5",
  detail: "",
  keys: [{ type: "ssh-ed25519", fingerprint: "SHA256:" + "B".repeat(43) }],
};
const PRIVATE =
  "-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXktdjEAAAAA\n-----END OPENSSH PRIVATE KEY-----\n";

describe("ssh.create_key", () => {
  it("generates with the name alone and decodes the key", async () => {
    answer(201, KEY);
    const o = await createKey.dispatch({ name: "web1_ed25519" }).outcome;
    expect(o).toMatchObject({ status: "success", value: KEY });
    expect(sent()).toEqual({
      url: `${location.origin}/api/ssh/keys`,
      method: "POST",
      body: { name: "web1_ed25519" },
    });
  });

  it("imports with private_key, and the action log keeps neither the key nor the answer", async () => {
    answer(201, KEY);
    await createKey.dispatch({ name: "old", privateKey: PRIVATE }).outcome;
    expect(sent().body).toEqual({ name: "old", private_key: PRIVATE });
    const entries = getActionLog().filter((e) => e.name === "ssh.create_key");
    expect(entries.length).toBeGreaterThan(0);
    expect(JSON.stringify(entries)).not.toContain("PRIVATE KEY");
    expect(JSON.stringify(entries)).not.toContain("b3BlbnNzaC1rZXktdjEAAAAA");
  });

  it("carries a 400's fields onto the failure", async () => {
    answer(400, {
      error: "invalid key",
      fields: [
        { field: "name", error: "must not end in .pub" },
        { field: "private_key", error: "paste a private key" },
        { field: 7, error: "dropped" },
      ],
    });
    const o = await createKey.dispatch({ name: "x.pub", privateKey: "" }).outcome;
    expect(o.status).toBe("error");
    const f = sshFailureOf(o.status === "error" ? o.error : undefined);
    expect(f.fields).toEqual([
      { field: "name", error: "must not end in .pub" },
      { field: "private_key", error: "paste a private key" },
    ]);
    expect(f.refusal).toBeNull();
  });

  it("carries a coded refusal", async () => {
    answer(409, { error: "a key with this name exists", code: "key_exists" });
    const o = await createKey.dispatch({ name: "web1" }).outcome;
    const f = sshFailureOf(o.status === "error" ? o.error : undefined);
    expect(f.refusal).toEqual({ error: "a key with this name exists", code: "key_exists" });
    expect(f.fields).toEqual([]);
  });
});

describe("the other /api/ssh actions", () => {
  it("saves a host with the whole input and decodes the view and its verification", async () => {
    const saved = {
      view: { keys: [KEY], hosts: [], problems: [], backups: [] },
      verification: { state: "verified" },
    };
    answer(200, saved);
    const input = {
      alias: "web1",
      hostname: "10.0.0.5",
      user: "deploy",
      port: 22,
      key: "web1_ed25519",
      proxy_jump: "",
      note: "",
      replace: false,
    };
    const o = await saveHost.dispatch(input).outcome;
    expect(o).toMatchObject({ status: "success", value: saved });
    expect(sent()).toEqual({
      url: `${location.origin}/api/ssh/hosts`,
      method: "POST",
      body: input,
    });
  });

  it("removes a host", async () => {
    answer(204);
    const o = await removeHost.dispatch({ alias: "web1", revision: "0123456789abcdef" }).outcome;
    expect(o.status).toBe("success");
    expect(sent()).toMatchObject({
      url: `${location.origin}/api/ssh/hosts/web1?revision=0123456789abcdef`,
      method: "DELETE",
    });
  });

  it("scans, trusts the confirmed fingerprints and checks", async () => {
    answer(200, SCAN);
    expect(await scanHost.dispatch({ alias: "web1" }).outcome).toMatchObject({
      status: "success",
      value: SCAN,
    });
    expect(sent()).toMatchObject({
      url: `${location.origin}/api/ssh/hosts/web1/scan`,
      method: "POST",
    });

    mockFetch.mockReset();
    answer(200, { ...SCAN, state: "pinned" });
    const fps = [SCAN.keys[0]!.fingerprint];
    await trustHost.dispatch({ alias: "web1", host_pattern: SCAN.host_pattern, fingerprints: fps })
      .outcome;
    expect(sent()).toEqual({
      url: `${location.origin}/api/ssh/hosts/web1/trust`,
      method: "POST",
      body: { host_pattern: SCAN.host_pattern, fingerprints: fps },
    });

    mockFetch.mockReset();
    answer(200, { code: "ok", detail: "" });
    expect(
      await checkHost.dispatch({ alias: "web1", host_pattern: SCAN.host_pattern }).outcome,
    ).toMatchObject({
      status: "success",
      value: { code: "ok", detail: "" },
    });
    expect(sent()).toEqual({
      url: `${location.origin}/api/ssh/hosts/web1/check`,
      method: "POST",
      body: { host_pattern: SCAN.host_pattern },
    });
  });

  it("hands a state_moved trust its fresh scan", async () => {
    const fresh = { ...SCAN, state: "changed" };
    answer(409, {
      error: "the host keys changed since the scan",
      code: "state_moved",
      scan: fresh,
    });
    const o = await trustHost.dispatch({
      alias: "web1",
      host_pattern: SCAN.host_pattern,
      fingerprints: ["SHA256:x"],
    }).outcome;
    expect(sshFailureOf(o.status === "error" ? o.error : undefined).refusal?.scan).toEqual(fresh);
  });

  it("gives every other failure an empty breakdown", () => {
    expect(sshFailureOf(undefined)).toEqual({ fields: [], refusal: null });
    expect(sshFailureOf({ cause: "x" })).toEqual({ fields: [], refusal: null });
  });

  it("registers each action under its ssh. name", () => {
    expect(
      [createKey, saveHost, removeHost, scanHost, trustHost, checkHost].map((a) => a.name),
    ).toEqual([
      "ssh.create_key",
      "ssh.save_host",
      "ssh.remove_host",
      "ssh.scan_host",
      "ssh.trust_host",
      "ssh.check_host",
    ]);
  });
});
