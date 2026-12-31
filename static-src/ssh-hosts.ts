// Settings → Integrations → SSH hosts: key rows, host rows, their forms and each host's test line. The server
// validates every field; the forms only hold their button until the required fields are filled.

import { el } from "@cplieger/reactive";
import { join } from "@cplieger/keyenc";

import { wireAddForm } from "./add-form.js";
import type { AddForm } from "./add-form.js";
import { apiGetTypedOrError } from "./api-client.js";
import { BUS_PAGE_RESUMED, onBus, onSSE } from "./bus.js";
import { confirm } from "./confirm.js";
import { maybeEl } from "./dom.js";
import { reconcile } from "./reconcile.js";
import { spinnerEl } from "./spinner.js";
import { holdUnsaved } from "./unsaved.js";
import { copyClipboard } from "./actions/messages.js";
import { serverSentence } from "./actions/server-sentence.js";
import {
  checkHost,
  createKey,
  removeHost,
  saveHost,
  scanHost,
  sshFailureOf,
  trustHost,
} from "./actions/ssh.js";
import type { SSHFailure } from "./actions/ssh.js";
import { decodeSSHView } from "./wire/decoders.gen.js";
import type {
  SSHBackup,
  SSHCheck,
  SSHFieldError,
  SSHHost,
  SSHKey,
  SSHKeyStatus,
  SSHProblem,
  SSHRefusal,
  SSHScan,
  SSHVerification,
  SSHVerificationReason,
  SSHView,
} from "./wire/types.gen.js";

type Line = string | readonly (Node | string)[];

/** One host's test line: a step in flight, a new host's keys awaiting the person's confirm, or an outcome. */
type TestState =
  | { readonly kind: "busy"; readonly text: string }
  | { readonly kind: "new"; readonly scan: SSHScan }
  | { readonly kind: "said"; readonly line: Line };

let view: SSHView | null = null;
/** The read in flight, and the invalidation count it must reach: a read that ends behind `wanted` reads again. */
let reading: Promise<boolean> | null = null;
let wanted = 0;
let unsubscribe: (() => void)[] = [];
const tests = new Map<string, TestState>();
/** Each alias's test in flight and the host fields it started on; a step of another run paints nothing. */
const testRuns = new Map<string, { readonly run: number; readonly host: string }>();
let nextRun = 0;
/** The alias the host form edits, or null while it adds. */
let editing: string | null = null;
/** The stored revision of the host being edited, sent with its replacing Save. */
let editingRevision = "";
let generateForm: AddForm | null = null;
let importForm: AddForm | null = null;
let hostForm: AddForm | null = null;
/** The host form's typed fields as it was last opened (blank, or the host being edited). */
let hostOpened = "";

const FIELD_LABELS: ReadonlyMap<string, string> = new Map([
  ["alias", "Alias"],
  ["hostname", "Host"],
  ["user", "User"],
  ["port", "Port"],
  ["key", "Key"],
  ["proxy_jump", "Jump host"],
  ["note", "Note"],
  ["name", "Name"],
  ["private_key", "Private key"],
]);

const NO_KEY = "Generate or import a key first.";
const KEYS_UNSUPPORTED =
  "Generate and import are off: ~/.ssh's storage cannot publish a key in one step.";

function names(list: readonly string[]): string {
  return list.join(", ");
}

/** The words for a coded refusal. */
const INCLUDE_LINE = "Include config.d/*.conf";

function refusalText(r: SSHRefusal): string {
  const users = r.used_by ?? [];
  switch (r.code) {
    case "alias_taken":
      return "Another host already uses this alias.";
    case "hand_written":
      return "This host is managed in ~/.ssh/config; edit it there.";
    case "unknown_alias":
      return "This host is no longer listed.";
    case "host_moved":
      return "This host changed in another tab or the shell since it was loaded; reload Settings and try again.";
    case "remove_unverified":
      return `marotte removed the host, but ~/.ssh/${r.file ?? "config.d/marotte.conf"} changed right after; reload Settings.`;
    case "jump_in_use":
      return users.length === 1
        ? `${names(users)} jumps through this host; change it first.`
        : `${names(users)} jump through this host; change them first.`;
    case "key_exists":
      return "A key with this name exists.";
    case "key_storage_unsupported":
      return "~/.ssh's storage cannot publish a key in one step; generate or import keys in the shell instead.";
    case "key_write_failed":
      return "The key could not be saved; nothing was published.";
    case "key_write_uncertain":
      return "marotte could not confirm the key was saved; reload Settings to see whether it is listed.";
    case "key_unusable":
      return keyStatusText(r.ref ?? "", r.status ?? "missing");
    case "config_unreadable":
      return "~/.ssh/config or config.d/marotte.conf could not be read; fix it in the shell first.";
    case "overridden":
      return `Another ssh config line overrides this host. ${(r.fields ?? [])
        .map((x) => `${FIELD_LABELS.get(x.field) ?? x.field}: ${x.error}`)
        .join("; ")}`;
    case "config_mismatch":
      return mismatchText(r.fields ?? []);
    case "config_unsupported":
      return unsupportedText(r);
    case "config_too_large":
      return `~/.ssh/${r.file ?? "config"} would be over 256 KiB; shorten it in the shell first.`;
    case "config_changed":
      if (r.step === "race_stopped") {
        return `~/.ssh/config was created while marotte was adding its Include line; marotte saved the host in config.d/marotte.conf and left your config untouched. ${
          r.mapping === "verified"
            ? "ssh uses this entry."
            : `ssh may not use this entry: ${r.mapping_detail ?? "marotte could not check it"}`
        }`;
      }
      return "~/.ssh/config changed while marotte was adding its Include line; marotte left your save at ~/.ssh/config without its Include line; try again.";
    case "config_conflict":
      return `~/.ssh/config kept changing while marotte was adding its Include line. marotte left one save at ~/.ssh/config, without its Include line, and another in ~/.ssh/${r.conflict_file ?? ""}; marotte cannot tell which is newer: compare the two.`;
    case "include_missing":
      return `Add this line at the top of ~/.ssh/config, then save again: ${INCLUDE_LINE}`;
    case "config_write_failed":
      return r.observed === undefined
        ? `marotte could not add its Include line to ~/.ssh/config: ${r.error}`
        : `~/.ssh/config held ${r.observed} when marotte stopped; the file it moved aside is ~/.ssh/${r.conflict_file ?? ""}.`;
    case "ssh_off":
      return r.error;
    case "ssh_unavailable":
      return "The OpenSSH client is not installed in this container.";
    case "resolve_failed":
      return "ssh could not resolve this alias to a valid host name and port.";
    case "key_moved":
      return "The host presented other keys than the ones shown; test again.";
    case "state_moved":
      return "The host's keys changed since the test; test again.";
    case "target_moved":
      return `This alias now points at ${r.host_pattern ?? "another host"}, not the host you tested; test the connection again.`;
    case "not_pinned":
      return "~/.ssh/known_hosts holds no confirmed key for this host, so marotte did not connect; test again to confirm its key.";
    case "ssh_dir_moved":
      return "~/.ssh now points somewhere else; reload Settings.";
    case "config_changed_during_check":
      return `~/.ssh/${r.file ?? "config"} changed while marotte was checking it; ${
        r.step === "published"
          ? "marotte saved the host in config.d/marotte.conf and left your config without its Include line"
          : "nothing was written"
      }; try again.`;
    case "lookup_incomplete":
      if (r.detail === "lookup_too_large") {
        return `The lines ${r.source ?? "a host-key file"} holds for this host exceed what marotte reads. Inspect that source before retrying.`;
      }
      return `${r.source ?? "A host-key file"}, which ssh reads to check this host's key, ${sourceWords(r.detail)}; fix it or remove it from the ssh config in the shell first.`;
  }
}

/** Why marotte could not read a host-key source, from lookup_incomplete's detail. */
function sourceWords(detail: string | undefined): string {
  switch (detail) {
    case "absent":
      return "does not exist";
    case "not_regular":
      return "is not a regular file";
    case "too_large":
      return "is over 1 MiB";
    case "malformed":
      return "is not a key list ssh can parse";
    default:
      return "cannot be read";
  }
}

/** Why ssh would reach a host otherwise than marotte lists it, from config_mismatch's fields. */
function mismatchText(fields: readonly SSHFieldError[]): string {
  const first = fields[0];
  if (first?.field === "include") {
    return `ssh does not read this host: ${first.error}. Add that line at the top of ~/.ssh/config in the shell, then test again.`;
  }
  if (first?.field === "userknownhostsfile") {
    return `${first.error}, so a key marotte confirms would never be used. Fix the ssh config in the shell first.`;
  }
  const detail = fields
    .map((x) => `${FIELD_LABELS.get(x.field) ?? x.field}: ${x.error}`)
    .join("; ");
  return `ssh would not connect to this host as saved. ${detail}. Fix the ssh config in the shell first.`;
}

/** The words for a config line, or a closure, marotte will not evaluate. */
function unsupportedText(r: SSHRefusal): string {
  if (r.detail === "too_large") {
    return "The ssh config reached from ~/.ssh/config is too large for marotte to evaluate; trim its Include lines in the shell first.";
  }
  if (r.detail === "relative_path") {
    return `ssh's ${r.directive ?? "known-hosts"} setting for ${r.alias ?? "this host"} is a relative path, which ssh opens from whatever directory it runs in; make it absolute in the shell first.`;
  }
  if (r.detail === "personal_shared") {
    return `ssh's ${r.directive ?? "globalknownhostsfile"} setting for ${r.alias ?? "this host"} also reaches ~/.ssh/known_hosts, so a key marotte adds there would not count as yours; remove that file from the global list in the shell first.`;
  }
  const where =
    r.file === undefined ? "~/.ssh/config" : r.file.startsWith("/") ? r.file : `~/.ssh/${r.file}`;
  const at = r.line === undefined ? where : `${where} line ${String(r.line)}`;
  const what = [r.directive ?? "include", r.criterion]
    .filter((x) => x !== undefined && x !== "")
    .join(" ");
  return `${at}: marotte cannot evaluate ${what}; change it in the shell first.`;
}

function problemText(p: SSHProblem): string {
  switch (p.code) {
    case "config_unreadable":
      return `~/.ssh/${p.subject} could not be read (a symlink, not a regular file, or too large), so its hosts are not listed.`;
    case "managed_block_skipped":
      return `The host ${p.subject} in config.d/marotte.conf is not valid and is left out; the next change rewrites the file without it.`;
    case "recovery_needed":
      return p.detail === "mount"
        ? `~/.ssh/${p.subject} is a mount point inside ~/.ssh/.marotte; marotte left it untouched.`
        : p.detail === "include_interrupted"
          ? `~/.ssh/${p.subject} holds a copy of config from an interrupted save; it may hold an editor's save. Move it away once checked.`
          : `~/.ssh/${p.subject} holds files marotte could not classify at start; move it away once checked.`;
    case "key_storage_unsupported":
      return "~/.ssh's storage cannot publish a key in one step; generate or import keys in the shell instead.";
    case "config_backup":
      return `~/.ssh/${p.subject} changed after marotte saved it: an editor that kept ~/.ssh/config open while marotte added its Include line wrote there, or it was changed in the shell. Compare it with ~/.ssh/config.`;
    case "displaced_full":
      return `marotte kept ${String(p.count ?? 0)} copies of ~/.ssh/config in ~/.ssh/.marotte/displaced; delete the ones you do not need so marotte can add its Include line again.`;
  }
}

/** The words for one displaced copy of config: where it is, its size now, where it came from and its state. */
function backupText(b: SSHBackup): string {
  const head = `~/.ssh/${b.path}, ${String(b.observed)} bytes: `;
  const origin =
    b.origin === "recovery"
      ? "config contents recovered at start after an interrupted save; what it held earlier, and whether it is newer than ~/.ssh/config, is unknown"
      : "the config marotte moved aside to add its Include line";
  switch (b.state) {
    case "verified":
      return `${head}${origin}, unchanged since.`;
    case "pending":
      return `${head}${origin}; checking it.`;
    case "differs":
      return `${head}${origin}; it changed since marotte saved its ${String(b.size)} bytes.`;
    case "unrecorded":
      return `${head}a copy of config from an interrupted save, not yet recorded.`;
  }
}

/** The words for a key that cannot be used as shown. */
function keyStatusText(ref: string, status: SSHKeyStatus): string {
  switch (status) {
    case "usable":
      return "";
    case "missing":
      return `The key's files are missing (${ref}); restore them or pick another key.`;
    case "mismatched":
      return `The private key does not match ${ref}.pub; ssh would sign with a different key than this one.`;
    case "unreadable":
      return `The private key ${ref} cannot be read without a passphrase.`;
  }
}

function keysUnsupported(v: SSHView | null): boolean {
  return v?.problems.some((p) => p.code === "key_storage_unsupported") ?? false;
}

function keyLabel(k: SSHKey): string {
  return k.location === "legacy" ? `${k.name} (in ~/.ssh)` : k.name;
}

/** A failure's sentence, and the field it names when one does. */
function failureLine(
  f: SSHFailure,
  err: { readonly message: string; readonly status?: number },
  fallback: string,
): { text: string; field: string | null } {
  const first = f.fields[0];
  if (first !== undefined) {
    const text = f.fields
      .map((x) => `${FIELD_LABELS.get(x.field) ?? x.field}: ${x.error}`)
      .join("; ");
    return { text, field: first.field };
  }
  if (f.refusal !== null) {
    const field =
      f.refusal.code === "key_exists"
        ? "name"
        : f.refusal.code === "alias_taken" || f.refusal.code === "hand_written"
          ? "alias"
          : f.refusal.code === "overridden"
            ? (f.refusal.fields?.[0]?.field ?? null)
            : null;
    return { text: refusalText(f.refusal), field };
  }
  return { text: serverSentence(err, fallback), field: null };
}

function target(h: SSHHost): string {
  const name = h.hostname === "" ? h.alias : h.hostname;
  const at = h.user === "" ? "" : `${h.user}@`;
  if (h.port === 0 || h.port === 22) {
    return at + name;
  }
  return name.includes(":") ? `${at}[${name}]:${String(h.port)}` : `${at}${name}:${String(h.port)}`;
}

function smallButton(label: string, onClick: () => void): HTMLButtonElement {
  const b = el("button", { type: "button", className: "btn-small" }, label) as HTMLButtonElement;
  b.addEventListener("click", onClick);
  return b;
}

function withDetail(text: string, detail: string): Line {
  return detail === "" ? text : [text, " ", el("span", { className: "ssh-test-detail" }, detail)];
}

// --- Reading ---

function subscribe(): void {
  if (unsubscribe.length > 0) {
    return;
  }
  unsubscribe = [
    onSSE("ssh_hosts_changed", () => {
      void refreshSSH();
    }),
    onBus(BUS_PAGE_RESUMED, () => {
      void refreshSSH();
    }),
  ];
}

/** `off` is the server's sentence while marotte cannot use ~/.ssh at all, which no new read changes. */
function paintReadError(failed: boolean, off = ""): void {
  const status = maybeEl("ssh-read-error");
  if (status === null) {
    return;
  }
  status.hidden = !failed;
  status.replaceChildren(
    ...(off !== ""
      ? [off]
      : failed
        ? [
            "Could not read the SSH hosts. ",
            smallButton("Retry", () => {
              void refreshSSH();
            }),
          ]
        : []),
  );
}

/** Read the view and paint it; a call during a read joins it and gets the read after it. False when the last read
 *  failed; the rows shown stay. The first call subscribes the section to ssh_hosts_changed and page resumes. */
export function refreshSSH(): Promise<boolean> {
  if (maybeEl("integrations-ssh-section") === null) {
    return Promise.resolve(true);
  }
  subscribe();
  wanted++;
  reading ??= readUntilCurrent();
  return reading;
}

async function readUntilCurrent(): Promise<boolean> {
  try {
    for (;;) {
      const at = wanted;
      const answer = await apiGetTypedOrError("/api/ssh", decodeSSHView);
      const next = answer.data;
      paintReadError(next === null, answer.code === "ssh_off" ? answer.error : "");
      if (next !== null) {
        view = next;
        render();
      }
      if (wanted === at) {
        return next !== null;
      }
    }
  } finally {
    // In the same step as the last answer, so a call after it starts a fresh read instead of joining this one.
    reading = null;
  }
}

// --- Rendering ---

function render(): void {
  if (view === null) {
    return;
  }
  const v = view;
  const problems = maybeEl("ssh-problems");
  if (problems !== null) {
    problems.replaceChildren(...v.problems.map((p) => el("li", {}, problemText(p))));
    problems.hidden = v.problems.length === 0;
  }
  const backups = maybeEl("ssh-backups");
  if (backups !== null) {
    backups.replaceChildren(...v.backups.map((b) => el("li", {}, backupText(b))));
    backups.hidden = v.backups.length === 0;
  }
  const keys = maybeEl("ssh-keys-list");
  if (keys !== null) {
    reconcile(keys, v.keys, {
      key: (k) => join(k.ref, k.type, k.fingerprint, k.public_key, k.status, ...k.used_by),
      mount: keyRow,
    });
  }
  // Before the rows mount, so a remounted row paints no test of the host it replaced.
  pruneTests(v);
  const hosts = maybeEl("ssh-hosts-list");
  if (hosts !== null) {
    reconcile(hosts, v.hosts, { key: hostKeyOf, mount: hostRow });
  }
  paintHostFormOptions(v);
}

/** Every shown field is in the key, so an edited host remounts with its new values. */
function hostKeyOf(h: SSHHost): string {
  return join(
    h.alias,
    h.hostname,
    h.user,
    String(h.port),
    h.key,
    h.key_status ?? "",
    h.proxy_jump,
    h.note,
    h.hand_written ? "hand" : "managed",
  );
}

/** A test belongs to the host fields it started on: one whose host changed or left is dropped, in flight or not. */
function pruneTests(v: SSHView): void {
  for (const [alias, t] of testRuns) {
    const h = v.hosts.find((x) => x.alias === alias);
    if (h === undefined || hostKeyOf(h) !== t.host) {
      testRuns.delete(alias);
      tests.delete(alias);
    }
  }
  for (const alias of tests.keys()) {
    if (!v.hosts.some((h) => h.alias === alias)) {
      tests.delete(alias);
    }
  }
}

function keyRow(k: SSHKey): HTMLElement {
  const status = el("p", { className: "ssh-row-status", role: "status" });
  const copy = smallButton("Copy public key", () => {
    void copyClipboard.dispatch(k.public_key);
  });
  return el(
    "div",
    { className: "ssh-row", "data-key-name": k.name, "data-key-ref": k.ref },
    el(
      "div",
      { className: "ssh-row-head" },
      el("strong", { className: "ssh-row-name" }, k.name),
      el("span", { className: "ssh-row-chip" }, k.type),
      ...(k.location === "legacy" ? [el("span", { className: "ssh-row-tag" }, "in ~/.ssh")] : []),
      el("code", { className: "ssh-row-fp" }, k.fingerprint),
    ),
    ...(k.status === "usable"
      ? []
      : [el("p", { className: "ssh-row-meta" }, keyStatusText(k.ref, k.status))]),
    ...(k.used_by.length > 0
      ? [el("p", { className: "ssh-row-meta" }, `Used by ${names(k.used_by)}`)]
      : []),
    el("code", { className: "ssh-row-pubkey", title: k.public_key }, k.public_key),
    el("div", { className: "ssh-row-actions" }, copy),
    status,
  );
}

function hostRow(h: SSHHost): HTMLElement {
  const line = el("div", { className: "ssh-test-line", role: "status" });
  const test = smallButton("Test connection", () => {
    void runTest(h);
  });
  test.classList.add("ssh-test-btn");
  const actions = el("div", { className: "ssh-row-actions" }, test);
  if (!h.hand_written) {
    actions.append(
      smallButton("Edit", () => {
        editHost(h);
      }),
      smallButton("Remove", () => {
        void dropHost(h);
      }),
    );
  }
  const meta: HTMLElement[] = [];
  if (h.proxy_jump !== "") {
    meta.push(el("span", { className: "ssh-row-meta" }, `via ${h.proxy_jump}`));
  }
  if (h.key !== "") {
    meta.push(el("span", { className: "ssh-row-meta" }, h.key));
  }
  const keyProblem =
    h.key_status === undefined || h.key_status === "usable"
      ? ""
      : keyStatusText(h.key, h.key_status);
  if (h.hand_written) {
    meta.push(el("span", { className: "ssh-row-tag" }, "managed in ~/.ssh/config"));
  }
  const mappingProblem =
    h.mapping === undefined || h.mapping === "verified"
      ? ""
      : `ssh may not use this entry: ${h.mapping_detail ?? "marotte could not check it"}`;
  const row = el(
    "div",
    { className: "ssh-row", "data-alias": h.alias },
    el(
      "div",
      { className: "ssh-row-head" },
      el("strong", { className: "ssh-row-name" }, h.alias),
      el("code", { className: "ssh-row-target" }, target(h)),
      ...meta,
    ),
    ...(h.note === "" ? [] : [el("p", { className: "ssh-row-note" }, h.note)]),
    ...(keyProblem === "" ? [] : [el("p", { className: "ssh-row-meta" }, keyProblem)]),
    ...(mappingProblem === "" ? [] : [el("p", { className: "ssh-row-meta" }, mappingProblem)]),
    actions,
    line,
  );
  paintTest(h.alias, row);
  return row;
}

function rowOf(alias: string): HTMLElement | null {
  const list = maybeEl("ssh-hosts-list");
  for (const child of list?.children ?? []) {
    if (child instanceof HTMLElement && child.dataset["alias"] === alias) {
      return child;
    }
  }
  return null;
}

function setTest(alias: string, state: TestState | null, run?: number): void {
  if (run !== undefined && testRuns.get(alias)?.run !== run) {
    return;
  }
  if (state === null) {
    tests.delete(alias);
  } else {
    tests.set(alias, state);
  }
  const row = rowOf(alias);
  if (row !== null) {
    paintTest(alias, row);
  }
}

function paintTest(alias: string, row: HTMLElement): void {
  const line = row.querySelector<HTMLElement>(".ssh-test-line");
  const btn = row.querySelector<HTMLButtonElement>(".ssh-test-btn");
  if (line === null) {
    return;
  }
  const state = tests.get(alias);
  if (btn !== null) {
    btn.disabled = state?.kind === "busy";
  }
  if (state === undefined) {
    line.replaceChildren();
    return;
  }
  switch (state.kind) {
    case "busy":
      line.replaceChildren(spinnerEl("spinner-sm"), " ", state.text);
      return;
    case "new":
      line.replaceChildren(...newHostLine(alias, state.scan));
      return;
    case "said":
      if (typeof state.line === "string") {
        line.replaceChildren(state.line);
      } else {
        line.replaceChildren(...state.line);
      }
      return;
  }
}

function newHostLine(alias: string, scan: SSHScan): Node[] {
  return [
    el(
      "p",
      {},
      `First connection to ${scan.host_pattern}. Check these host keys against the ones the host itself shows:`,
    ),
    el(
      "ul",
      { className: "ssh-test-keys" },
      ...scan.keys.map((k) =>
        el("li", {}, el("span", {}, k.type), " ", el("code", {}, k.fingerprint)),
      ),
    ),
    el(
      "div",
      { className: "ssh-row-actions" },
      smallButton("Trust and connect", () => {
        const run = testRuns.get(alias)?.run;
        if (run !== undefined) {
          void trust(alias, scan, run);
        }
      }),
      smallButton("Cancel", () => {
        setTest(alias, null);
      }),
    ),
  ];
}

function changedLine(pattern: string): Line {
  return [
    `The host at ${pattern} presented a different key than the one pinned in known_hosts, so marotte will not connect or replace it. If the host was reinstalled, remove the old key with `,
    el("code", {}, `ssh-keygen -R '${pattern}'`),
    " in the shell, then test again.",
  ];
}

function hostOf(alias: string): SSHHost | undefined {
  return view?.hosts.find((h) => h.alias === alias);
}

/** Paint a scan, and connect when the host is already pinned. */
async function afterScan(alias: string, scan: SSHScan, run: number): Promise<void> {
  if (scan.state === "pinned") {
    await check(alias, scan.host_pattern, run);
  } else {
    setTest(alias, scanLine(scan), run);
  }
}

/** A scan the person has not confirmed: new keys to confirm, or why marotte will not connect. */
function scanLine(scan: SSHScan): TestState {
  switch (scan.state) {
    case "new":
      return { kind: "new", scan };
    case "pinned":
      return {
        kind: "said",
        line: "These keys were pinned in the meantime; test again to connect.",
      };
    case "changed":
      return { kind: "said", line: changedLine(scan.host_pattern) };
    case "revoked":
      return {
        kind: "said",
        line: `The host at ${scan.host_pattern} presented a key that known_hosts marks as revoked, so marotte will not connect.`,
      };
    case "unreachable":
      return {
        kind: "said",
        line: withDetail(`No answer from ${scan.host_pattern}.`, scan.detail),
      };
  }
}

function failed(
  alias: string,
  err: { readonly message: string; readonly status?: number; readonly cause?: unknown },
  run?: number,
): void {
  setTest(
    alias,
    {
      kind: "said",
      line: failureLine(sshFailureOf(err), err, "Could not test the connection.").text,
    },
    run,
  );
}

async function runTest(h: SSHHost): Promise<void> {
  const run = ++nextRun;
  testRuns.set(h.alias, { run, host: hostKeyOf(h) });
  setTest(h.alias, { kind: "busy", text: "Reading the host key…" }, run);
  const o = await scanHost.dispatch({ alias: h.alias }).outcome;
  if (o.status === "success") {
    await afterScan(h.alias, o.value, run);
  } else if (o.status === "error") {
    failed(h.alias, o.error, run);
  } else {
    setTest(h.alias, null, run);
  }
}

/** Pin the confirmed keys, then connect; a refused trust only says why, and never connects. */
async function trust(alias: string, scan: SSHScan, run: number): Promise<void> {
  setTest(alias, { kind: "busy", text: "Connecting…" }, run);
  const o = await trustHost.dispatch({
    alias,
    host_pattern: scan.host_pattern,
    fingerprints: scan.keys.map((k) => k.fingerprint),
  }).outcome;
  if (o.status === "success") {
    await check(alias, o.value.host_pattern, run);
    return;
  }
  if (o.status !== "error") {
    setTest(alias, null, run);
    return;
  }
  const fresh = sshFailureOf(o.error).refusal?.scan;
  if (fresh === undefined) {
    failed(alias, o.error, run);
  } else {
    setTest(alias, scanLine(fresh), run);
  }
}

function checkLine(alias: string, pattern: string, c: SSHCheck): Line {
  switch (c.code) {
    case "ok": {
      const user = hostOf(alias)?.user ?? "";
      return user === "" ? "Connected." : `Connected as ${user}.`;
    }
    case "auth_refused":
      return withDetail(
        "The host refused the key. Add the public key to the user's authorized_keys.",
        c.detail,
      );
    case "host_key_unknown":
      return withDetail("known_hosts holds no key for this host; test again to read it.", c.detail);
    case "host_key_changed":
      return changedLine(pattern);
    case "unreachable":
      return withDetail(`No answer from ${pattern}.`, c.detail);
    case "failed":
      return withDetail("The connection failed.", c.detail);
  }
}

async function check(alias: string, pattern: string, run: number): Promise<void> {
  setTest(alias, { kind: "busy", text: "Connecting…" }, run);
  const o = await checkHost.dispatch({ alias, host_pattern: pattern }).outcome;
  if (o.status === "success") {
    setTest(alias, { kind: "said", line: checkLine(alias, pattern, o.value) }, run);
  } else if (o.status === "error") {
    failed(alias, o.error, run);
  } else {
    setTest(alias, null, run);
  }
}

async function dropHost(h: SSHHost): Promise<void> {
  const yes = await confirm({
    title: `Remove ${h.alias}?`,
    body: "Its entry leaves marotte.conf; known_hosts keeps its key.",
    confirmLabel: "Remove",
    variant: "destructive",
  });
  if (!yes) {
    return;
  }
  const o = await removeHost.dispatch({ alias: h.alias, revision: h.revision ?? "" }).outcome;
  if (o.status === "success") {
    if (editing === h.alias) {
      resetHostForm();
    }
    await refreshSSH();
  } else if (o.status === "error") {
    failed(h.alias, o.error);
    const code = sshFailureOf(o.error).refusal?.code;
    // The row on screen is stale: another writer changed it, or the removal was published anyway.
    if (code === "host_moved" || code === "remove_unverified") {
      await refreshSSH();
    }
  }
}

// --- The forms ---

function input(id: string): HTMLInputElement | null {
  return maybeEl<HTMLInputElement>(id);
}

function select(id: string): HTMLSelectElement | null {
  return maybeEl<HTMLSelectElement>(id);
}

function fieldFor(
  form: HTMLFormElement,
  field: string | null,
): HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement | undefined {
  if (field === null) {
    return undefined;
  }
  return (
    form.querySelector<HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement>(
      `[data-field="${field}"]`,
    ) ?? undefined
  );
}

function fillOptions(sel: HTMLSelectElement, options: readonly [string, string][]): void {
  const keep = sel.value;
  sel.replaceChildren(...options.map(([value, label]) => el("option", { value }, label)));
  if (options.some(([value]) => value === keep)) {
    sel.value = keep;
  }
}

function paintHostFormOptions(v: SSHView): void {
  const key = select("ssh-host-key");
  const jump = select("ssh-host-jump");
  const untouched = hostTyped() === hostOpened;
  if (key !== null) {
    fillOptions(
      key,
      v.keys.map((k): [string, string] => [k.ref, keyLabel(k)]),
    );
  }
  if (jump !== null) {
    fillOptions(jump, [
      ["", "None"],
      ...v.hosts
        // ssh reads `ProxyJump none`, in any case, as no jump at all.
        .filter((h) => h.alias !== editing && h.alias.toLowerCase() !== "none")
        .map((h): [string, string] => [h.alias, h.alias]),
    ]);
  }
  // Filling the selects moves their values; an untouched form stays untouched.
  if (untouched) {
    hostOpened = hostTyped();
  }
  const error = maybeEl("ssh-host-error");
  if (v.keys.length === 0) {
    hostForm?.setError(NO_KEY, key ?? undefined);
  } else if (error?.textContent === NO_KEY) {
    hostForm?.setError(null);
  }
  hostForm?.sync();
  for (const [form, id] of [
    [generateForm, "ssh-generate-error"],
    [importForm, "ssh-import-error"],
  ] as const) {
    if (keysUnsupported(v)) {
      form?.setError(KEYS_UNSUPPORTED);
    } else if (maybeEl(id)?.textContent === KEYS_UNSUPPORTED) {
      form?.setError(null);
    }
    form?.sync();
  }
}

function setHostMode(alias: string | null): void {
  editing = alias;
  const a = input("ssh-host-alias");
  const cancel = maybeEl<HTMLButtonElement>("ssh-host-cancel");
  if (a !== null) {
    a.readOnly = alias !== null;
  }
  if (cancel !== null) {
    cancel.hidden = alias === null;
  }
  if (hostForm !== null) {
    hostForm.button.textContent = alias === null ? "Add host" : "Save host";
  }
  if (view !== null) {
    paintHostFormOptions(view);
  }
}

const HOST_FIELDS = [
  "ssh-host-alias",
  "ssh-host-hostname",
  "ssh-host-user",
  "ssh-host-port",
  "ssh-host-key",
  "ssh-host-jump",
  "ssh-host-note",
] as const;

/** The host form's fields, joined, to compare with what it was opened with or what it sent. */
function hostTyped(): string {
  return join(...HOST_FIELDS.map((id) => (input(id) ?? select(id))?.value ?? ""));
}

function resetHostForm(): void {
  for (const id of ["ssh-host-alias", "ssh-host-hostname", "ssh-host-user", "ssh-host-note"]) {
    const f = input(id);
    if (f !== null) {
      f.value = "";
    }
  }
  const port = input("ssh-host-port");
  if (port !== null) {
    port.value = "22";
  }
  const jump = select("ssh-host-jump");
  if (jump !== null) {
    jump.value = "";
  }
  hostForm?.setError(null);
  setHostMode(null);
  hostOpened = hostTyped();
}

function editHost(h: SSHHost): void {
  setHostMode(h.alias);
  editingRevision = h.revision ?? "";
  const set = (id: string, value: string): void => {
    const f = input(id) ?? select(id);
    if (f !== null) {
      f.value = value;
    }
  };
  set("ssh-host-alias", h.alias);
  set("ssh-host-hostname", h.hostname);
  set("ssh-host-user", h.user);
  set("ssh-host-port", String(h.port));
  set("ssh-host-key", h.key);
  set("ssh-host-jump", h.proxy_jump);
  set("ssh-host-note", h.note);
  hostOpened = hostTyped();
  hostForm?.setError(null);
  hostForm?.sync();
  input("ssh-host-hostname")?.focus();
}

const VERIFICATION_REASON: Record<SSHVerificationReason, string> = {
  interference: "another config line wins",
  unreadable: "a file marotte cannot read",
  unevaluated: "ssh could not evaluate the config",
};

// verificationLine is the words under the form for a published Save ssh was not seen to use, or null when it was.
function verificationLine(v: SSHVerification): string | null {
  if (v.state === "verified") {
    return null;
  }
  const where = v.file === undefined ? "" : ` in ${v.file}`;
  const why = v.reason === undefined ? "unknown reason" : VERIFICATION_REASON[v.reason];
  return `Saved, but marotte could not confirm ssh uses it: ${why}${where}.`;
}

async function submitHost(form: HTMLFormElement): Promise<void> {
  const value = (id: string): string => (input(id) ?? select(id))?.value ?? "";
  const sent = hostTyped();
  const alias = value("ssh-host-alias");
  const o = await saveHost.dispatch({
    alias,
    hostname: value("ssh-host-hostname"),
    user: value("ssh-host-user"),
    port: Number(value("ssh-host-port")),
    key: value("ssh-host-key"),
    proxy_jump: value("ssh-host-jump"),
    note: value("ssh-host-note"),
    replace: editing !== null,
    ...(editing === null ? {} : { revision: editingRevision }),
  }).outcome;
  // A form edited or reopened meanwhile holds another draft: the answer neither clears nor marks it.
  const draft = hostTyped() === sent;
  if (o.status === "success") {
    const line = verificationLine(o.value.verification);
    if (draft) {
      resetHostForm();
      if (line !== null) {
        hostForm?.setError(line);
      }
    }
    await refreshSSH();
  } else if (o.status === "error") {
    const failure = sshFailureOf(o.error);
    const f = failureLine(failure, o.error, "Could not save the host.");
    if (failure.refusal?.code === "host_moved") {
      await refreshSSH();
    }
    const copy = smallButton("Copy line", () => {
      void copyClipboard.dispatch(INCLUDE_LINE);
    });
    const text = draft ? f.text : `${alias}: ${f.text}`;
    hostForm?.setError(
      failure.refusal?.code === "include_missing" ? [text, " ", copy] : text,
      draft ? fieldFor(form, f.field) : undefined,
    );
  }
}

async function submitKey(
  form: HTMLFormElement,
  control: AddForm | null,
  name: HTMLInputElement,
  privateKey: HTMLTextAreaElement | null,
): Promise<void> {
  const sentName = name.value;
  const sentKey = privateKey?.value;
  const o = await createKey.dispatch({
    name: sentName,
    ...(sentKey === undefined ? {} : { privateKey: sentKey }),
  }).outcome;
  if (o.status === "success") {
    // Only what was sent is cleared: text typed or pasted while the request was pending stays.
    if (name.value === sentName) {
      name.value = "";
    }
    if (privateKey !== null && privateKey.value === sentKey) {
      privateKey.value = "";
    }
    control?.setError(null);
    await refreshSSH();
  } else if (o.status === "error") {
    const fallback =
      privateKey === null ? "Could not generate the key." : "Could not import the key.";
    const f = failureLine(sshFailureOf(o.error), o.error, fallback);
    const draft = name.value === sentName && privateKey?.value === sentKey;
    control?.setError(
      draft ? f.text : `${sentName}: ${f.text}`,
      draft ? fieldFor(form, f.field) : undefined,
    );
  }
}

/** Wire the section's forms, once per page. Reads nothing: the panel's loader does. */
export function initSSHSection(): void {
  const genName = input("ssh-generate-name");
  if (genName?.form != null) {
    const form = genName.form;
    holdUnsaved("a key name to generate", () => genName.isConnected && genName.value !== "");
    generateForm = wireAddForm(form, {
      refuse: () => (keysUnsupported(view) ? KEYS_UNSUPPORTED : null),
      onSubmit: () => submitKey(form, generateForm, genName, null),
    });
  }
  const impName = input("ssh-import-name");
  const impKey = maybeEl<HTMLTextAreaElement>("ssh-import-key");
  if (impName?.form != null && impKey !== null) {
    const form = impName.form;
    holdUnsaved(
      "a key to import",
      () => impName.isConnected && (impName.value !== "" || impKey.value !== ""),
    );
    importForm = wireAddForm(form, {
      refuse: () => (keysUnsupported(view) ? KEYS_UNSUPPORTED : null),
      onSubmit: () => submitKey(form, importForm, impName, impKey),
    });
  }
  const alias = input("ssh-host-alias");
  if (alias?.form != null) {
    const form = alias.form;
    const key = select("ssh-host-key");
    hostOpened = hostTyped();
    holdUnsaved(
      "a host being added or edited",
      () => alias.isConnected && hostTyped() !== hostOpened,
    );
    hostForm = wireAddForm(form, {
      refuse: () => (view?.keys.length === 0 ? NO_KEY : null),
      ...(key === null ? {} : { refuses: key }),
      onSubmit: () => submitHost(form),
    });
    maybeEl("ssh-host-cancel")?.addEventListener("click", () => {
      resetHostForm();
    });
  }
}

// deadset:ignore DS1102 -- test seam: the module's view, read counter, subscriptions, test lines and form state
export function _resetForTest(): void {
  for (const off of unsubscribe) {
    off();
  }
  unsubscribe = [];
  view = null;
  reading = null;
  wanted = 0;
  tests.clear();
  testRuns.clear();
  nextRun = 0;
  editing = null;
  editingRevision = "";
  generateForm = null;
  importForm = null;
  hostForm = null;
  hostOpened = "";
}
