// The composer's security profile pill: names the profile picked for the active chat and switches it for that chat
// alone. The run tab's composer carries no pills, so a run never offers it.

import { el, effect, signal, untracked } from "@cplieger/reactive";
import { byId } from "./dom.js";
import { apiGetTyped } from "./api-client.js";
import { onSSE } from "./bus.js";
import { iconEl } from "./icon-el.js";
import { makeExpandable, collapseAll } from "./pill-expand.js";
import { rovingFocus, type RovingFocusController } from "./legacy-ui/roving-focus.js";
import { activeSession, getActive, watchBusy } from "./store.js";
import { createSession } from "./chat.js";
import { setChatProfile } from "./actions/chat.js";
import { confirm } from "./confirm.js";
import { jobName, runningJobs } from "./job-state.js";
import { forgetSig, sigChanged, wireSignature } from "./paint-sig.js";
import {
  CUSTOM_PROFILE,
  LOOSEST_PROFILE_HINT,
  confirmLoosest,
  profileDescription,
  profileIcon,
  profileLabel,
  savedRulesStillApply,
} from "./security-profiles.js";
import { decodeSecurityProfileView } from "./wire/decoders.gen.js";
import type { SecurityProfileView } from "./wire/types.gen.js";
import type { Session } from "./types.js";

/** What a per-chat control says while its chat's turn runs: the change waits for the turn to end. */
export const BUSY_NOTE = "Applies after this turn";
const JOBS_NOTE = "It stops background jobs this turn starts";
const SAVED_RULES_NOTE = "Your saved rules still apply";

const view = signal<SecurityProfileView | null>(null);
let reading: AbortController | null = null;
let nav: RovingFocusController | null = null;
/** Each chat's last pick until the server answered it. The chat still shows an earlier one while it waits. */
const lastPick = new Map<string, { id: string; sent: Promise<unknown> }>();

/** permissions_changed arrives once per live session, so a newer read aborts the one in flight. A failed read keeps
 *  the last answer, and the next card open asks again. */
async function readView(): Promise<void> {
  reading?.abort();
  const ctrl = new AbortController();
  reading = ctrl;
  const answer = await apiGetTyped(
    "/api/permissions/profile",
    decodeSecurityProfileView,
    ctrl.signal,
  );
  if (reading !== ctrl) {
    return;
  }
  reading = null;
  if (answer !== null) {
    view.value = answer;
  }
}

/** What the pill names for s. A chat with no profile yet is pinned to the Settings profile at its first session. */
function profileOf(s: Session | undefined, v: SecurityProfileView | null): string {
  const own = s?.security_profile ?? "";
  return own !== "" ? own : (v?.default ?? "");
}

/** What s is on once its picks are answered. */
function pickedOf(s: Session | undefined, v: SecurityProfileView | null): string {
  return lastPick.get(s?.id ?? "")?.id ?? profileOf(s, v);
}

/** Why s's picked profile is not in force yet, "" once it is. */
function waitText(s: Session | undefined): string {
  const running = s?.running_profile ?? "";
  return running === "" || running === s?.security_profile
    ? ""
    : `Not in force yet, this chat last ran on ${profileLabel(running)}`;
}

/** What a control says a profile waits for: the picked one, else one picked now. Tracked. */
function waitNote(s: Session | undefined): string {
  const wait = waitText(s);
  return wait === "" && s !== undefined && watchBusy(s.id) ? BUSY_NOTE : wait;
}

/** The profiles s is offered: Custom only where Settings starts new chats on it, or s is on it or still runs it. */
function listedProfiles(v: SecurityProfileView | null, s: Session | undefined): string[] {
  const custom = [v?.default, profileOf(s, v), s?.running_profile].includes(CUSTOM_PROFILE);
  return (v?.profiles ?? []).map((p) => p.id).filter((id) => id !== CUSTOM_PROFILE || custom);
}

/** The pill's choices as a native select, for the Chat options card when the row has no room for the pill. */
export function profileSelect(id: string): HTMLSelectElement {
  const select = el("select", { id, className: "chat-opt-select" }) as HTMLSelectElement;
  let listed = "";
  const current = (): string => pickedOf(activeSession.peek(), view.peek());
  effect(() => {
    const s = activeSession.value;
    const v = view.value;
    const ids = listedProfiles(v, s);
    if (wireSignature(ids) !== listed) {
      listed = wireSignature(ids);
      select.replaceChildren(...ids.map((p) => el("option", { value: p }, profileLabel(p))));
    }
    select.value = pickedOf(s, v);
    select.classList.toggle("pending", waitText(s) !== "");
  });
  select.addEventListener("change", () => {
    // A declined Unrestricted, or a pick with nowhere to go, leaves the chat as it was.
    void choose(select.value).then(() => {
      select.value = current();
    });
  });
  return select;
}

/** What the profile select's row says under it: what a pick waits for. Tracked. */
export function profileNote(): string {
  return waitNote(activeSession.value);
}

/** Wire the composer's profile pill. Call once at startup. */
export function initProfilePill(): void {
  let open = false;
  makeExpandable(byId("profile-pill"), byId("profile-list"), {
    haspopup: "listbox",
    onExpand: () => {
      open = true;
      forgetSig(byId("profile-list"));
      renderCard();
      void readView();
    },
    onCollapse: () => {
      open = false;
    },
  });
  nav = rovingFocus(byId("profile-list"), ".pill-role-item");
  onSSE("permissions_changed", () => {
    void readView();
  });
  effect(() => {
    const s = activeSession.value;
    paintPill(profileOf(s, view.value), waitText(s));
  });
  // An open card follows the chat's turn and the server's answer.
  effect(() => {
    const s = activeSession.value;
    // eslint-disable-next-line @typescript-eslint/no-unused-expressions
    view.value;
    if (s !== undefined) {
      watchBusy(s.id);
    }
    if (open) {
      untracked(renderCard);
    }
  });
  void readView();
}

function paintPill(id: string, wait: string): void {
  const pill = byId<HTMLButtonElement>("profile-pill");
  pill.classList.toggle("hidden", id === "");
  pill.classList.toggle("pending", wait !== "");
  const icon = byId("profile-pill-icon");
  if (icon.dataset["profileId"] !== id) {
    icon.dataset["profileId"] = id;
    icon.replaceChildren(shieldOf(id));
  }
  const label = profileLabel(id);
  byId("profile-pill-label").textContent = label;
  // The tooltip repeats the accessible name because a phone's pill is icon-only.
  const name =
    wait === ""
      ? `Security profile, currently ${label}`
      : `Security profile, ${label}, ${wait.charAt(0).toLowerCase()}${wait.slice(1)}`;
  pill.setAttribute("aria-label", name);
  pill.setAttribute("data-tooltip", name);
}

/** Reads untracked: the effect above owns what repaints an open card. */
function renderCard(): void {
  const s = activeSession.value;
  const v = view.value;
  const busy = s !== undefined && watchBusy(s.id);
  const list = byId("profile-list");
  list.setAttribute("role", "listbox");
  list.setAttribute("aria-label", "Security profile");
  const current = profileOf(s, v);
  const wait = waitNote(s);
  const saved = savedRulesStillApply(current, v?.saved_grants ?? false);
  const profiles = listedProfiles(v, s);
  // A repaint that changes nothing must not rebuild an open card: the rebuild takes focus off the row the user is on.
  if (!sigChanged(list, [current, wait, String(busy), String(saved), wireSignature(profiles)])) {
    return;
  }
  const focused =
    document.activeElement instanceof HTMLElement && list.contains(document.activeElement)
      ? document.activeElement.dataset["profileId"]
      : undefined;
  const items: HTMLElement[] = [];
  if (wait !== "") {
    items.push(el("span", { className: "pill-role-hint" }, wait));
  }
  if (busy) {
    items.push(el("span", { className: "pill-role-hint" }, JOBS_NOTE));
  }
  if (saved) {
    items.push(el("span", { className: "pill-role-hint" }, SAVED_RULES_NOTE));
  }
  for (const id of profiles) {
    items.push(profileOption(id, current));
  }
  list.replaceChildren(...items);
  nav?.refresh();
  if (focused !== undefined) {
    list.querySelector<HTMLElement>(`[data-profile-id="${CSS.escape(focused)}"]`)?.focus();
  }
}

function profileOption(id: string, current: string): HTMLButtonElement {
  const isCurrent = id === current;
  const opt = el(
    "button",
    {
      type: "button",
      className: isCurrent ? "pill-role-item active" : "pill-role-item",
      role: "option",
      "aria-selected": isCurrent ? "true" : "false",
      "data-tooltip": profileDescription(id),
      "data-profile-id": id,
    },
    el("span", { className: "pill-role-item-icon" }, shieldOf(id)),
    el("span", { className: "pill-role-name" }, profileLabel(id)),
  ) as HTMLButtonElement;
  opt.addEventListener("click", (e: MouseEvent) => {
    e.stopPropagation();
    collapseAll();
    if (id !== pickedOf(getActive(), view.peek())) {
      void choose(id);
    }
  });
  return opt;
}

/** The label beside it names the profile, so the shield is hidden from assistive tech. */
function shieldOf(id: string): Element {
  const icon = iconEl(profileIcon(id));
  icon.setAttribute("aria-hidden", "true");
  return icon;
}

/** A profile applies to a chat's session from its start, and kiro-cli ends the background jobs of a session it closes. */
async function confirmJobsEnd(chatID: string): Promise<boolean> {
  const jobs = (runningJobs.peek().get(chatID) ?? []).map(jobName);
  return (
    jobs.length === 0 ||
    (await confirm({
      title: "Change the security profile?",
      body: `This chat's session starts again with the new profile. That stops the background ${jobs.length === 1 ? "job" : "jobs"} ${new Intl.ListFormat("en").format(jobs)}.`,
      confirmLabel: "Change and stop",
      variant: "destructive",
    }))
  );
}

async function choose(id: string): Promise<void> {
  if (id === LOOSEST_PROFILE_HINT && !(await confirmLoosest())) {
    return;
  }
  const active = getActive();
  // No chat on screen: the id is the server's, so the chat is created before the pick can name it.
  const chatID = active !== undefined ? active.id : await createSession();
  if (chatID === "") {
    return;
  }
  if (!(await confirmJobsEnd(chatID))) {
    return;
  }
  const sent = setChatProfile.dispatch({ chatID, profile: id }).outcome;
  lastPick.set(chatID, { id, sent });
  await sent;
  if (lastPick.get(chatID)?.sent === sent) {
    lastPick.delete(chatID);
  }
}
