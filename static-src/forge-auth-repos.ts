import { join } from "@cplieger/keyenc";
import { ownSentence } from "./actions/server-sentence.js";
import { el } from "@cplieger/reactive";
import { gate } from "@cplieger/ui/link";
import { ICON_DOWNLOAD, ICON_EXTERNAL, ICON_GLOBE, ICON_TRASH } from "./icons.js";
import { iconEl } from "./icon-el.js";
import { sigChanged, wireSignature } from "./paint-sig.js";
import { withAsyncFeedback } from "./async-button.js";
import { confirm as confirmDialog } from "./confirm.js";
import type { LocalWork, PartialResult, Repo, RepoList } from "./wire/types.gen.js";
import { apiGetTyped } from "./api-client.js";
import { decodeLocalWork } from "./wire/decoders.gen.js";
import { cloneRepo as cloneRepoAction, deleteLocal as deleteLocalAction } from "./actions/forge.js";

/** One account's repositories as the forge store holds them: the first page, the
 *  pages loaded past it, and where the next page continues. */
export interface RepoListing {
  first: Repo[];
  /** The cursor the first page answered, which `more` continued from. */
  firstNext: string;
  /** The rows of the pages loaded past the first, in load order. */
  more: Repo[];
  /** The cursor the next page continues from, "" once the list is whole. */
  next: string;
  /** The last page read's partial, absent when it was whole. */
  partial?: PartialResult;
  /** No read of the list has succeeded. */
  unread: boolean;
  /** The last first-page read failed, so the rows are from an earlier one. */
  stale: boolean;
}

/**
 * The listing a first-page read leaves; null `page` (a failed read) keeps what was held and marks it stale. Later
 * pages stay while the first page still names their cursor, so re-reading an unchanged list keeps them.
 */
export function readFirstPage(prev: RepoListing | undefined, page: RepoList | null): RepoListing {
  if (page === null) {
    if (prev === undefined || prev.unread) {
      return { first: [], firstNext: "", more: [], next: "", unread: true, stale: false };
    }
    return { ...prev, stale: true };
  }
  const next = page.next ?? "";
  const partial = page.partial === undefined ? {} : { partial: page.partial };
  if (prev !== undefined && prev.more.length > 0 && next !== "" && next === prev.firstNext) {
    return { ...prev, first: page.repos, ...partial, unread: false, stale: false };
  }
  return {
    first: page.repos,
    firstNext: next,
    more: [],
    next,
    ...partial,
    unread: false,
    stale: false,
  };
}

/** The listing once the page `l.next` named has arrived. */
export function readNextPage(l: RepoListing, page: RepoList): RepoListing {
  const out: RepoListing = {
    first: l.first,
    firstNext: l.firstNext,
    more: [...l.more, ...page.repos],
    next: page.next ?? "",
    unread: false,
    stale: l.stale,
  };
  if (page.partial !== undefined) {
    out.partial = page.partial;
  }
  return out;
}

/** Every repository the listing holds, once each by id, in the order read. */
export function listedRepos(l: RepoListing): Repo[] {
  const seen = new Set<string>();
  return [...l.first, ...l.more].filter((r) => {
    if (seen.has(r.repo_id)) {
      return false;
    }
    seen.add(r.repo_id);
    return true;
  });
}

export interface RepoDeps {
  /** Check if a repo name is locally cloned. */
  isCloned: (name: string) => boolean;
  addCloned: (name: string) => void;
  removeCloned: (name: string) => void;
  bumpState: () => void;
  /** Start the row request `key` unless it already runs, answering it. */
  start: (key: string, fn: () => Promise<void>) => Promise<void> | undefined;
  /** The row request running under `key`, if any. */
  running: (key: string) => Promise<void> | undefined;
}

const rowNotes = new Map<string, string>();

/** A row's identity across accounts: its clone URL names the host. */
function rowKey(repo: Repo): string {
  return repo.clone_url ?? repo.url ?? repo.full_name;
}

function cloneKey(repo: Repo): string {
  return join("clone", rowKey(repo));
}

/** A local copy is a directory named for the repository, so one removal serves every row of that name. */
function removeKey(repo: Repo): string {
  return join("remove", repo.name);
}

function setRowNote(repo: Repo, text: string, deps: RepoDeps): void {
  if (text === "") {
    rowNotes.delete(rowKey(repo));
  } else {
    rowNotes.set(rowKey(repo), text);
  }
  deps.bumpState();
}

export function renderRepoRow(repo: Repo, deps: RepoDeps): HTMLElement {
  const li = el("li", { className: "forge-account-repo-row" });
  const cloned = deps.isCloned(repo.name);
  const parts = rowParts(repo, cloned);
  const built: [HTMLElement, string[]][] = [
    [renderRepoState(cloned), parts.state],
    [renderRepoIdentity(repo), parts.identity],
    [renderRepoActions(repo, cloned, deps), parts.actions],
  ];
  for (const [part, sig] of built) {
    sigChanged(part, sig);
    li.appendChild(part);
  }
  return li;
}

function rowParts(repo: Repo, cloned: boolean): Record<"state" | "identity" | "actions", string[]> {
  return {
    state: [String(cloned)],
    identity: [wireSignature(repo), rowNotes.get(rowKey(repo)) ?? ""],
    actions: [String(cloned), repo.name, repo.url ?? "", repo.clone_url ?? ""],
  };
}

/** Repaint only the parts of a row whose state moved: a rebuilt part drops focus and the page's
 *  scroll anchor, so an unrelated repaint must leave it in place. */
export function updateRepoRow(li: HTMLElement, repo: Repo, deps: RepoDeps): void {
  const cloned = deps.isCloned(repo.name);
  const parts = rowParts(repo, cloned);
  swapPart(li, ":scope > .forge-account-repo-state", parts.state, () => renderRepoState(cloned));
  swapPart(li, ":scope > .forge-account-repo-identity", parts.identity, () =>
    renderRepoIdentity(repo),
  );
  const rebuilt = swapPart(li, ":scope > .forge-account-repo-actions", parts.actions, () =>
    renderRepoActions(repo, cloned, deps),
  );
  if (!rebuilt) {
    // A request another control started (Clone all) still shows on this row's button.
    const clone = li.querySelector<HTMLButtonElement>("[data-repo-act='clone']");
    if (clone !== null) {
      adoptRow(clone, cloneKey(repo), deps);
    }
    const trash = li.querySelector<HTMLButtonElement>("[data-repo-act='remove']");
    if (trash !== null) {
      adoptRow(trash, removeKey(repo), deps);
    }
  }
}

function swapPart(
  host: HTMLElement,
  selector: string,
  parts: readonly string[],
  build: () => HTMLElement,
): boolean {
  const old = host.querySelector<HTMLElement>(selector);
  if (old === null || !sigChanged(old, parts)) {
    return false;
  }
  const fresh = build();
  sigChanged(fresh, parts);
  old.replaceWith(fresh);
  return true;
}

/** The row's name, its tags, and what it says about its last press. */
export function renderRepoIdentity(repo: Repo): HTMLElement {
  const idEl = el(
    "div",
    { className: "forge-account-repo-identity" },
    el("span", { className: "forge-account-repo-name" }, repo.full_name),
  );
  const tags: string[] = [];
  if (repo.private === true) {
    tags.push("private");
  }
  if (repo.archived === true) {
    tags.push("archived");
  }
  if (repo.fork === true) {
    tags.push("fork");
  }
  if (repo.default_branch !== undefined && repo.default_branch !== "") {
    tags.push(repo.default_branch);
  }
  if (tags.length > 0) {
    idEl.appendChild(el("span", { className: "forge-account-repo-tags" }, tags.join(" · ")));
  }
  const note = rowNotes.get(rowKey(repo)) ?? "";
  if (note !== "") {
    idEl.appendChild(el("span", { className: "forge-account-error" }, note));
  }
  return idEl;
}

function renderRepoState(cloned: boolean): HTMLElement {
  const state = el("span", { className: "forge-account-repo-state" });
  if (cloned) {
    state.appendChild(
      el("span", {
        className: "forge-repo-cloned-dot",
        role: "img",
        "aria-label": "Cloned",
        "data-tooltip": "Cloned and tracked",
      }),
    );
  } else {
    state.appendChild(iconEl(ICON_GLOBE));
    state.setAttribute("data-tooltip", "Remote, not cloned");
    state.setAttribute("role", "img");
    state.setAttribute("aria-label", "Remote, not cloned");
  }
  return state;
}

function pressRow(
  btn: HTMLButtonElement,
  key: string,
  fn: () => Promise<void>,
  deps: RepoDeps,
): void {
  // Read before the feedback disables the button, which blurs it.
  const held = document.activeElement === btn;
  const p = deps.start(key, fn);
  if (p === undefined) {
    return;
  }
  void withAsyncFeedback(btn, () => p);
  const row = btn.closest<HTMLElement>(".forge-account-repo-row");
  if (held && row !== null) {
    void p.then(
      () => {
        refocusRow(row, btn);
      },
      () => undefined,
    );
  }
}

/** A landed press rebuilds the row's actions (Clone becomes Remove), so focus goes to the
 *  control that replaced the pressed one unless the reader has since moved it. */
function refocusRow(row: HTMLElement, pressed: HTMLButtonElement): void {
  const active = document.activeElement;
  if (pressed.isConnected || !row.isConnected || (active !== null && active !== document.body)) {
    return;
  }
  row.querySelector<HTMLButtonElement>("[data-repo-act]")?.focus({ preventScroll: true });
}

/** A control built while its request runs shows that request. */
function adoptRow(btn: HTMLButtonElement, key: string, deps: RepoDeps): void {
  const p = deps.running(key);
  if (p !== undefined && btn.getAttribute("aria-busy") !== "true") {
    void withAsyncFeedback(btn, () => p);
  }
}

export function renderRepoActions(repo: Repo, cloned: boolean, deps: RepoDeps): HTMLElement {
  const actions = el("span", { className: "forge-account-repo-actions" });

  const live = gate(repo.url ?? "");
  if (live !== null) {
    const open = el(
      "a",
      {
        href: live.url.href,
        target: "_blank",
        rel: "noreferrer",
        className: "btn-small icon-only",
        "data-tooltip": "Open on forge",
        "aria-label": "Open on forge",
      },
      iconEl(ICON_EXTERNAL),
    );
    actions.appendChild(open);
  }

  if (cloned) {
    const trash = el(
      "button",
      {
        type: "button",
        className: "btn-small btn-danger icon-only",
        "data-repo-act": "remove",
        "data-tooltip": "Remove local copy",
        "aria-label": "Remove local copy",
      },
      iconEl(ICON_TRASH),
    ) as HTMLButtonElement;
    trash.addEventListener("click", () => {
      void confirmRemoval(repo, trash, deps);
    });
    adoptRow(trash, removeKey(repo), deps);
    actions.appendChild(trash);
  } else if (repo.clone_url !== undefined && repo.clone_url !== "") {
    const clone = el(
      "button",
      {
        type: "button",
        className: "btn-small icon-only",
        "data-repo-act": "clone",
        "data-tooltip": "Clone into workspace",
        "aria-label": "Clone into workspace",
      },
      iconEl(ICON_DOWNLOAD),
    ) as HTMLButtonElement;
    clone.addEventListener("click", () => {
      pressRow(clone, cloneKey(repo), () => cloneRepo(repo, deps), deps);
    });
    adoptRow(clone, cloneKey(repo), deps);
    actions.appendChild(clone);
  }

  return actions;
}

/** Rejects when it did not land, after its row says why. */
async function cloneRepo(
  repo: Repo,
  deps: RepoDeps,
  onProgress?: (line: string) => void,
): Promise<void> {
  setRowNote(repo, "", deps);
  const o = await cloneRepoAction.dispatch({
    url: repo.clone_url ?? "",
    ...(onProgress === undefined ? {} : { onProgress }),
  }).outcome;
  if (o.status === "cancelled" || o.status === "waiting") {
    throw new Error("the clone was cancelled");
  }
  const why = o.status === "error" ? ownSentence(o.error) : (o.value.error ?? "");
  if (why !== "") {
    setRowNote(repo, `Could not clone. ${why}`, deps);
    throw new Error(why);
  }
  deps.addCloned(repo.name);
  deps.bumpState();
}

/** Why a removal could not be offered: what the local copy holds was not read. */
const UNREAD_LOCAL_WORK = "Could not read what the local copy holds.";

/** What `repo`'s local copy holds that its remotes do not; null when the read failed. */
export function readLocalWork(repo: Repo): Promise<LocalWork | null> {
  return apiGetTyped(`/api/git/local-work?repo=${encodeURIComponent(repo.name)}`, decodeLocalWork);
}

/** The sentence naming what removing a local copy loses, "" when it holds nothing the remotes lack. */
export function localWorkLoss(lw: LocalWork): string {
  const parts: string[] = [];
  const count = (n: number, one: string, many: string): void => {
    if (n > 0) {
      parts.push(`${String(n)} ${n === 1 ? one : many}`);
    }
  };
  count(lw.unpushed, "commit no remote has", "commits no remote has");
  count(lw.stashes, "stash", "stashes");
  count(lw.uncommitted, "uncommitted change", "uncommitted changes");
  if (lw.ignored > 0) {
    const names = lw.ignored_names ?? [];
    const more = lw.ignored - names.length;
    const listed = names.join(", ") + (more > 0 ? ` and ${String(more)} more` : "");
    parts.push(`${String(lw.ignored)} ignored file${lw.ignored === 1 ? "" : "s"} (${listed})`);
  }
  return parts.length === 0
    ? ""
    : `Only this copy holds ${parts.join(", ")}, which deleting it loses.`;
}

async function confirmRemoval(repo: Repo, btn: HTMLButtonElement, deps: RepoDeps): Promise<void> {
  setRowNote(repo, "", deps);
  const lw = await readLocalWork(repo);
  if (lw === null) {
    setRowNote(repo, `Could not remove the local copy. ${UNREAD_LOCAL_WORK}`, deps);
    return;
  }
  const loss = localWorkLoss(lw);
  const ok = await confirmDialog({
    title: `Delete the local copy of ${repo.name}?`,
    body:
      loss === ""
        ? "It holds nothing the remote lacks. This cannot be undone."
        : `${loss} This cannot be undone.`,
    confirmLabel: "Delete",
    variant: "destructive",
  });
  if (ok) {
    pressRow(btn, removeKey(repo), () => removeLocalRepo(repo, lw.token, deps), deps);
  }
}

/** The row keeps its copy until the delete lands; a refusal rejects after the row says why. */
async function removeLocalRepo(repo: Repo, token: string, deps: RepoDeps): Promise<void> {
  setRowNote(repo, "", deps);
  const o = await deleteLocalAction.dispatch({ repoName: repo.name, token }).outcome;
  if (o.status === "cancelled" || o.status === "waiting") {
    throw new Error("the removal was cancelled");
  }
  const why = o.status === "error" ? ownSentence(o.error) : (o.value.error ?? "");
  if (why !== "") {
    setRowNote(repo, `Could not remove the local copy. ${why}`, deps);
    throw new Error(why);
  }
  deps.removeCloned(repo.name);
  deps.bumpState();
}

/**
 * Run `each` over `candidates` in turn as each row's own request, so a row press already running is awaited, not
 * doubled. Answers the full names of the ones that fell short.
 */
async function eachRow(
  candidates: readonly Repo[],
  key: (repo: Repo) => string,
  each: (repo: Repo, i: number) => Promise<void>,
  deps: RepoDeps,
): Promise<string[]> {
  const failed: string[] = [];
  for (const [i, repo] of candidates.entries()) {
    const k = key(repo);
    try {
      await (deps.start(k, () => each(repo, i)) ?? deps.running(k));
    } catch {
      failed.push(repo.full_name);
    }
  }
  return failed;
}

/** Clone every candidate, the button counting them off. Answers the list's
 *  sentence for the ones that fell short, "" when every clone landed. */
export async function cloneAllForAccount(
  candidates: Repo[],
  btn: HTMLButtonElement,
  deps: RepoDeps,
): Promise<string> {
  const failed = await eachRow(
    candidates,
    cloneKey,
    (repo, i) => {
      const position = `Cloning ${String(i + 1)}/${String(candidates.length)}`;
      btn.textContent = `${position}…`;
      // git's progress stream, throttled server-side; the percent tells a reader a large repo is downloading, not hung.
      return cloneRepo(repo, deps, (line) => {
        const pct = /(\d{1,3})%/.exec(line)?.[1];
        btn.textContent = pct === undefined ? `${position}…` : `${position} (${pct}%)…`;
      });
    },
    deps,
  );
  return batchFailure("clone", failed, candidates.length);
}

/** Delete the local copy of every candidate, each by the token of the inventory its confirm showed. Answers the
 *  list's sentence for the ones that fell short, "" when every removal landed. */
export async function deleteAllForAccount(
  candidates: readonly { repo: Repo; token: string }[],
  btn: HTMLButtonElement,
  deps: RepoDeps,
): Promise<string> {
  const tokens = new Map(candidates.map((c) => [c.repo, c.token]));
  const failed = await eachRow(
    candidates.map((c) => c.repo),
    removeKey,
    (repo, i) => {
      btn.textContent = `Deleting ${String(i + 1)}/${String(candidates.length)}…`;
      return removeLocalRepo(repo, tokens.get(repo) ?? "", deps);
    },
    deps,
  );
  return batchFailure("remove the local copy of", failed, candidates.length);
}

/**
 * The list's sentence for a batch that fell short, naming the repositories: a bare count leaves the reader diffing
 * directories to find which. Up to three names in full, the rest as a count; "" for none.
 */
export function batchFailure(verb: string, failedNames: readonly string[], total: number): string {
  if (failedNames.length === 0) {
    return "";
  }
  const shown = failedNames.slice(0, 3).join(", ");
  const more = failedNames.length - 3;
  const names = more > 0 ? `${shown} and ${String(more)} more` : shown;
  return `Could not ${verb} ${names} (${String(failedNames.length)} of ${String(total)} repos).`;
}
