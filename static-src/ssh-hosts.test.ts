import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";

vi.mock("./confirm.js", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  confirm: vi.fn(() => Promise.resolve(true)),
}));
vi.mock("./toast.js", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  info: vi.fn(),
  success: vi.fn(),
  error: vi.fn(),
  errorWithAction: vi.fn(),
  showToast: vi.fn(),
}));

import indexHtml from "../static/index.html?raw";
import { resetActionFramework } from "./actions/__test-helpers__/action-test-setup.js";
import { fill } from "./__test-helpers__/add-forms.js";
import { dispatch, emitBus, BUS_PAGE_RESUMED } from "./bus.js";
import { confirm } from "./confirm.js";
import * as toast from "./toast.js";
import { _resetForTest, initSSHSection, refreshSSH } from "./ssh-hosts.js";
import { _resetForTest as resetUnsaved, recheckUnsaved, unsavedOwners } from "./unsaved.js";
import type { SSHHost, SSHKey, SSHView } from "./wire/types.gen.js";

const FP = (c: string): string => "SHA256:" + c.repeat(43);
const PUB = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIGtlc3Q web1_ed25519";
const PRIVATE =
  "-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXktdjEAAAAABG5vbmU\n-----END OPENSSH PRIVATE KEY-----\n";

function key(over: Partial<SSHKey> = {}): SSHKey {
  return {
    name: "web1_ed25519",
    ref: "marotte-keys/web1_ed25519/id",
    location: "managed",
    type: "ssh-ed25519",
    fingerprint: FP("A"),
    public_key: PUB,
    status: "usable",
    used_by: [],
    ...over,
  };
}

function host(over: Partial<SSHHost> = {}): SSHHost {
  return {
    alias: "web1",
    revision: "0123456789abcdef",
    hostname: "10.0.0.5",
    user: "deploy",
    port: 22,
    key: "marotte-keys/web1_ed25519/id",
    key_status: "usable",
    identity_file: "/config/home/.ssh/marotte-keys/web1_ed25519/id",
    proxy_jump: "",
    note: "",
    hand_written: false,
    mapping: "verified",
    ...over,
  };
}

const ATTICBOX = host({
  alias: "atticbox",
  hostname: "192.0.2.77",
  user: "root",
  key: "",
  identity_file: "~/.ssh/id_ed25519",
  hand_written: true,
});

interface Reply {
  readonly status: number;
  readonly body?: unknown;
}
type Route = (body: unknown) => Reply | Promise<Reply>;
let routes: Map<string, Route>;
let calls: { method: string; url: string; body: unknown }[];

function on(method: string, url: string, route: Route): void {
  routes.set(`${method} ${url}`, route);
}

function view(v: Partial<SSHView>): void {
  on("GET", "/api/ssh", () => ({
    status: 200,
    body: { keys: [], hosts: [], problems: [], backups: [], ...v },
  }));
}

/** A reply the test releases: the request stays in flight until `release` is called. */
function held(): { readonly reply: Promise<Reply>; readonly release: (r: Reply) => void } {
  let release: (r: Reply) => void = () => undefined;
  const reply = new Promise<Reply>((r) => {
    release = r;
  });
  return { reply, release };
}

function viewBody(v: Partial<SSHView>): SSHView {
  return { keys: [], hosts: [], problems: [], backups: [], ...v };
}

function callsTo(method: string, url: string): unknown[] {
  return calls.filter((c) => c.method === method && c.url === url).map((c) => c.body);
}

async function settle(): Promise<void> {
  for (let i = 0; i < 6; i++) {
    await new Promise((r) => setTimeout(r, 0));
  }
}

function $(sel: string): HTMLElement {
  const n = document.querySelector<HTMLElement>(sel);
  if (n === null) {
    throw new Error(`no ${sel}`);
  }
  return n;
}

function button(scope: ParentNode, text: string): HTMLButtonElement | null {
  return (
    [...scope.querySelectorAll<HTMLButtonElement>("button")].find(
      (b) => b.textContent.trim() === text,
    ) ?? null
  );
}

function row(alias: string): HTMLElement {
  return $(`#ssh-hosts-list [data-alias="${alias}"]`);
}

async function load(v: Partial<SSHView>): Promise<void> {
  view(v);
  initSSHSection();
  await refreshSSH();
  await settle();
}

beforeEach(() => {
  resetActionFramework();
  _resetForTest();
  resetUnsaved();
  routes = new Map();
  calls = [];
  vi.mocked(confirm).mockClear();
  vi.mocked(confirm).mockResolvedValue(true);
  vi.stubGlobal(
    "fetch",
    vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.href : input.url;
      const path = url.replace(/^https?:\/\/[^/]+/, "");
      const method = init?.method ?? "GET";
      const body = typeof init?.body === "string" ? (JSON.parse(init.body) as unknown) : undefined;
      calls.push({ method, url: path, body });
      const route = routes.get(`${method} ${path}`);
      const reply =
        route === undefined ? { status: 404, body: { error: "no route" } } : route(body);
      return Promise.resolve(reply).then(
        (out) =>
          new Response(out.body === undefined ? null : JSON.stringify(out.body), {
            status: out.status,
            headers: { "Content-Type": "application/json" },
          }),
      );
    }),
  );
  const doc = new DOMParser().parseFromString(indexHtml, "text/html");
  const section = doc.getElementById("integrations-ssh-section");
  if (section === null) {
    throw new Error("index.html has no #integrations-ssh-section");
  }
  document.body.replaceChildren(document.importNode(section, true));
});

afterEach(() => {
  document.body.replaceChildren();
  vi.unstubAllGlobals();
});

describe("the shipped SSH hosts section", () => {
  it("says what a host's key lets an agent do", () => {
    expect($("#integrations-ssh-section").textContent).toContain(
      "An agent can use a host's key to run anything on that host with that user's rights.",
    );
  });

  it("reads nothing until the panel loads", async () => {
    view({});
    initSSHSection();
    dispatch({ type: "ssh_hosts_changed" });
    emitBus(BUS_PAGE_RESUMED);
    await settle();
    expect(calls).toEqual([]);
  });
});

describe("key rows", () => {
  it("show the public key, its type and fingerprint, and copy only the public key", async () => {
    const write = vi.spyOn(navigator.clipboard, "writeText").mockResolvedValue();
    await load({ keys: [key()] });
    const r = $("#ssh-keys-list [data-key-name='web1_ed25519']");
    expect(r.textContent).toContain("web1_ed25519");
    expect(r.textContent).toContain("ssh-ed25519");
    expect(r.textContent).toContain(FP("A"));
    expect(r.querySelector("code.ssh-row-pubkey")?.textContent).toBe(PUB);
    button(r, "Copy public key")!.click();
    await settle();
    expect(write).toHaveBeenCalledWith(PUB);
    write.mockRestore();
  });

  it("offer no Delete on any key row and say how to remove a key in the shell", async () => {
    await load({ keys: [key({ used_by: ["web1"] }), key({ name: "spare", used_by: [] })] });
    for (const row of document.querySelectorAll<HTMLElement>("#ssh-keys-list [data-key-name]")) {
      expect(button(row, "Delete")).toBeNull();
    }
    const hint = $("#ssh-keys-hint");
    expect(hint.textContent).toBe(
      "To remove a key made here, delete its folder in the shell: rm -r ~/.ssh/marotte-keys/<name>. A key made outside marotte is two files: rm ~/.ssh/<name> ~/.ssh/<name>.pub. Keys made outside marotte are listed from ~/.ssh and removed the same way.",
    );
    expect(calls.filter((c) => c.method === "DELETE")).toEqual([]);
  });
});

describe("key status and storage", () => {
  it("say why a key cannot be used, on its row and on the host using it", async () => {
    await load({
      keys: [key({ status: "mismatched" })],
      hosts: [host({ key_status: "missing", key: "gone" })],
    });
    expect($("#ssh-keys-list [data-key-name='web1_ed25519']").textContent).toContain(
      "The private key does not match marotte-keys/web1_ed25519/id.pub",
    );
    expect($("#ssh-hosts-list [data-alias='web1']").textContent).toContain(
      "The key's files are missing (gone); restore them or pick another key.",
    );
  });

  it("say when ssh may not use a managed host's entry, and stay quiet when it does", async () => {
    await load({
      hosts: [
        host({
          alias: "web1",
          mapping: "overridden",
          mapping_detail: "user: ssh uses user other from config.d/00-new.conf",
        }),
        host({
          alias: "web2",
          mapping: "unverified",
          mapping_detail: "marotte cannot read config.d/zz.conf",
        }),
        host({ alias: "web3" }),
        ATTICBOX,
      ],
    });
    expect($("#ssh-hosts-list [data-alias='web1']").textContent).toContain(
      "ssh may not use this entry: user: ssh uses user other from config.d/00-new.conf",
    );
    expect($("#ssh-hosts-list [data-alias='web2']").textContent).toContain(
      "ssh may not use this entry: marotte cannot read config.d/zz.conf",
    );
    expect($("#ssh-hosts-list [data-alias='web3']").textContent).not.toContain("ssh may not use");
    expect($("#ssh-hosts-list [data-alias='atticbox']").textContent).not.toContain(
      "ssh may not use",
    );
  });

  it("tag a legacy key as living in ~/.ssh", async () => {
    await load({ keys: [key({ name: "id_ed25519", ref: "id_ed25519", location: "legacy" })] });
    expect($("#ssh-keys-list [data-key-ref='id_ed25519']").textContent).toContain("in ~/.ssh");
  });

  it("hold Generate and Import with the reason when the storage cannot publish a key", async () => {
    await load({ problems: [{ code: "key_storage_unsupported", subject: "marotte-keys" }] });
    fill($("#ssh-generate-name") as HTMLInputElement, "web1_ed25519");
    const gen = $("#ssh-generate-form button[type='submit']") as HTMLButtonElement;
    expect(gen.disabled).toBe(true);
    expect($("#ssh-generate-error").textContent).toContain("cannot publish a key in one step");
    expect($("#ssh-import-error").textContent).toContain("cannot publish a key in one step");
    expect($("#ssh-problems").textContent).toContain(
      "generate or import keys in the shell instead",
    );
  });

  it("word a recovery copy and an uncertain key write", async () => {
    await load({
      problems: [
        {
          code: "recovery_needed",
          subject: ".marotte/displaced/config.ab.1",
          detail: "include_interrupted",
        },
      ],
    });
    expect($("#ssh-problems").textContent).toContain(
      "~/.ssh/.marotte/displaced/config.ab.1 holds a copy of config from an interrupted save",
    );
    on("POST", "/api/ssh/keys", () => ({
      status: 500,
      body: { error: "x", code: "key_write_uncertain", visible: "published" },
    }));
    fill($("#ssh-generate-name") as HTMLInputElement, "web1_ed25519");
    ($("#ssh-generate-form") as HTMLFormElement).requestSubmit();
    await settle();
    expect($("#ssh-generate-error").textContent).toBe(
      "marotte could not confirm the key was saved; reload Settings to see whether it is listed.",
    );
  });
});

describe("a save ssh may not use", () => {
  async function saveVerified(verification: unknown): Promise<void> {
    await load({ keys: [key()] });
    on("POST", "/api/ssh/hosts", () => ({
      status: 200,
      body: { view: { keys: [key()], hosts: [host()], problems: [], backups: [] }, verification },
    }));
    view({ keys: [key()], hosts: [host()] });
    fill($("#ssh-host-alias") as HTMLInputElement, "web1");
    fill($("#ssh-host-hostname") as HTMLInputElement, "10.0.0.5");
    fill($("#ssh-host-user") as HTMLInputElement, "deploy");
    ($("#ssh-host-form") as HTMLFormElement).requestSubmit();
    await settle();
  }

  it("says the save is published but unconfirmed, with the reason and the file", async () => {
    await saveVerified({
      state: "unverified",
      file: "config.d/00-new.conf",
      reason: "interference",
    });
    expect($("#ssh-host-error").textContent).toBe(
      "Saved, but marotte could not confirm ssh uses it: another config line wins in config.d/00-new.conf.",
    );
    expect(document.querySelector("#ssh-hosts-list [data-alias='web1']")).not.toBeNull();
  });

  it("names an unreadable file", async () => {
    await saveVerified({ state: "unverified", file: "config.d/zz.conf", reason: "unreadable" });
    expect($("#ssh-host-error").textContent).toBe(
      "Saved, but marotte could not confirm ssh uses it: a file marotte cannot read in config.d/zz.conf.",
    );
  });

  it("says nothing more for a verified save", async () => {
    await saveVerified({ state: "verified" });
    expect($("#ssh-host-error").textContent).toBe("");
  });
});

describe("the Include write's answers", () => {
  async function saveAnswering(status: number, body: unknown): Promise<string> {
    await load({ keys: [key()] });
    on("POST", "/api/ssh/hosts", () => ({ status, body }));
    fill($("#ssh-host-alias") as HTMLInputElement, "web1");
    fill($("#ssh-host-hostname") as HTMLInputElement, "10.0.0.5");
    fill($("#ssh-host-user") as HTMLInputElement, "deploy");
    ($("#ssh-host-form") as HTMLFormElement).requestSubmit();
    await settle();
    return $("#ssh-host-error").textContent;
  }

  it("give the manual Include line with a button that copies only the line", async () => {
    const write = vi.spyOn(navigator.clipboard, "writeText").mockResolvedValue();
    const text = await saveAnswering(409, { error: "x", code: "include_missing" });
    expect(text).toContain(
      "Add this line at the top of ~/.ssh/config, then save again: Include config.d/*.conf",
    );
    button($("#ssh-host-error"), "Copy line")!.click();
    await settle();
    expect(write).toHaveBeenCalledWith("Include config.d/*.conf");
    write.mockRestore();
  });

  it("say marotte left the person's save in place when config changed", async () => {
    expect(await saveAnswering(409, { error: "x", code: "config_changed" })).toBe(
      "~/.ssh/config changed while marotte was adding its Include line; marotte left your save at ~/.ssh/config without its Include line; try again.",
    );
  });

  it("say marotte.conf was published and whether ssh uses it when an editor created config first", async () => {
    expect(
      await saveAnswering(409, {
        error: "x",
        code: "config_changed",
        step: "race_stopped",
        mapping: "overridden",
        mapping_detail: "user: ssh uses user backup from config",
      }),
    ).toBe(
      "~/.ssh/config was created while marotte was adding its Include line; marotte saved the host in config.d/marotte.conf and left your config untouched. ssh may not use this entry: user: ssh uses user backup from config",
    );
    expect(
      await saveAnswering(409, {
        error: "x",
        code: "config_changed",
        step: "race_stopped",
        mapping: "verified",
      }),
    ).toBe(
      "~/.ssh/config was created while marotte was adding its Include line; marotte saved the host in config.d/marotte.conf and left your config untouched. ssh uses this entry.",
    );
  });

  it("name the other save on a conflict without calling either the latest", async () => {
    expect(
      await saveAnswering(409, {
        error: "x",
        code: "config_conflict",
        conflict_file: ".marotte/displaced/config.ab.2",
      }),
    ).toBe(
      "~/.ssh/config kept changing while marotte was adding its Include line. marotte left one save at ~/.ssh/config, without its Include line, and another in ~/.ssh/.marotte/displaced/config.ab.2; marotte cannot tell which is newer: compare the two.",
    );
  });

  it("describe what config held and the moved-aside file when the write failed", async () => {
    expect(
      await saveAnswering(500, {
        error: "x",
        code: "config_write_failed",
        step: "exchanged",
        observed: "marotte's Include line on top of the version marotte read",
        conflict_file: ".marotte/displaced/config.ab.1",
        surviving: [".marotte/displaced/config.ab.1"],
      }),
    ).toBe(
      "~/.ssh/config held marotte's Include line on top of the version marotte read when marotte stopped; the file it moved aside is ~/.ssh/.marotte/displaced/config.ab.1.",
    );
  });

  it("never claim config was unchanged when the write failed before any exchange", async () => {
    const text = await saveAnswering(500, {
      error: "could not read displaced/",
      code: "config_write_failed",
    });
    expect(text).toBe(
      "marotte could not add its Include line to ~/.ssh/config: could not read displaced/",
    );
    expect(text).not.toContain("unchanged");
  });

  it("ask for a reload when ~/.ssh points elsewhere", async () => {
    expect(await saveAnswering(409, { error: "x", code: "ssh_dir_moved" })).toBe(
      "~/.ssh now points somewhere else; reload Settings.",
    );
  });

  it("name the file that changed while marotte checked it", async () => {
    expect(
      await saveAnswering(409, {
        error: "x",
        code: "config_changed_during_check",
        file: "config.d/10-a.conf",
      }),
    ).toBe(
      "~/.ssh/config.d/10-a.conf changed while marotte was checking it; nothing was written; try again.",
    );
  });

  it("say marotte.conf was saved when the check after it stopped the Include line", async () => {
    expect(
      await saveAnswering(409, {
        error: "x",
        code: "config_changed_during_check",
        file: "config.d/10-a.conf",
        step: "published",
      }),
    ).toBe(
      "~/.ssh/config.d/10-a.conf changed while marotte was checking it; marotte saved the host in config.d/marotte.conf and left your config without its Include line; try again.",
    );
  });

  it("name the file that would grow past 256 KiB", async () => {
    expect(
      await saveAnswering(409, {
        error: "x",
        code: "config_too_large",
        file: "config.d/marotte.conf",
      }),
    ).toBe("~/.ssh/config.d/marotte.conf would be over 256 KiB; shorten it in the shell first.");
  });

  it("name each field another ssh config line overrides", async () => {
    expect(
      await saveAnswering(409, {
        error: "x",
        code: "overridden",
        fields: [{ field: "user", error: "ssh uses user backup from config.d/00-defaults.conf" }],
      }),
    ).toBe(
      "Another ssh config line overrides this host. User: ssh uses user backup from config.d/00-defaults.conf",
    );
    expect($("#ssh-host-user").getAttribute("aria-invalid")).toBe("true");
  });

  it("name the config line marotte cannot evaluate", async () => {
    expect(
      await saveAnswering(409, {
        error: "x",
        code: "config_unsupported",
        file: "config",
        line: 2,
        directive: "match",
        criterion: "exec",
      }),
    ).toBe(
      "~/.ssh/config line 2: marotte cannot evaluate match exec; change it in the shell first.",
    );
    expect(
      await saveAnswering(409, {
        error: "x",
        code: "config_unsupported",
        directive: "include",
        detail: "too_large",
      }),
    ).toBe(
      "The ssh config reached from ~/.ssh/config is too large for marotte to evaluate; trim its Include lines in the shell first.",
    );
    expect(
      await saveAnswering(409, {
        error: "x",
        code: "config_unsupported",
        alias: "atticbox",
        directive: "revokedhostkeys",
        detail: "relative_path",
      }),
    ).toBe(
      "ssh's revokedhostkeys setting for atticbox is a relative path, which ssh opens from whatever directory it runs in; make it absolute in the shell first.",
    );
    expect(
      await saveAnswering(409, {
        error: "x",
        code: "config_unsupported",
        alias: "atticbox",
        directive: "globalknownhostsfile",
        detail: "personal_shared",
      }),
    ).toBe(
      "ssh's globalknownhostsfile setting for atticbox also reaches ~/.ssh/known_hosts, so a key marotte adds there would not count as yours; remove that file from the global list in the shell first.",
    );
  });

  it("name the host-key source marotte cannot read and why", async () => {
    const cases: [string, string][] = [
      ["absent", "does not exist"],
      ["unreadable", "cannot be read"],
      ["not_regular", "is not a regular file"],
      ["too_large", "is over 1 MiB"],
      ["malformed", "is not a key list ssh can parse"],
    ];
    for (const [detail, words] of cases) {
      expect(
        await saveAnswering(409, {
          error: "x",
          code: "lookup_incomplete",
          source: "/etc/ssh/revoked",
          detail,
        }),
      ).toBe(
        `/etc/ssh/revoked, which ssh reads to check this host's key, ${words}; fix it or remove it from the ssh config in the shell first.`,
      );
    }
  });

  it("say a host-key lookup past the limit needs the source inspected, with no deletion advice", async () => {
    const text = await saveAnswering(409, {
      error: "x",
      code: "lookup_incomplete",
      source: "/etc/ssh/ssh_known_hosts",
      detail: "lookup_too_large",
    });
    expect(text).toBe(
      "The lines /etc/ssh/ssh_known_hosts holds for this host exceed what marotte reads. Inspect that source before retrying.",
    );
    expect(text).not.toMatch(/ssh-keygen -R|delete|remove/i);
  });

  it("list every displaced copy of config with its size, origin and state", async () => {
    const at = ".marotte/displaced/config.ab.";
    await load({
      backups: [
        { path: `${at}1`, size: 5, observed: 5, origin: "include", state: "verified" },
        { path: `${at}2`, size: 9, observed: 9, origin: "include", state: "pending" },
        { path: `${at}3`, size: 5, observed: 15, origin: "include", state: "differs" },
        { path: `${at}4`, size: 7, observed: 7, origin: "recovery", state: "verified" },
        { path: `${at}5`, size: 0, observed: 3, origin: "", state: "unrecorded" },
      ],
    });
    const items = [...document.querySelectorAll("#ssh-backups li")].map((li) => li.textContent);
    expect(items).toEqual([
      "~/.ssh/.marotte/displaced/config.ab.1, 5 bytes: the config marotte moved aside to add its Include line, unchanged since.",
      "~/.ssh/.marotte/displaced/config.ab.2, 9 bytes: the config marotte moved aside to add its Include line; checking it.",
      "~/.ssh/.marotte/displaced/config.ab.3, 15 bytes: the config marotte moved aside to add its Include line; it changed since marotte saved its 5 bytes.",
      "~/.ssh/.marotte/displaced/config.ab.4, 7 bytes: config contents recovered at start after an interrupted save; what it held earlier, and whether it is newer than ~/.ssh/config, is unknown, unchanged since.",
      "~/.ssh/.marotte/displaced/config.ab.5, 3 bytes: a copy of config from an interrupted save, not yet recorded.",
    ]);
    expect($("#ssh-backups").hidden).toBe(false);
  });

  it("hide the backup list when there is no displaced copy", async () => {
    await load({});
    expect($("#ssh-backups").hidden).toBe(true);
  });

  it("say a displaced copy changed without blaming an editor alone", async () => {
    await load({
      problems: [{ code: "config_backup", subject: ".marotte/displaced/config.ab.3" }],
    });
    expect($("#ssh-problems").textContent).toContain(
      "~/.ssh/.marotte/displaced/config.ab.3 changed after marotte saved it: an editor that kept ~/.ssh/config open while marotte added its Include line wrote there, or it was changed in the shell. Compare it with ~/.ssh/config.",
    );
  });

  it("ask for displaced copies to be deleted when they are full", async () => {
    await load({
      problems: [{ code: "displaced_full", subject: ".marotte/displaced", count: 4, bytes: 16 }],
    });
    expect($("#ssh-problems").textContent).toContain(
      "marotte kept 4 copies of ~/.ssh/config in ~/.ssh/.marotte/displaced; delete the ones you do not need so marotte can add its Include line again.",
    );
  });
});

describe("generate and import", () => {
  it("generates a key by name, clears the name and reads again", async () => {
    await load({});
    on("POST", "/api/ssh/keys", () => ({ status: 201, body: key() }));
    view({ keys: [key()] });
    const name = $("#ssh-generate-name") as HTMLInputElement;
    fill(name, "web1_ed25519");
    ($("#ssh-generate-form") as HTMLFormElement).requestSubmit();
    await settle();
    expect(callsTo("POST", "/api/ssh/keys")).toEqual([{ name: "web1_ed25519" }]);
    expect(name.value).toBe("");
    expect(document.querySelector("#ssh-keys-list [data-key-name='web1_ed25519']")).not.toBeNull();
  });

  it("puts a taken name's refusal on the name field", async () => {
    await load({});
    on("POST", "/api/ssh/keys", () => ({
      status: 409,
      body: { error: "a key with this name exists", code: "key_exists" },
    }));
    const name = $("#ssh-generate-name") as HTMLInputElement;
    fill(name, "web1");
    ($("#ssh-generate-form") as HTMLFormElement).requestSubmit();
    await settle();
    expect($("#ssh-generate-error").textContent).toBe("A key with this name exists.");
    expect(name.getAttribute("aria-invalid")).toBe("true");
    expect(name.value).toBe("web1");
  });

  it("holds Import key until a key is pasted", async () => {
    await load({});
    const submit = $("#ssh-import-form button[type='submit']") as HTMLButtonElement;
    fill($("#ssh-import-name") as HTMLInputElement, "old");
    expect(submit.disabled).toBe(true);
    const ta = $("#ssh-import-key") as HTMLTextAreaElement;
    ta.value = PRIVATE;
    ta.dispatchEvent(new Event("input", { bubbles: true }));
    expect(submit.disabled).toBe(false);
  });

  it("clears the pasted key on success and keeps it nowhere else", async () => {
    await load({});
    on("POST", "/api/ssh/keys", () => ({ status: 201, body: key({ name: "old" }) }));
    view({ keys: [key({ name: "old" })] });
    fill($("#ssh-import-name") as HTMLInputElement, "old");
    const ta = $("#ssh-import-key") as HTMLTextAreaElement;
    ta.value = PRIVATE;
    ta.dispatchEvent(new Event("input", { bubbles: true }));
    ($("#ssh-import-form") as HTMLFormElement).requestSubmit();
    await settle();
    expect(callsTo("POST", "/api/ssh/keys")).toEqual([{ name: "old", private_key: PRIVATE }]);
    expect(ta.value).toBe("");
    expect(ta.getAttribute("autocomplete")).toBe("off");
    expect(ta.getAttribute("spellcheck")).toBe("false");
    const stored = JSON.stringify({ ...localStorage, ...sessionStorage });
    expect(stored).not.toContain("PRIVATE KEY");
    const toasts = JSON.stringify(
      [toast.info, toast.success, toast.error, toast.errorWithAction, toast.showToast].map(
        (f) => vi.mocked(f).mock.calls,
      ),
    );
    expect(toasts).not.toContain("PRIVATE KEY");
    expect(document.body.textContent).not.toContain("b3BlbnNzaC1rZXktdjEAAAAABG5vbmU");
  });

  it("keeps the pasted key on a refusal and marks the key field", async () => {
    await load({});
    on("POST", "/api/ssh/keys", () => ({
      status: 400,
      body: {
        error: "invalid key",
        fields: [
          {
            field: "private_key",
            error: "not an unencrypted OpenSSH or PEM private key; remove its passphrase first",
          },
        ],
      },
    }));
    fill($("#ssh-import-name") as HTMLInputElement, "old");
    const ta = $("#ssh-import-key") as HTMLTextAreaElement;
    ta.value = "garbage";
    ta.dispatchEvent(new Event("input", { bubbles: true }));
    ($("#ssh-import-form") as HTMLFormElement).requestSubmit();
    await settle();
    expect(ta.value).toBe("garbage");
    expect(ta.getAttribute("aria-invalid")).toBe("true");
    expect($("#ssh-import-error").textContent).toBe(
      "Private key: not an unencrypted OpenSSH or PEM private key; remove its passphrase first",
    );
  });
});

describe("the host form", () => {
  it("holds Add host with the reason while no key is listed", async () => {
    await load({});
    const submit = $("#ssh-host-form button[type='submit']") as HTMLButtonElement;
    expect(submit.textContent.trim()).toBe("Add host");
    expect(submit.disabled).toBe(true);
    expect($("#ssh-host-error").textContent).toBe("Generate or import a key first.");
  });

  it("offers every key, and None plus every alias as the jump host", async () => {
    await load({
      keys: [key(), key({ name: "ops", ref: "ops", location: "legacy" })],
      hosts: [host(), ATTICBOX],
    });
    const keys = [...($("#ssh-host-key") as HTMLSelectElement).options].map((o) => [
      o.value,
      o.textContent,
    ]);
    expect(keys).toEqual([
      ["marotte-keys/web1_ed25519/id", "web1_ed25519"],
      ["ops", "ops (in ~/.ssh)"],
    ]);
    const jumps = [...($("#ssh-host-jump") as HTMLSelectElement).options].map((o) => [
      o.value,
      o.textContent,
    ]);
    expect(jumps).toEqual([
      ["", "None"],
      ["web1", "web1"],
      ["atticbox", "atticbox"],
    ]);
    expect(($("#ssh-host-port") as HTMLInputElement).value).toBe("22");
  });

  it("adds a host with the whole input, and reads again", async () => {
    await load({ keys: [key()], hosts: [ATTICBOX] });
    on("POST", "/api/ssh/hosts", () => ({
      status: 200,
      body: {
        view: { keys: [key()], hosts: [host(), ATTICBOX], problems: [], backups: [] },
        verification: { state: "verified" },
      },
    }));
    view({ keys: [key()], hosts: [host(), ATTICBOX] });
    fill($("#ssh-host-alias") as HTMLInputElement, "web1");
    fill($("#ssh-host-hostname") as HTMLInputElement, "10.0.0.5");
    fill($("#ssh-host-user") as HTMLInputElement, "deploy");
    fill($("#ssh-host-port") as HTMLInputElement, "2222");
    fill($("#ssh-host-jump") as HTMLSelectElement, "atticbox");
    fill($("#ssh-host-note") as HTMLInputElement, "Staging box");
    ($("#ssh-host-form") as HTMLFormElement).requestSubmit();
    await settle();
    expect(callsTo("POST", "/api/ssh/hosts")).toEqual([
      {
        alias: "web1",
        hostname: "10.0.0.5",
        user: "deploy",
        port: 2222,
        key: "marotte-keys/web1_ed25519/id",
        proxy_jump: "atticbox",
        note: "Staging box",
        replace: false,
      },
    ]);
    expect(($("#ssh-host-alias") as HTMLInputElement).value).toBe("");
    expect(($("#ssh-host-port") as HTMLInputElement).value).toBe("22");
    expect(document.querySelector("#ssh-hosts-list [data-alias='web1']")).not.toBeNull();
  });

  it("puts a field refusal on its input", async () => {
    await load({ keys: [key()] });
    on("POST", "/api/ssh/hosts", () => ({
      status: 400,
      body: { error: "invalid host", fields: [{ field: "proxy_jump", error: "unknown alias" }] },
    }));
    fill($("#ssh-host-alias") as HTMLInputElement, "web1");
    fill($("#ssh-host-hostname") as HTMLInputElement, "10.0.0.5");
    fill($("#ssh-host-user") as HTMLInputElement, "deploy");
    ($("#ssh-host-form") as HTMLFormElement).requestSubmit();
    await settle();
    expect($("#ssh-host-error").textContent).toBe("Jump host: unknown alias");
    expect($("#ssh-host-jump").getAttribute("aria-invalid")).toBe("true");
    expect(($("#ssh-host-alias") as HTMLInputElement).value).toBe("web1");
  });

  it("edits a managed host in place, with the alias read-only, and Cancel resets the form", async () => {
    await load({ keys: [key()], hosts: [host({ note: "Staging box", port: 2222 })] });
    button(row("web1"), "Edit")!.click();
    const alias = $("#ssh-host-alias") as HTMLInputElement;
    const submit = $("#ssh-host-form button[type='submit']") as HTMLButtonElement;
    const cancel = $("#ssh-host-cancel") as HTMLButtonElement;
    expect(alias.value).toBe("web1");
    expect(alias.readOnly).toBe(true);
    expect(($("#ssh-host-port") as HTMLInputElement).value).toBe("2222");
    expect(($("#ssh-host-note") as HTMLInputElement).value).toBe("Staging box");
    expect(submit.textContent.trim()).toBe("Save host");
    expect(cancel.hidden).toBe(false);

    on("POST", "/api/ssh/hosts", () => ({
      status: 200,
      body: {
        view: {
          keys: [key()],
          hosts: [host({ user: "ops", port: 2222 })],
          problems: [],
          backups: [],
        },
        verification: { state: "verified" },
      },
    }));
    fill($("#ssh-host-user") as HTMLInputElement, "ops");
    ($("#ssh-host-form") as HTMLFormElement).requestSubmit();
    await settle();
    expect(callsTo("POST", "/api/ssh/hosts")).toEqual([
      expect.objectContaining({
        alias: "web1",
        user: "ops",
        port: 2222,
        replace: true,
        revision: "0123456789abcdef",
      }),
    ]);
    expect(submit.textContent.trim()).toBe("Add host");
    expect(alias.readOnly).toBe(false);

    button(row("web1"), "Edit")!.click();
    cancel.click();
    expect(alias.value).toBe("");
    expect(alias.readOnly).toBe(false);
    expect(cancel.hidden).toBe(true);
    expect(submit.textContent.trim()).toBe("Add host");
  });
});

describe("a host another tab changed", () => {
  it("refuses the edit's save, reloads the list and lets a fresh Edit send the new revision", async () => {
    await load({ keys: [key()], hosts: [host()] });
    button(row("web1"), "Edit")!.click();
    on("POST", "/api/ssh/hosts", () => ({
      status: 409,
      body: { error: "moved", code: "host_moved", revision: "fedcba9876543210" },
    }));
    view({ keys: [key()], hosts: [host({ user: "ops", revision: "fedcba9876543210" })] });
    fill($("#ssh-host-user") as HTMLInputElement, "admin");
    ($("#ssh-host-form") as HTMLFormElement).requestSubmit();
    await settle();
    expect($("#ssh-host-form")?.textContent).toContain(
      "This host changed in another tab or the shell since it was loaded; reload Settings and try again.",
    );
    expect(row("web1").textContent).toContain("ops@10.0.0.5");
    button(row("web1"), "Edit")!.click();
    ($("#ssh-host-form") as HTMLFormElement).requestSubmit();
    await settle();
    expect(callsTo("POST", "/api/ssh/hosts").at(-1)).toMatchObject({
      revision: "fedcba9876543210",
    });
  });
});

describe("typed input and a build reload", () => {
  it("holds the page while a form has typed text, and lets go once it is cleared", async () => {
    await load({ keys: [key()], hosts: [] });
    expect(unsavedOwners()).toEqual([]);

    fill($("#ssh-generate-name") as HTMLInputElement, "spare");
    ($("#ssh-import-key") as HTMLTextAreaElement).value = "-----BEGIN";
    recheckUnsaved();
    fill($("#ssh-host-hostname") as HTMLInputElement, "10.0.0.9");
    expect(unsavedOwners()).toEqual([
      "a key name to generate",
      "a key to import",
      "a host being added or edited",
    ]);

    fill($("#ssh-generate-name") as HTMLInputElement, "");
    ($("#ssh-import-key") as HTMLTextAreaElement).value = "";
    fill($("#ssh-host-hostname") as HTMLInputElement, "");
    expect(unsavedOwners()).toEqual([]);
  });

  it("holds an edit only once a field differs from the host it opened", async () => {
    await load({ keys: [key()], hosts: [host()] });
    button(row("web1"), "Edit")!.click();
    recheckUnsaved();
    expect(unsavedOwners()).toEqual([]);

    fill($("#ssh-host-user") as HTMLInputElement, "ops");
    expect(unsavedOwners()).toEqual(["a host being added or edited"]);

    ($("#ssh-host-cancel") as HTMLButtonElement).click();
    recheckUnsaved();
    expect(unsavedOwners()).toEqual([]);
  });
});

describe("host rows", () => {
  it("show a hand-written host with its tag and no Edit or Remove", async () => {
    await load({ hosts: [ATTICBOX] });
    const r = row("atticbox");
    expect(r.textContent).toContain("root@192.0.2.77");
    expect(r.querySelector(".ssh-row-tag")?.textContent).toBe("managed in ~/.ssh/config");
    expect(button(r, "Edit")).toBeNull();
    expect(button(r, "Remove")).toBeNull();
    expect(button(r, "Test connection")).not.toBeNull();
  });

  it("show a managed host's port, jump host, key and note", async () => {
    await load({
      keys: [key()],
      hosts: [host({ port: 2222, proxy_jump: "atticbox", note: "Staging box" }), ATTICBOX],
    });
    const text = row("web1").textContent;
    expect(text).toContain("deploy@10.0.0.5:2222");
    expect(text).toContain("via atticbox");
    expect(text).toContain("web1_ed25519");
    expect(text).toContain("Staging box");
  });

  it("remove a managed host after the confirm", async () => {
    await load({ keys: [key()], hosts: [host()] });
    on("DELETE", "/api/ssh/hosts/web1?revision=0123456789abcdef", () => ({ status: 204 }));
    view({ keys: [key()] });
    button(row("web1"), "Remove")!.click();
    await settle();
    expect(confirm).toHaveBeenCalledWith(
      expect.objectContaining({
        title: "Remove web1?",
        body: "Its entry leaves marotte.conf; known_hosts keeps its key.",
      }),
    );
    expect(callsTo("DELETE", "/api/ssh/hosts/web1?revision=0123456789abcdef")).toHaveLength(1);
    expect(document.querySelector("#ssh-hosts-list [data-alias='web1']")).toBeNull();
  });

  it("reload the list when another tab changed the host being removed", async () => {
    await load({ keys: [key()], hosts: [host()] });
    on("DELETE", "/api/ssh/hosts/web1?revision=0123456789abcdef", () => ({
      status: 409,
      body: { error: "moved", code: "host_moved", revision: "fedcba9876543210" },
    }));
    view({ keys: [key()], hosts: [host({ user: "ops", revision: "fedcba9876543210" })] });
    button(row("web1"), "Remove")!.click();
    await settle();
    expect(row("web1").textContent).toContain("ops@10.0.0.5");
    expect(row("web1").querySelector(".ssh-test-line")?.textContent).toBe(
      "This host changed in another tab or the shell since it was loaded; reload Settings and try again.",
    );
    on("DELETE", "/api/ssh/hosts/web1?revision=fedcba9876543210", () => ({ status: 204 }));
    view({ keys: [key()] });
    button(row("web1"), "Remove")!.click();
    await settle();
    expect(callsTo("DELETE", "/api/ssh/hosts/web1?revision=fedcba9876543210")).toHaveLength(1);
  });

  it("say which hosts jump through a host whose removal is refused", async () => {
    await load({ keys: [key()], hosts: [host()] });
    on("DELETE", "/api/ssh/hosts/web1?revision=0123456789abcdef", () => ({
      status: 409,
      body: { error: "used as a jump host", code: "jump_in_use", used_by: ["web2"] },
    }));
    button(row("web1"), "Remove")!.click();
    await settle();
    expect(row("web1").querySelector(".ssh-test-line")?.textContent).toBe(
      "web2 jumps through this host; change it first.",
    );
  });
});

describe("test connection", () => {
  const NEW = {
    state: "new",
    host_pattern: "10.0.0.5",
    detail: "",
    keys: [
      { type: "ssh-ed25519", fingerprint: FP("B") },
      { type: "ecdsa-sha2-nistp256", fingerprint: FP("C") },
    ],
  };

  function line(alias: string): HTMLElement {
    return row(alias).querySelector<HTMLElement>(".ssh-test-line")!;
  }

  it("shows a new host's fingerprints, then trusts them and connects", async () => {
    await load({ keys: [key()], hosts: [host()] });
    on("POST", "/api/ssh/hosts/web1/scan", () => ({ status: 200, body: NEW }));
    button(row("web1"), "Test connection")!.click();
    await settle();
    expect(line("web1").getAttribute("role")).toBe("status");
    expect(line("web1").textContent).toContain(FP("B"));
    expect(line("web1").textContent).toContain(FP("C"));
    expect(callsTo("POST", "/api/ssh/hosts/web1/check")).toEqual([]);

    on("POST", "/api/ssh/hosts/web1/trust", () => ({
      status: 200,
      body: { ...NEW, state: "pinned" },
    }));
    on("POST", "/api/ssh/hosts/web1/check", () => ({
      status: 200,
      body: { code: "ok", detail: "" },
    }));
    button(line("web1"), "Trust and connect")!.click();
    await settle();
    expect(callsTo("POST", "/api/ssh/hosts/web1/trust")).toEqual([
      { host_pattern: "10.0.0.5", fingerprints: [FP("B"), FP("C")] },
    ]);
    expect(callsTo("POST", "/api/ssh/hosts/web1/check")).toEqual([{ host_pattern: "10.0.0.5" }]);
    expect(line("web1").textContent).toBe("Connected as deploy.");
  });

  it("never connects after another tab pointed the alias at another host", async () => {
    await load({ keys: [key()], hosts: [host()] });
    on("POST", "/api/ssh/hosts/web1/scan", () => ({ status: 200, body: NEW }));
    button(row("web1"), "Test connection")!.click();
    await settle();
    on("POST", "/api/ssh/hosts/web1/trust", () => ({
      status: 409,
      body: { error: "x", code: "target_moved", host_pattern: "10.0.0.9" },
    }));
    button(line("web1"), "Trust and connect")!.click();
    await settle();
    expect(line("web1").textContent).toBe(
      "This alias now points at 10.0.0.9, not the host you tested; test the connection again.",
    );
    expect(callsTo("POST", "/api/ssh/hosts/web1/check")).toEqual([]);
  });

  it("does not connect when the trust finds the keys pinned meanwhile", async () => {
    await load({ keys: [key()], hosts: [host()] });
    on("POST", "/api/ssh/hosts/web1/scan", () => ({ status: 200, body: NEW }));
    button(row("web1"), "Test connection")!.click();
    await settle();
    on("POST", "/api/ssh/hosts/web1/trust", () => ({
      status: 409,
      body: { error: "x", code: "state_moved", scan: { ...NEW, state: "pinned" } },
    }));
    button(line("web1"), "Trust and connect")!.click();
    await settle();
    expect(line("web1").textContent).toBe(
      "These keys were pinned in the meantime; test again to connect.",
    );
    expect(callsTo("POST", "/api/ssh/hosts/web1/check")).toEqual([]);
  });

  it("drops a pending confirmation when the host changes", async () => {
    await load({ keys: [key()], hosts: [host()] });
    on("POST", "/api/ssh/hosts/web1/scan", () => ({ status: 200, body: NEW }));
    button(row("web1"), "Test connection")!.click();
    await settle();
    expect(button(line("web1"), "Trust and connect")).not.toBeNull();
    view({ keys: [key()], hosts: [host({ hostname: "10.0.0.9" })] });
    dispatch({ type: "ssh_hosts_changed" });
    await settle();
    expect(line("web1").textContent).toBe("");
    expect(button(line("web1"), "Trust and connect")).toBeNull();
  });

  it("drops a test still in flight when the host changes", async () => {
    await load({ keys: [key()], hosts: [host()] });
    let release: () => void = () => undefined;
    const held = new Promise<void>((r) => {
      release = r;
    });
    const answered = globalThis.fetch;
    vi.stubGlobal("fetch", (input: RequestInfo | URL, init?: RequestInit) =>
      String(input).endsWith("/scan")
        ? held.then(() => answered(input, init))
        : answered(input, init),
    );
    on("POST", "/api/ssh/hosts/web1/scan", () => ({ status: 200, body: NEW }));
    button(row("web1"), "Test connection")!.click();
    await settle();
    view({ keys: [key()], hosts: [host({ hostname: "10.0.0.9" })] });
    dispatch({ type: "ssh_hosts_changed" });
    await settle();
    release();
    await settle();
    expect(line("web1").textContent).toBe("");
    expect(button(line("web1"), "Trust and connect")).toBeNull();
  });

  it("clears the line when a new host's keys are not trusted", async () => {
    await load({ keys: [key()], hosts: [host()] });
    on("POST", "/api/ssh/hosts/web1/scan", () => ({ status: 200, body: NEW }));
    button(row("web1"), "Test connection")!.click();
    await settle();
    button(line("web1"), "Cancel")!.click();
    expect(line("web1").textContent).toBe("");
    expect(callsTo("POST", "/api/ssh/hosts/web1/trust")).toEqual([]);
  });

  it("connects straight away to a pinned host", async () => {
    await load({ hosts: [ATTICBOX] });
    on("POST", "/api/ssh/hosts/atticbox/scan", () => ({
      status: 200,
      body: { ...NEW, host_pattern: "192.0.2.77", state: "pinned" },
    }));
    on("POST", "/api/ssh/hosts/atticbox/check", () => ({
      status: 200,
      body: { code: "auth_refused", detail: "Permission denied (publickey)." },
    }));
    button(row("atticbox"), "Test connection")!.click();
    await settle();
    expect(line("atticbox").textContent).toContain(
      "The host refused the key. Add the public key to the user's authorized_keys.",
    );
  });

  it("says to test again when the check finds no confirmed key", async () => {
    await load({ keys: [key()], hosts: [host()] });
    on("POST", "/api/ssh/hosts/web1/scan", () => ({
      status: 200,
      body: { ...NEW, state: "pinned" },
    }));
    on("POST", "/api/ssh/hosts/web1/check", () => ({
      status: 409,
      body: { error: "x", code: "not_pinned" },
    }));
    button(row("web1"), "Test connection")!.click();
    await settle();
    expect(line("web1").textContent).toBe(
      "~/.ssh/known_hosts holds no confirmed key for this host, so marotte did not connect; test again to confirm its key.",
    );
  });

  it.each([
    {
      name: "the missing Include",
      fields: [
        { field: "include", error: "~/.ssh/config does not start with Include config.d/*.conf" },
      ],
      want: "ssh does not read this host: ~/.ssh/config does not start with Include config.d/*.conf. Add that line at the top of ~/.ssh/config in the shell, then test again.",
    },
    {
      name: "another known-hosts list",
      fields: [
        {
          field: "userknownhostsfile",
          error: "ssh reads /var/empty/kh for gw, not ~/.ssh/known_hosts",
        },
      ],
      want: "ssh reads /var/empty/kh for gw, not ~/.ssh/known_hosts, so a key marotte confirms would never be used. Fix the ssh config in the shell first.",
    },
    {
      name: "an overridden field",
      fields: [{ field: "user", error: "ssh uses backup from config.d/00-a.conf" }],
      want: "ssh would not connect to this host as saved. User: ssh uses backup from config.d/00-a.conf. Fix the ssh config in the shell first.",
    },
  ])("names $name before any connection", async ({ fields, want }) => {
    await load({ keys: [key()], hosts: [host()] });
    on("POST", "/api/ssh/hosts/web1/scan", () => ({
      status: 409,
      body: { error: "x", code: "config_mismatch", fields },
    }));
    button(row("web1"), "Test connection")!.click();
    await settle();
    expect(line("web1").textContent).toBe(want);
    expect(callsTo("POST", "/api/ssh/hosts/web1/check")).toEqual([]);
  });

  it("refuses a changed key with no way to trust it", async () => {
    await load({ keys: [key()], hosts: [host({ port: 2222 })] });
    on("POST", "/api/ssh/hosts/web1/scan", () => ({
      status: 200,
      body: { ...NEW, state: "changed", host_pattern: "[10.0.0.5]:2222" },
    }));
    button(row("web1"), "Test connection")!.click();
    await settle();
    expect(line("web1").textContent).toBe(
      "The host at [10.0.0.5]:2222 presented a different key than the one pinned in known_hosts, so marotte will not connect or replace it. If the host was reinstalled, remove the old key with ssh-keygen -R '[10.0.0.5]:2222' in the shell, then test again.",
    );
    expect(button(line("web1"), "Trust and connect")).toBeNull();
    expect(callsTo("POST", "/api/ssh/hosts/web1/check")).toEqual([]);
  });

  it("names an unreachable host with ssh's own words after it", async () => {
    await load({ keys: [key()], hosts: [host()] });
    on("POST", "/api/ssh/hosts/web1/scan", () => ({
      status: 200,
      body: { state: "unreachable", host_pattern: "10.0.0.5", detail: "timed out", keys: [] },
    }));
    button(row("web1"), "Test connection")!.click();
    await settle();
    expect(line("web1").textContent).toBe("No answer from 10.0.0.5. timed out");
    expect(line("web1").querySelector(".ssh-test-detail")?.textContent).toBe("timed out");
  });

  it("shows the fresh scan when the keys moved before the trust", async () => {
    await load({ keys: [key()], hosts: [host()] });
    on("POST", "/api/ssh/hosts/web1/scan", () => ({ status: 200, body: NEW }));
    button(row("web1"), "Test connection")!.click();
    await settle();
    on("POST", "/api/ssh/hosts/web1/trust", () => ({
      status: 409,
      body: {
        error: "the host keys changed since the scan",
        code: "state_moved",
        scan: { ...NEW, state: "revoked" },
      },
    }));
    button(line("web1"), "Trust and connect")!.click();
    await settle();
    expect(line("web1").textContent).toBe(
      "The host at 10.0.0.5 presented a key that known_hosts marks as revoked, so marotte will not connect.",
    );
    expect(callsTo("POST", "/api/ssh/hosts/web1/check")).toEqual([]);
  });
});

describe("reading the view", () => {
  it("reads again on ssh_hosts_changed and on a page resume once loaded", async () => {
    await load({});
    view({ keys: [key()] });
    dispatch({ type: "ssh_hosts_changed" });
    await settle();
    expect(document.querySelector("#ssh-keys-list [data-key-name='web1_ed25519']")).not.toBeNull();
    emitBus(BUS_PAGE_RESUMED);
    await settle();
    expect(callsTo("GET", "/api/ssh")).toHaveLength(3);
  });

  it("keeps the last view on a failed read and offers Retry", async () => {
    await load({ keys: [key()] });
    on("GET", "/api/ssh", () => ({ status: 500, body: { error: "boom" } }));
    expect(await refreshSSH()).toBe(false);
    await settle();
    expect(document.querySelector("#ssh-keys-list [data-key-name='web1_ed25519']")).not.toBeNull();
    const status = $("#ssh-read-error");
    expect(status.hidden).toBe(false);
    expect(status.textContent).toContain("Could not read the SSH hosts.");
    view({});
    button(status, "Retry")!.click();
    await settle();
    expect(status.hidden).toBe(true);
    expect(document.querySelectorAll("#ssh-keys-list [data-key-name]")).toHaveLength(0);
  });

  it("says why marotte cannot use the SSH folder, with nothing to retry", async () => {
    const error = "SSH hosts are off: ~/.ssh is on a network filesystem (nfs).";
    on("GET", "/api/ssh", () => ({ status: 503, body: { error, code: "ssh_off" } }));
    expect(await refreshSSH()).toBe(false);
    await settle();
    const status = $("#ssh-read-error");
    expect(status.hidden).toBe(false);
    expect(status.textContent).toBe(error);
    expect(status.querySelector("button")).toBeNull();
  });

  it("names each problem the server reports", async () => {
    await load({
      problems: [
        { code: "config_unreadable", subject: "config" },
        { code: "managed_block_skipped", subject: "web9" },
      ],
    });
    const p = $("#ssh-problems");
    expect(p.hidden).toBe(false);
    expect(p.textContent).toContain("~/.ssh/config could not be read");
    expect(p.textContent).toContain("web9");
  });
});

describe("answers that arrive late", () => {
  it("keep a newer read's data when a save answers after it, then read again", async () => {
    await load({ keys: [key()], hosts: [] });
    const save = held();
    on("POST", "/api/ssh/hosts", () => save.reply);
    fill($("#ssh-host-alias") as HTMLInputElement, "web1");
    fill($("#ssh-host-hostname") as HTMLInputElement, "10.0.0.5");
    fill($("#ssh-host-user") as HTMLInputElement, "deploy");
    ($("#ssh-host-form") as HTMLFormElement).requestSubmit();
    await settle();
    view({ keys: [key()], hosts: [host({ user: "ops" })] });
    dispatch({ type: "ssh_hosts_changed" });
    await settle();
    expect(row("web1").textContent).toContain("ops@10.0.0.5");
    const reads = callsTo("GET", "/api/ssh").length;

    save.release({
      status: 200,
      body: {
        view: viewBody({ keys: [key()], hosts: [host()] }),
        verification: { state: "verified" },
      },
    });
    await settle();
    expect(row("web1").textContent).toContain("ops@10.0.0.5");
    expect(callsTo("GET", "/api/ssh")).toHaveLength(reads + 1);
  });

  it("follow a read started before the save with another read", async () => {
    await load({ keys: [key()], hosts: [] });
    const read = held();
    on("GET", "/api/ssh", () => read.reply);
    dispatch({ type: "ssh_hosts_changed" });
    await settle();
    on("POST", "/api/ssh/hosts", () => ({
      status: 200,
      body: {
        view: viewBody({ keys: [key()], hosts: [host()] }),
        verification: { state: "verified" },
      },
    }));
    fill($("#ssh-host-alias") as HTMLInputElement, "web1");
    fill($("#ssh-host-hostname") as HTMLInputElement, "10.0.0.5");
    fill($("#ssh-host-user") as HTMLInputElement, "deploy");
    ($("#ssh-host-form") as HTMLFormElement).requestSubmit();
    await settle();
    view({ keys: [key()], hosts: [host({ note: "after the save" })] });
    read.release({ status: 200, body: viewBody({ keys: [key()] }) });
    await settle();
    expect(row("web1").textContent).toContain("after the save");
    expect(callsTo("GET", "/api/ssh")).toHaveLength(3);
  });
});

describe("drafts typed while a request is pending", () => {
  it("keep another host opened for editing when a save answers", async () => {
    const web2 = host({ alias: "web2", hostname: "10.0.0.6", revision: "1111111111111111" });
    await load({ keys: [key()], hosts: [host(), web2] });
    const save = held();
    on("POST", "/api/ssh/hosts", () => save.reply);
    fill($("#ssh-host-alias") as HTMLInputElement, "web3");
    fill($("#ssh-host-hostname") as HTMLInputElement, "10.0.0.7");
    fill($("#ssh-host-user") as HTMLInputElement, "deploy");
    ($("#ssh-host-form") as HTMLFormElement).requestSubmit();
    await settle();
    button(row("web2"), "Edit")!.click();
    const user = $("#ssh-host-user") as HTMLInputElement;
    expect(user.disabled).toBe(false);
    fill(user, "ops");

    view({ keys: [key()], hosts: [host(), web2, host({ alias: "web3", hostname: "10.0.0.7" })] });
    save.release({
      status: 200,
      body: { view: viewBody({ keys: [key()], hosts: [] }), verification: { state: "verified" } },
    });
    await settle();
    expect(($("#ssh-host-alias") as HTMLInputElement).value).toBe("web2");
    expect(user.value).toBe("ops");
    expect(
      ($("#ssh-host-form button[type='submit']") as HTMLButtonElement).textContent.trim(),
    ).toBe("Save host");
    expect(unsavedOwners()).toEqual(["a host being added or edited"]);
  });

  it("keep a key pasted and a name typed while an import was pending", async () => {
    await load({});
    const imp = held();
    on("POST", "/api/ssh/keys", () => imp.reply);
    view({ keys: [key({ name: "old" })] });
    const name = $("#ssh-import-name") as HTMLInputElement;
    const ta = $("#ssh-import-key") as HTMLTextAreaElement;
    fill(name, "old");
    ta.value = PRIVATE;
    ta.dispatchEvent(new Event("input", { bubbles: true }));
    ($("#ssh-import-form") as HTMLFormElement).requestSubmit();
    await settle();
    const other = PRIVATE.replace("b3BlbnNzaC1rZXktdjEAAAAABG5vbmU", "b3RoZXI");
    ta.value = other;
    ta.dispatchEvent(new Event("input", { bubbles: true }));
    fill(name, "spare");

    imp.release({ status: 201, body: key({ name: "old" }) });
    await settle();
    expect(ta.value).toBe(other);
    expect(name.value).toBe("spare");
  });
});

describe("a refusal that answers after the draft moved on", () => {
  it("names the host it refused and marks none of the other host's fields", async () => {
    const web2 = host({ alias: "web2", hostname: "10.0.0.6", revision: "1111111111111111" });
    await load({ keys: [key()], hosts: [host(), web2] });
    const save = held();
    on("POST", "/api/ssh/hosts", () => save.reply);
    fill($("#ssh-host-alias") as HTMLInputElement, "web3");
    fill($("#ssh-host-hostname") as HTMLInputElement, "10.0.0.7");
    fill($("#ssh-host-user") as HTMLInputElement, "deploy");
    ($("#ssh-host-form") as HTMLFormElement).requestSubmit();
    await settle();
    button(row("web2"), "Edit")!.click();

    save.release({ status: 409, body: { error: "taken", code: "alias_taken" } });
    await settle();
    expect($("#ssh-host-error").textContent).toBe("web3: Another host already uses this alias.");
    expect($("#ssh-host-alias").getAttribute("aria-invalid")).toBeNull();
    expect(($("#ssh-host-alias") as HTMLInputElement).value).toBe("web2");
  });

  it("names the key it refused when another name was typed meanwhile", async () => {
    await load({});
    const gen = held();
    on("POST", "/api/ssh/keys", () => gen.reply);
    const name = $("#ssh-generate-name") as HTMLInputElement;
    fill(name, "web1");
    ($("#ssh-generate-form") as HTMLFormElement).requestSubmit();
    await settle();
    fill(name, "spare");

    gen.release({ status: 409, body: { error: "exists", code: "key_exists" } });
    await settle();
    expect($("#ssh-generate-error").textContent).toBe("web1: A key with this name exists.");
    expect(name.getAttribute("aria-invalid")).toBeNull();
    expect(name.value).toBe("spare");
  });
});

describe("the host form's selects", () => {
  const keys = [key(), key({ name: "ops", ref: "ops", location: "legacy" })];

  it("hold an edit whose only change is the Key", async () => {
    await load({ keys, hosts: [host(), ATTICBOX] });
    button(row("web1"), "Edit")!.click();
    recheckUnsaved();
    expect(unsavedOwners()).toEqual([]);
    fill($("#ssh-host-key") as HTMLSelectElement, "ops");
    expect(unsavedOwners()).toEqual(["a host being added or edited"]);
  });

  it("hold an edit whose only change is the Jump host", async () => {
    await load({ keys, hosts: [host(), ATTICBOX] });
    button(row("web1"), "Edit")!.click();
    recheckUnsaved();
    expect(unsavedOwners()).toEqual([]);
    fill($("#ssh-host-jump") as HTMLSelectElement, "atticbox");
    expect(unsavedOwners()).toEqual(["a host being added or edited"]);
  });

  it("hold nothing on a fresh add form once their options are filled, and hold a changed Key", async () => {
    await load({ keys, hosts: [host()] });
    recheckUnsaved();
    expect(unsavedOwners()).toEqual([]);
    fill($("#ssh-host-key") as HTMLSelectElement, "ops");
    expect(unsavedOwners()).toEqual(["a host being added or edited"]);
  });

  it("never offer none as the jump host", async () => {
    const none = host({ alias: "None", key: "", identity_file: "~/.ssh/id", hand_written: true });
    await load({ keys: [key()], hosts: [host(), none] });
    const jumps = [...($("#ssh-host-jump") as HTMLSelectElement).options].map((o) => o.value);
    expect(jumps).toEqual(["", "web1"]);
  });
});

describe("values as typed", () => {
  it("send a padded alias as typed and show the server's refusal on it", async () => {
    await load({ keys: [key()] });
    on("POST", "/api/ssh/hosts", () => ({
      status: 400,
      body: {
        error: "invalid host",
        fields: [{ field: "alias", error: "lowercase letters, digits, '.', '_' and '-' only" }],
      },
    }));
    const alias = $("#ssh-host-alias") as HTMLInputElement;
    fill(alias, " web1 ");
    fill($("#ssh-host-hostname") as HTMLInputElement, " 10.0.0.5");
    fill($("#ssh-host-user") as HTMLInputElement, "deploy ");
    ($("#ssh-host-form") as HTMLFormElement).requestSubmit();
    await settle();
    expect(callsTo("POST", "/api/ssh/hosts")).toEqual([
      expect.objectContaining({ alias: " web1 ", hostname: " 10.0.0.5", user: "deploy " }),
    ]);
    expect(alias.getAttribute("aria-invalid")).toBe("true");
    expect($("#ssh-host-error").textContent).toBe(
      "Alias: lowercase letters, digits, '.', '_' and '-' only",
    );
  });

  it("send a padded key name as typed", async () => {
    await load({});
    on("POST", "/api/ssh/keys", () => ({
      status: 400,
      body: { error: "invalid key", fields: [{ field: "name", error: "not a key name" }] },
    }));
    const name = $("#ssh-generate-name") as HTMLInputElement;
    fill(name, " spare ");
    ($("#ssh-generate-form") as HTMLFormElement).requestSubmit();
    await settle();
    expect(callsTo("POST", "/api/ssh/keys")).toEqual([{ name: " spare " }]);
    expect(name.getAttribute("aria-invalid")).toBe("true");
  });
});
