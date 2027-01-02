// Shared modal system on legacy-ui/modal's createModal (native <dialog>).
// Each `[data-modal]` content element is pre-authored in index.html; createModal
// wraps it in a <dialog> and owns focus, Escape, backdrop dismiss and scroll-lock.

import { createDialog, type DialogController, type DialogOptions } from "./legacy-ui/dialog.js";
import { createModal, type ModalController } from "./legacy-ui/modal.js";
import { el } from "@cplieger/reactive";
import { pollUntil, registerCleanup } from "./actions/index.js";
import { $, byId, park, queryAll, unpark } from "./dom.js";
import { apiGetTyped, apiPostTypedOrError, apiWriteOrError } from "./api-client.js";
import {
  decodeLoginOptions,
  decodeLoginResponse,
  decodeWhoamiResponse,
} from "./wire/decoders.gen.js";
import type {
  APIKeyRequest,
  LoginChoice,
  LoginChoiceRequest,
  LoginOptions,
  LoginResponse,
  WhoamiResponse,
} from "./wire/types.gen.js";
import { gate } from "./url-safety.js";
import { holdUnsaved } from "./unsaved.js";

const controllers = new Map<HTMLElement, ModalController>();
/** Open order; closeTopModal closes the last. */
const openStack: HTMLElement[] = [];
const closeCallbacks = new Map<HTMLElement, Set<() => void>>();

/** Run `fn` after `modal` finishes closing via ANY path (button, backdrop,
 *  Escape, programmatic). Safe to call before the modal is initialised. */
export function onModalClose(modal: HTMLDivElement, fn: () => void): void {
  let set = closeCallbacks.get(modal);
  if (set === undefined) {
    set = new Set();
    closeCallbacks.set(modal, set);
  }
  set.add(fn);
}

function handleModalClosed(content: HTMLElement): void {
  const i = openStack.lastIndexOf(content);
  if (i !== -1) {
    openStack.splice(i, 1);
  }
  const cbs = closeCallbacks.get(content);
  if (cbs !== undefined) {
    for (const fn of cbs) {
      fn();
    }
  }
}

/** Idempotent, so an openModal racing ahead of initAllModals still works. */
function ensureModal(content: HTMLElement): ModalController {
  const existing = controllers.get(content);
  if (existing !== undefined) {
    return existing;
  }
  const ctrl = createModal(content, {
    onClose: () => {
      handleModalClosed(content);
      park(ctrl.el);
    },
  });
  // Authored `.hidden` so it cannot flash in <body> before createModal wraps it;
  // the <dialog> owns visibility from here.
  content.classList.remove("hidden");
  controllers.set(content, ctrl);
  wireCloseButtons(content, ctrl);
  park(ctrl.el);
  return ctrl;
}

function wireCloseButtons(content: HTMLElement, ctrl: ModalController): void {
  for (const btn of content.querySelectorAll('.modal-header-row .icon-btn[aria-label="Close"]')) {
    btn.addEventListener("click", () => {
      ctrl.close();
    });
  }
}

/** Auto-wire every `[data-modal]` element and park every `dialog[data-parked]` (createParkedDialog). Optional:
 *  openModal initialises lazily. */
export function initAllModals(): void {
  for (const content of queryAll<HTMLElement>("[data-modal]")) {
    ensureModal(content);
  }
  for (const dlg of queryAll<HTMLDialogElement>("dialog[data-parked]")) {
    if (!dlg.open) {
      park(dlg);
    }
  }
}

/** `createDialog` for a page-authored <dialog> kept parked while closed (dom.ts `park`). Its `open` puts the dialog
 *  back first, since `showModal` refuses one outside the page. */
export function createParkedDialog(dlg: HTMLDialogElement, opts: DialogOptions): DialogController {
  const ctl = createDialog(dlg, {
    ...opts,
    onClose: () => {
      opts.onClose?.();
      park(dlg);
    },
  });
  return {
    el: ctl.el,
    open: () => {
      unpark(dlg, () => {
        ctl.open();
      });
    },
    close: () => {
      ctl.close();
    },
    dispose: () => {
      ctl.dispose();
    },
  };
}

const EXPAND_HINT =
  '<svg class="output-expand-hint" width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M15 3h6v6M9 21H3v-6M21 3l-7 7M3 21l7-7"/></svg>';

// Parsed once; each append imports a copy instead of re-running DOMParser.
// eslint-disable-next-line @typescript-eslint/no-non-null-assertion
const EXPAND_HINT_NODE = new DOMParser().parseFromString(EXPAND_HINT, "text/html").body.firstChild!;

/** Manages a rolling output bar that shows the last 4 lines and expands to a modal on click. */
export class RollingOutput {
  private full = "";
  private readonly bar: HTMLDivElement;
  private readonly modalId: string;

  constructor(barEl: HTMLDivElement, modalId: string) {
    this.bar = barEl;
    this.modalId = modalId;
    barEl.addEventListener("click", () => {
      this.openModal();
    });
  }

  clear(): void {
    this.full = "";
    this.bar.classList.add("hidden");
  }

  /** Keeps the last 4 SOURCE lines in a `.rolling-output-text` child: the child
   *  carries the line clamp because a clip and a padded box cannot be one element.
   *  The expand hint stays a direct child, positioned against the bar. */
  append(text: string): void {
    this.full += (this.full !== "" ? "\n" : "") + text;
    const lines = this.full.split("\n").filter((l) => l.trim() !== "");
    const view = el("div", { className: "rolling-output-text" }, lines.slice(-4).join("\n"));
    this.bar.replaceChildren(view, document.importNode(EXPAND_HINT_NODE, true));
    this.bar.classList.remove("hidden");
  }

  private openModal(): void {
    const modal = byId<HTMLDivElement>(this.modalId);
    const body = modal.querySelector(".subagent-modal-body, pre")!; // eslint-disable-line @typescript-eslint/no-non-null-assertion
    // eslint-disable-next-line @typescript-eslint/no-unnecessary-condition -- defensive check
    if (body !== null) {
      body.textContent = this.full;
      body.scrollTop = body.scrollHeight;
    }
    openModal(modal);
  }
}

/** Open a modal by its content element. */
export function openModal(modal: HTMLDivElement): void {
  const ctrl = ensureModal(modal);
  if (!openStack.includes(modal)) {
    openStack.push(modal);
  }
  unpark(ctrl.el, () => {
    ctrl.open();
  });
}

/** Close a modal by its content element. No-op if it was never opened. */
export function closeModal(modal: HTMLDivElement): void {
  controllers.get(modal)?.close();
}

/** Close the topmost open modal; true if one closed. Idempotent, so it coexists
 *  with the platform's own Escape handling. */
export function closeTopModal(): boolean {
  for (let i = openStack.length - 1; i >= 0; i--) {
    const content = openStack[i]!; // eslint-disable-line @typescript-eslint/no-non-null-assertion
    const ctrl = controllers.get(content);
    if (ctrl?.isOpen === true) {
      ctrl.close();
      return true;
    }
  }
  return false;
}

/** What one /api/whoami answer means for the sign-in attempt POST /api/login numbered. A switch keeps the old
 *  account signed in until the new one commits, so only the attempt's own state ends the wait; `choose` pauses it
 *  until the user picks one of the attempt's options. */
type LoginPollVerdict =
  | { readonly kind: "waiting" }
  | { readonly kind: "choose"; readonly choices: readonly LoginChoice[] }
  | { readonly kind: "signed_in" }
  | { readonly kind: "ended"; readonly text: string };

const WAITING: LoginPollVerdict = { kind: "waiting" };

const TEXT_SIGN_IN_FAILED = "The sign-in did not complete. Try again.";
const TEXT_SIGN_IN_CANCELLED = "The sign-in was cancelled. Try again.";
const TEXT_SIGN_IN_SUPERSEDED =
  "Another sign-in started, so this one stopped. Check the account menu.";
const TEXT_SIGN_IN_LOST = "marotte restarted before the sign-in finished. Try again.";
const TEXT_SIGNED_OUT_AFTER =
  "The sign-in finished, then the account was signed out. Sign in again.";
const TEXT_SIGN_IN_TIMED_OUT = "The sign-in did not finish in time. Try again.";
const TEXT_SIGN_IN_UNREACHABLE = "marotte could not be reached. Try again.";
const TEXT_SIGN_IN_NOT_STARTED = "The sign-in could not start. Try again.";
const TEXT_CHOOSE_PROFILE = "This account has several Kiro profiles. Choose the one to use.";
const TEXT_CHOICE_SENDING = "Signing in…";
const TEXT_CHOICE_FAILED = "marotte could not take that choice. Try again.";

function ended(text: string): LoginPollVerdict {
  return { kind: "ended", text };
}

export function loginPollVerdict(wd: WhoamiResponse, attempt: number): LoginPollVerdict {
  const seen = wd.loginAttempt ?? 0;
  if (seen > attempt) {
    return ended(TEXT_SIGN_IN_SUPERSEDED);
  }
  // The vault numbers attempts from 1 at each start, so an older number means this attempt died with the process.
  if (seen < attempt) {
    return ended(TEXT_SIGN_IN_LOST);
  }
  switch (wd.loginState) {
    case "signed_in":
      return wd.state === "signed_in" ? { kind: "signed_in" } : ended(TEXT_SIGNED_OUT_AFTER);
    case "failed":
      return ended(wd.loginError ?? TEXT_SIGN_IN_FAILED);
    case "cancelled":
      return ended(TEXT_SIGN_IN_CANCELLED);
    case "pending":
      return wd.loginChoices !== undefined && wd.loginChoices.length > 0
        ? { kind: "choose", choices: wd.loginChoices }
        : WAITING;
    default:
      return WAITING;
  }
}

/** Past the vault's 16-minute poll bound plus its 10-minute wait for a choice, so the server's own ending, with its
 *  reason, is what the reader sees. */
const LOGIN_POLL_DEADLINE_MS = 27 * 60_000;
const LOGIN_POLL_INTERVAL_MS = 3000;

/** The open modal's one sign-in, from its POST to its last poll: a close or a new start aborts it, so an answer that
 *  lands after paints nothing, polls nothing and signs nobody in. */
let loginAbort: AbortController | null = null;
let loginUnregister: (() => void) | null = null;

function loginButtons(): HTMLButtonElement[] {
  return [...queryAll<HTMLButtonElement>("#login-modal .modal-btn")];
}

/** The doors stay closed while an attempt is out: the server refuses a second one until the first ends. */
function setLoginButtonsDisabled(disabled: boolean): void {
  for (const b of loginButtons()) {
    b.disabled = disabled;
  }
}

function abortLogin(): void {
  loginAbort?.abort();
  loginAbort = null;
  loginUnregister?.();
  loginUnregister = null;
  setLoginButtonsDisabled(false);
}

function startLogin(): AbortSignal {
  abortLogin();
  const ctrl = new AbortController();
  loginAbort = ctrl;
  loginUnregister = registerCleanup(() => {
    ctrl.abort();
  });
  return ctrl.signal;
}

export function showLoginModal(): void {
  openModal($.loginModal);
  void apiGetTyped<LoginOptions>("/api/login/options", decodeLoginOptions).then((opts) => {
    if (opts !== null) {
      applyLoginOptions(opts);
    }
  });
}

/** Open the dialog at the box for an API key. */
export function showKeyForm(): void {
  showLoginModal();
  byId("modal-sso-form").classList.add("hidden");
  byId("modal-key-form").classList.remove("hidden");
  byId("modal-api-key").focus();
}

/** What the administrator's options wrote into the sign-in fields; anything else there was typed. */
const loginPrefill = { provider: "", region: "" };

/** Offer only the sign-in doors the administrator permits and pre-fill the start
 *  URL. An unreadable answer offers both, as kiro-cli does for a missing file. */
export function applyLoginOptions(opts: LoginOptions): void {
  byId<HTMLButtonElement>("modal-login-free").classList.toggle("hidden", !opts.builder_id);
  byId<HTMLButtonElement>("modal-login-sso").classList.toggle("hidden", !opts.idc);
  const provider = byId<HTMLInputElement>("modal-provider");
  const region = byId<HTMLInputElement>("modal-region");
  if (provider.value === "" && opts.idc_start_url !== undefined) {
    provider.value = opts.idc_start_url;
    loginPrefill.provider = provider.value;
  }
  if (region.value === "" && opts.idc_region !== undefined) {
    region.value = opts.idc_region;
    loginPrefill.region = region.value;
  }
  if (opts.idc && !opts.builder_id) {
    byId<HTMLDivElement>("modal-sso-form").classList.remove("hidden");
  }
}

export function hideLoginModal(): void {
  closeModal($.loginModal);
}

export function initLoginModal(onLoggedIn: () => void): void {
  // Every login-modal close path must stop the poll; with no Close button, all
  // dismissals funnel through the controller's onClose.
  onModalClose($.loginModal, abortLogin);

  const freeBtn = byId<HTMLButtonElement>("modal-login-free");
  const ssoBtn = byId<HTMLButtonElement>("modal-login-sso");
  const ssoForm = byId<HTMLDivElement>("modal-sso-form");
  const ssoSubmit = byId<HTMLButtonElement>("modal-sso-submit");
  const providerInput = byId<HTMLInputElement>("modal-provider");
  const regionInput = byId<HTMLInputElement>("modal-region");
  const keyForm = byId<HTMLFormElement>("modal-key-form");
  const keyInput = byId<HTMLInputElement>("modal-api-key");
  const status = byId<HTMLDivElement>("modal-status");
  const modal = $.loginModal;
  holdUnsaved(
    "a sign-in start URL",
    () =>
      modal.isConnected &&
      (providerInput.value !== loginPrefill.provider || regionInput.value !== loginPrefill.region),
  );

  holdUnsaved("an API key", () => modal.isConnected && keyInput.value !== "");

  freeBtn.addEventListener("click", () => {
    ssoForm.classList.add("hidden");
    keyForm.classList.add("hidden");
    status.textContent = "Connecting…";
    doLogin({}, status, onLoggedIn);
  });
  ssoBtn.addEventListener("click", () => {
    keyForm.classList.add("hidden");
    ssoForm.classList.toggle("hidden");
    status.textContent = "";
  });

  onModalClose(modal, () => {
    keyInput.value = "";
  });
  byId<HTMLButtonElement>("modal-login-key").addEventListener("click", () => {
    ssoForm.classList.add("hidden");
    keyForm.classList.toggle("hidden");
    status.textContent = "";
    keyInput.focus();
  });
  const sendKey = (): void => {
    const body: APIKeyRequest = { key: keyInput.value.trim() };
    if (body.key === "") {
      status.textContent = "Enter the API key";
      return;
    }
    const signal = startLogin();
    setLoginButtonsDisabled(true);
    void apiWriteOrError("PUT", "/api/login/key", body, signal).then((r) => {
      if (signal.aborted) {
        return;
      }
      abortLogin();
      if (!r.ok) {
        status.textContent = loginStartError(r.status, r.error);
        return;
      }
      keyInput.value = "";
      status.textContent = "";
      onLoggedIn();
    });
  };
  keyForm.addEventListener("submit", (e) => {
    e.preventDefault();
    sendKey();
  });

  const submit = (): void => {
    const provider = providerInput.value.trim();
    if (provider === "") {
      status.textContent = "Start URL is required";
      return;
    }
    status.textContent = "Connecting…";
    doLogin({ provider, region: regionInput.value.trim() || undefined }, status, onLoggedIn);
  };

  ssoSubmit.addEventListener("click", submit);

  // No <form> wraps these, so Enter is wired by hand.
  const onEnter = (e: KeyboardEvent): void => {
    if (e.key === "Enter") {
      e.preventDefault();
      submit();
    }
  };
  providerInput.addEventListener("keydown", onEnter);
  regionInput.addEventListener("keydown", onEnter);
}

function doLogin(
  body: Record<string, string | undefined>,
  status: HTMLDivElement,
  onLoggedIn: () => void,
): void {
  const signal = startLogin();
  setLoginButtonsDisabled(true);
  void apiPostTypedOrError("/api/login", body, decodeLoginResponse, signal).then((r) => {
    if (signal.aborted) {
      return;
    }
    if (!r.ok || r.data === null) {
      status.textContent = loginStartError(r.status, r.error);
      abortLogin();
      return;
    }
    showDeviceCode(status, r.data);
    void pollLoginAttempt(r.data.attempt, status, onLoggedIn, signal);
  });
}

function loginStartError(httpStatus: number, error: string): string {
  if (error !== "") {
    return error;
  }
  return httpStatus === 0 ? TEXT_SIGN_IN_UNREACHABLE : TEXT_SIGN_IN_NOT_STARTED;
}

function showDeviceCode(status: HTMLDivElement, d: LoginResponse): void {
  status.replaceChildren(`Code: ${d.code}`, el("br"));
  const live = gate(d.url);
  if (live !== null) {
    const link = el(
      "a",
      { href: live.href, target: "_blank", rel: "noopener" },
      "Open the sign-in page",
    );
    link.style.color = "var(--c-accent)";
    status.append(link);
  } else {
    const span = el("span", null, d.url);
    span.style.color = "var(--c-text-tertiary)";
    status.append(span);
  }
  status.append(el("br"));
  const hint = el("span", null, "Approve the sign-in in the browser, then come back.");
  hint.style.color = "var(--c-text-tertiary)";
  status.append(hint);
}

/** Polls whoami until `attempt` signs in or ends, the sign-in is aborted, or `deadline`; a choice the attempt waits
 *  on is shown, and polling resumes once it is taken. */
async function pollLoginAttempt(
  attempt: number,
  status: HTMLDivElement,
  onLoggedIn: () => void,
  signal: AbortSignal,
  deadline = Date.now() + LOGIN_POLL_DEADLINE_MS,
): Promise<void> {
  const outcome = await pollUntil((s) => apiGetTyped("/api/whoami", decodeWhoamiResponse, s), {
    intervalMs: LOGIN_POLL_INTERVAL_MS,
    until: (wd) => loginPollVerdict(wd, attempt).kind !== "waiting",
    timeoutMs: Math.max(0, deadline - Date.now()),
    signal,
  });
  if (signal.aborted) {
    return;
  }
  const follow = (verdict: LoginPollVerdict): void => {
    switch (verdict.kind) {
      case "waiting":
        void pollLoginAttempt(attempt, status, onLoggedIn, signal, deadline);
        return;
      case "choose":
        showLoginChoices(attempt, verdict.choices, status, signal, deadline, follow);
        return;
      case "ended":
        abortLogin();
        status.textContent = verdict.text;
        return;
      case "signed_in":
        abortLogin();
        onLoggedIn();
    }
  };
  follow(
    outcome.status === "done"
      ? loginPollVerdict(outcome.result, attempt)
      : ended(TEXT_SIGN_IN_TIMED_OUT),
  );
}

/** One button per option of `attempt`. Until a pick is posted, whoami is read so an attempt that ends while the
 *  buttons wait passes its verdict to `next`; a pick the server took passes WAITING. A refusal of a pick the server
 *  holds no question for (409) ends the sign-in with the server's text. */
function showLoginChoices(
  attempt: number,
  choices: readonly LoginChoice[],
  status: HTMLDivElement,
  signal: AbortSignal,
  deadline: number,
  next: (verdict: LoginPollVerdict) => void,
): void {
  const note = el("span", null);
  note.style.color = "var(--c-text-tertiary)";
  let watch = new AbortController();
  const watchChoice = (): void => {
    watch = new AbortController();
    const watchSignal = AbortSignal.any([signal, watch.signal]);
    void pollUntil((s) => apiGetTyped("/api/whoami", decodeWhoamiResponse, s), {
      intervalMs: LOGIN_POLL_INTERVAL_MS,
      until: (wd) => loginPollVerdict(wd, attempt).kind !== "choose",
      timeoutMs: Math.max(0, deadline - Date.now()),
      signal: watchSignal,
    }).then((outcome) => {
      if (watchSignal.aborted) {
        return;
      }
      const verdict =
        outcome.status === "done"
          ? loginPollVerdict(outcome.result, attempt)
          : ended(TEXT_SIGN_IN_TIMED_OUT);
      if (verdict.kind === "waiting") {
        status.textContent = TEXT_CHOICE_SENDING;
      }
      next(verdict);
    });
  };
  const setDisabled = (disabled: boolean): void => {
    for (const b of buttons) {
      b.disabled = disabled;
    }
  };
  const pick = async (choice: string): Promise<void> => {
    watch.abort();
    setDisabled(true);
    const body: LoginChoiceRequest = { attempt, choice };
    const r = await apiWriteOrError("POST", "/api/login/choice", body, signal);
    if (signal.aborted) {
      return;
    }
    if (r.ok) {
      status.textContent = TEXT_CHOICE_SENDING;
      next(WAITING);
      return;
    }
    const text = r.error === "" ? TEXT_CHOICE_FAILED : r.error;
    if (r.status === 409) {
      abortLogin();
      status.textContent = text;
      return;
    }
    note.textContent = text;
    setDisabled(false);
    watchChoice();
  };
  const buttons = choices.map(
    (c) =>
      el(
        "button",
        {
          type: "button",
          className: "modal-btn",
          onclick: () => {
            void pick(c.id);
          },
        },
        el("span", null, c.label),
        c.detail === undefined ? null : el("span", { className: "modal-btn-sub" }, c.detail),
      ) as HTMLButtonElement,
  );
  status.replaceChildren(
    TEXT_CHOOSE_PROFILE,
    el("div", { className: "modal-actions" }, ...buttons),
    note,
  );
  watchChoice();
}
