import { apiGet } from "./api-client.js";
import { inDoubt, ownSentence, unanswered } from "./actions/server-sentence.js";
import { commit as commitAction, gitSaid } from "./actions/git-changes.js";
import type { ActionErrorLike, ActionOutcome } from "./actions/index.js";
import { el } from "@cplieger/reactive";
import { isHttpURL } from "./url-safety.js";
import type { GitRepoStatus } from "./git-types.js";
import { queryAll, queryEl } from "./dom.js";
import { holdUnsaved, recheckUnsaved } from "./unsaved.js";

type RepoStatus = GitRepoStatus;

/**
 * The host a server-derived commit-URL prefix points at, or "" when unusable. Doubles as the render gate and as the
 * scheme guard over a value built from a repository's origin remote, which marotte does not control.
 */
function commitLinkHost(prefix: string): string {
  if (prefix === "" || !isHttpURL(prefix)) {
    return "";
  }
  return new URL(prefix).host;
}

/** The accessible name says where the link goes, because the hash alone does not. */
function renderSha(sha: string, prefix: string, host: string): HTMLElement {
  const code = el("code", { className: "git-recent-commits-sha" }, sha);
  if (host === "") {
    return code;
  }
  const label = `Open commit ${sha} on ${host}`;
  return el(
    "a",
    {
      className: "git-recent-commits-sha-link",
      href: prefix + sha,
      target: "_blank",
      rel: "noopener noreferrer",
      "aria-label": label,
      "data-tooltip": label,
    },
    code,
  );
}

/** Why a press on a repository did not land, as its section says it. */
export interface Refusal {
  lead: string;
  detail: string;
}

/** A press's request: the refusal it met, or null once it landed. */
export type PressRun = () => Promise<Refusal | null>;

export interface PressOpts {
  /** Asked before anything is sent; a "no" leaves the control as it was. */
  confirm?: () => Promise<boolean>;
  /** Read the repository's status again once the request lands; default true. */
  refresh?: boolean;
}

/** Dependencies injected from git-changes-tab module state. */
export interface CommitDeps {
  commitMessages: Map<string, string>;
  diffAbort: AbortController | null;
  /** Wire a control that runs one request on a repository, with its busy
   *  state and its refusal said in the section (git-changes-tab owns both). */
  press: (
    btn: HTMLButtonElement,
    repo: string,
    key: string,
    run: PressRun,
    opts?: PressOpts,
  ) => HTMLButtonElement;
}

/** git's words on the failure, which may still have changed the tree, or the failure's own sentence. */
function detailOf(err: ActionErrorLike): string {
  const said = gitSaid(err);
  return said === undefined ? ownSentence(err) : inDoubt(err, said);
}

/** The refusal an action's outcome leaves, null when it landed: what the press
 *  could not do, in git's words. */
export function refusalOf(o: ActionOutcome<unknown>, could: string): Refusal | null {
  if (o.status === "success") {
    return null;
  }
  return {
    lead: `Could not ${could}.`,
    detail: o.status === "error" ? detailOf(o.error) : unanswered(o, "It was cancelled."),
  };
}

function commitLabel(stagedCount: number): string {
  return `Commit ${String(stagedCount)} file${stagedCount === 1 ? "" : "s"}`;
}

/**
 * Brings `repo`'s commit button's count to a newer status while its box keeps focus, which defers the repaint. The
 * snapshot the press claims stays the one the list above it was rendered from, so a press before the repaint is
 * refused when the tree moved, and the page reads it again.
 */
export function updateCommitArea(repo: string, stagedCount: number): void {
  const btn = liveBox(repo)
    ?.closest(".git-commit-area")
    ?.querySelector<HTMLButtonElement>(".git-commit-btn");
  if (btn === null || btn === undefined) {
    return;
  }
  btn.textContent = commitLabel(stagedCount);
}

/** The box on screen for `repo`: a repaint during a press replaces the one the press was built with. */
function liveBox(repo: string): HTMLTextAreaElement | null {
  return queryEl<HTMLTextAreaElement>(`.git-commit-input[data-repo="${CSS.escape(repo)}"]`);
}

/** Render the recent-commits collapsible section for a repo. */
export function renderRecentCommits(r: RepoStatus, deps: CommitDeps): HTMLElement {
  const body = el("div", { className: "git-recent-commits-body" }, "Loading…");
  const wrap = el(
    "details",
    { className: "git-recent-commits" },
    el("summary", { className: "git-recent-commits-summary" }, "Recent commits"),
    body,
  ) as HTMLDetailsElement;

  let loaded = false;
  wrap.addEventListener("toggle", () => {
    if (!wrap.open || loaded) {
      return;
    }
    loaded = true;
    void apiGet<{
      entries?: string[];
      remote?: string;
      behind?: number;
      commit_url_prefix?: string;
    }>(`/api/git/log?repo=${encodeURIComponent(r.repo)}`, deps.diffAbort?.signal).then((data) => {
      if (deps.diffAbort?.signal.aborted) {
        return;
      }
      if (data === null) {
        body.textContent = "Failed to load.";
        return;
      }
      const entries = data.entries ?? [];
      if (entries.length === 0) {
        body.textContent = "No commits.";
        return;
      }
      body.replaceChildren();
      const prefix = data.commit_url_prefix ?? "";
      const host = commitLinkHost(prefix);
      const list = el("ul", { className: "git-recent-commits-list" });
      for (const line of entries.slice(0, 20)) {
        const li = el("li", { className: "git-recent-commits-row" });
        // Line shape: "<sha> <subject>".
        const sp = line.indexOf(" ");
        if (sp > 0) {
          li.appendChild(renderSha(line.slice(0, sp), prefix, host));
          li.appendChild(
            el("span", { className: "git-recent-commits-subject" }, line.slice(sp + 1)),
          );
        } else {
          li.textContent = line;
        }
        list.appendChild(li);
      }
      body.appendChild(list);
    });
  });

  return wrap;
}

let releaseMessages: (() => void) | null = null;

/** A typed message in a box on the page, or carried for a repository whose box is not painted. */
function messageTyped(messages: ReadonlyMap<string, string>): boolean {
  const boxes = queryAll<HTMLTextAreaElement>(".git-commit-input[data-repo]");
  const painted = new Set(boxes.map((b) => b.dataset["repo"]));
  return (
    boxes.some((b) => b.value.trim() !== "") ||
    [...messages].some(([repo, m]) => !painted.has(repo) && m.trim() !== "")
  );
}

/**
 * Render the commit message box and the Commit button. `stagedCount` is the staged file count, which the button
 * names so the one control that writes history says what it will write.
 */
export function renderCommitArea(
  r: RepoStatus,
  deps: CommitDeps,
  stagedCount: number,
): HTMLElement {
  const wrap = el("div", { className: "git-commit-area" });
  releaseMessages?.();
  releaseMessages = holdUnsaved("a commit message", () => messageTyped(deps.commitMessages));

  const ta = el("textarea", {
    className: "git-commit-input",
    placeholder: "Commit message…",
    rows: 2,
    "data-repo": r.repo,
  }) as HTMLTextAreaElement;
  const saved = deps.commitMessages.get(r.repo);
  if (saved) {
    ta.value = saved;
  }
  wrap.appendChild(ta);

  const row = el("div", { className: "git-commit-row" });

  const commit = el(
    "button",
    { type: "button", className: "btn-small btn-primary git-commit-btn" },
    commitLabel(stagedCount),
  ) as HTMLButtonElement;
  // The snapshot of the status this area was rendered from, which the press claims (updateCommitArea leaves it).
  commit.dataset["snapshot"] = r.snapshot ?? "";
  row.appendChild(
    deps.press(commit, r.repo, "commit", async () => {
      const box = liveBox(r.repo) ?? ta;
      const message = box.value.trim();
      if (message === "") {
        return { lead: "Could not commit.", detail: "Write a commit message first." };
      }
      // A refused commit (a hook, an identity) keeps the typed message; only a landed commit clears it.
      // The snapshot of the status this box was rendered from: the server refuses a tree that moved since.
      const o = await commitAction.dispatch({
        repo: r.repo,
        message,
        snapshot: commit.dataset["snapshot"] ?? "",
      }).outcome;
      const refused = refusalOf(o, "commit");
      if (refused !== null) {
        return refused;
      }
      // Re-read: a repaint during the request replaced the box, and carries the typed message into the new one.
      (liveBox(r.repo) ?? box).value = "";
      deps.commitMessages.delete(r.repo);
      recheckUnsaved();
      return null;
    }),
  );

  wrap.appendChild(row);
  return wrap;
}
