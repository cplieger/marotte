import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { setupWorker } from "msw/browser";

import { maybeEl, queryAll } from "./dom.js";
import { closeModal, initLoginModal, loginPollVerdict, openModal } from "./modals.js";
import type { WhoamiResponse } from "./wire/types.gen.js";

const worker = setupWorker();
let whoami: WhoamiResponse[] = [];
let whoamiReads = 0;
let host: HTMLDivElement;
let onLoggedIn: ReturnType<typeof vi.fn<() => void>>;

/** The old account stays signed in while the new attempt polls: the switch the poll must not mistake for success. */
const OLD_ACCOUNT_PENDING: WhoamiResponse = {
  state: "signed_in",
  auth: "Logged in with IAM Identity Center",
  loginAttempt: 2,
  loginState: "pending",
};

beforeAll(async () => {
  await worker.start({ quiet: true });
  // One page and one init: initLoginModal binds its listeners once, as app.ts does.
  host = document.createElement("div");
  host.innerHTML =
    '<div id="login-modal" class="hidden" data-modal>' +
    '<button type="button" id="modal-login-free" class="modal-btn">Sign in</button>' +
    '<button type="button" id="modal-login-sso" class="modal-btn">Sign in with SSO</button>' +
    '<div id="modal-sso-form" class="hidden">' +
    '<input id="modal-provider"><input id="modal-region">' +
    '<button type="button" id="modal-sso-submit" class="modal-btn">Connect</button></div>' +
    '<button type="button" id="modal-login-key" class="modal-btn">Use an API key</button>' +
    '<form id="modal-key-form" class="hidden"><input id="modal-api-key" type="password">' +
    '<button type="submit" id="modal-key-submit" class="modal-btn">Sign in with the key</button></form>' +
    '<div id="modal-status"></div></div>';
  document.body.append(host);
  onLoggedIn = vi.fn<() => void>();
  initLoginModal(() => {
    onLoggedIn();
  });
});

afterAll(async () => {
  const kept: unknown[] = [];
  kept.push(worker.stop());
  host.remove();
  await Promise.all(kept);
});

beforeEach(() => {
  whoami = [];
  whoamiReads = 0;
  onLoggedIn.mockClear();
  status().textContent = "";
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  worker.use(
    http.post("/api/login", () =>
      HttpResponse.json({ url: "https://device.example/verify", code: "ABCD-EFGH", attempt: 2 }),
    ),
    http.get("/api/whoami", () => {
      const answer = whoami[Math.min(whoamiReads, whoami.length - 1)];
      whoamiReads++;
      return HttpResponse.json(answer);
    }),
  );
});

afterEach(() => {
  vi.useRealTimers();
  worker.resetHandlers();
});

function status(): HTMLDivElement {
  return maybeEl("modal-status") as HTMLDivElement;
}

function doors(): HTMLButtonElement[] {
  return [...queryAll<HTMLButtonElement>("#login-modal .modal-btn")];
}

/** Starts a Builder ID sign-in and waits until the device code is on screen. */
async function startSignIn(): Promise<void> {
  (maybeEl("modal-login-free") as HTMLButtonElement).click();
  await vi.waitFor(() => {
    expect(status().textContent).toContain("Code: ABCD-EFGH");
  });
}

/** Runs one 3 s poll interval and waits for that whoami read to be answered and judged. */
async function poll(): Promise<void> {
  const before = whoamiReads;
  await vi.advanceTimersByTimeAsync(3000);
  await vi.waitFor(() => {
    expect(whoamiReads).toBe(before + 1);
  });
  await vi.advanceTimersByTimeAsync(0);
}

describe("the login poll", () => {
  it("keeps polling while the old account stays signed in, and signs in when this attempt commits", async () => {
    whoami = [
      OLD_ACCOUNT_PENDING,
      OLD_ACCOUNT_PENDING,
      { ...OLD_ACCOUNT_PENDING, auth: "Logged in with Builder ID", loginState: "signed_in" },
    ];
    await startSignIn();
    expect(doors().every((b) => b.disabled)).toBe(true);
    await poll();
    await poll();
    expect(onLoggedIn).not.toHaveBeenCalled();
    await poll();
    await vi.waitFor(() => {
      expect(onLoggedIn).toHaveBeenCalledTimes(1);
    });
  });

  it("stops on this attempt's loginError while the old account stays signed in, and shows its text", async () => {
    whoami = [
      OLD_ACCOUNT_PENDING,
      {
        ...OLD_ACCOUNT_PENDING,
        loginState: "failed",
        loginError: "This account has no Kiro profile marotte can use",
      },
    ];
    await startSignIn();
    await poll();
    await poll();
    await vi.waitFor(() => {
      expect(status().textContent).toBe("This account has no Kiro profile marotte can use");
    });
    expect(onLoggedIn).not.toHaveBeenCalled();
    expect(doors().every((b) => !b.disabled)).toBe(true);
    // Ended: no further read is made.
    const reads = whoamiReads;
    await vi.advanceTimersByTimeAsync(9000);
    expect(whoamiReads).toBe(reads);
  });

  it("keeps polling on a plain signed_out, and stops on signed_in", async () => {
    const waiting: WhoamiResponse = { state: "signed_out", loginAttempt: 2, loginState: "pending" };
    whoami = [waiting, waiting, { state: "signed_in", loginAttempt: 2, loginState: "signed_in" }];
    await startSignIn();
    await poll();
    await poll();
    expect(onLoggedIn).not.toHaveBeenCalled();
    expect(status().textContent).toContain("Code: ABCD-EFGH");
    await poll();
    await vi.waitFor(() => {
      expect(onLoggedIn).toHaveBeenCalledTimes(1);
    });
  });

  it("gives up only after the vault's own bounds, its 16-minute poll and 10-minute choice wait, have passed", async () => {
    whoami = [OLD_ACCOUNT_PENDING];
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
    const start = Date.now();
    await startSignIn();
    vi.setSystemTime(start + 26 * 60_000 + 30_000);
    await poll();
    expect(status().textContent).toContain("Code: ABCD-EFGH");
    vi.setSystemTime(start + 27 * 60_000);
    await vi.advanceTimersByTimeAsync(3000);
    await vi.waitFor(() => {
      expect(status().textContent).toBe("The sign-in did not finish in time. Try again.");
    });
    expect(doors().every((b) => !b.disabled)).toBe(true);
  });

  it("shows the server's refusal of the start and reopens the doors", async () => {
    worker.use(
      http.post("/api/login", () =>
        HttpResponse.json({ error: "login in progress" }, { status: 409 }),
      ),
    );
    (maybeEl("modal-login-free") as HTMLButtonElement).click();
    await vi.waitFor(() => {
      expect(status().textContent).toBe("login in progress");
    });
    expect(doors().every((b) => !b.disabled)).toBe(true);
    expect(whoamiReads).toBe(0);
  });
});

describe("the start URL", () => {
  it("posts the start URL as typed, leaving its shape to the server", async () => {
    let posted: unknown;
    worker.use(
      http.post("/api/login", async ({ request }) => {
        posted = await request.json();
        return HttpResponse.json({ error: "refused" }, { status: 400 });
      }),
    );
    const provider = document.getElementById("modal-provider") as HTMLInputElement;
    provider.value = "acme.awsapps.com";
    (document.getElementById("modal-sso-submit") as HTMLButtonElement).click();
    await vi.waitFor(() => {
      expect(status().textContent).toBe("refused");
    });
    expect(posted).toEqual({ provider: "acme.awsapps.com" });
    expect(provider.value).toBe("acme.awsapps.com");
    provider.value = "";
  });
});

describe("the device code's sign-in page", () => {
  function modal(): HTMLDivElement {
    return maybeEl("login-modal") as HTMLDivElement;
  }

  function startWith(url: string): void {
    worker.use(
      http.post("/api/login", () => HttpResponse.json({ url, code: "WXYZ-1234", attempt: 2 })),
    );
    openModal(modal());
    (maybeEl("modal-login-free") as HTMLButtonElement).click();
  }

  // The close aborts the poll and reopens the doors after it returns; the next test's click needs them open.
  afterEach(async () => {
    closeModal(modal());
    await vi.waitFor(() => {
      expect(doors().every((b) => !b.disabled)).toBe(true);
    });
  });

  it("links the sign-in page the server names", async () => {
    startWith("https://view.awsapps.com/start/#/device?user_code=WXYZ-1234");
    await vi.waitFor(() => {
      expect(status().textContent).toContain("Code: WXYZ-1234");
    });
    expect(status().querySelector("a")?.getAttribute("href")).toBe(
      "https://view.awsapps.com/start/#/device?user_code=WXYZ-1234",
    );
  });

  it("names a page the link gate refuses as text, never a link", async () => {
    startWith("https://view.awsapps.com@evil.example/");
    await vi.waitFor(() => {
      expect(status().textContent).toContain("Code: WXYZ-1234");
    });
    expect(status().textContent).toContain("https://view.awsapps.com@evil.example/");
    expect(status().querySelector("[href]")).toBeNull();
  });
});

describe("the sign-in start", () => {
  function modal(): HTMLDivElement {
    return maybeEl("login-modal") as HTMLDivElement;
  }

  /** POST /api/login's first answer waits for `release`; later ones answer at once with this test's attempt 2. */
  function holdFirstStart(): { release: () => void; posted: () => number } {
    let posts = 0;
    let release!: () => void;
    const held = new Promise<void>((r) => (release = r));
    worker.use(
      http.post("/api/login", async () => {
        posts++;
        if (posts === 1) {
          await held;
          return HttpResponse.json({
            url: "https://device.example/verify",
            code: "LATE-LATE",
            attempt: 1,
          });
        }
        return HttpResponse.json({
          url: "https://device.example/verify",
          code: "ABCD-EFGH",
          attempt: 2,
        });
      }),
    );
    return { release, posted: () => posts };
  }

  afterEach(() => {
    closeModal(modal());
  });

  it("paints nothing and polls nothing for a start answered after the modal closed", async () => {
    whoami = [{ state: "signed_in", loginAttempt: 1, loginState: "signed_in" }];
    const start = holdFirstStart();
    openModal(modal());
    (maybeEl("modal-login-free") as HTMLButtonElement).click();
    await vi.waitFor(() => {
      expect(start.posted()).toBe(1);
    });
    closeModal(modal());
    await vi.waitFor(() => {
      expect(doors().every((b) => !b.disabled)).toBe(true);
    });
    start.release();
    await vi.advanceTimersByTimeAsync(9000);
    expect(status().textContent).not.toContain("LATE-LATE");
    expect(whoamiReads, "a closed modal starts no poll").toBe(0);
    expect(onLoggedIn).not.toHaveBeenCalled();
  });

  it("keeps the reopened modal's sign-in when the closed one's start answers last", async () => {
    whoami = [{ state: "signed_in", loginAttempt: 2, loginState: "signed_in" }];
    const start = holdFirstStart();
    openModal(modal());
    (maybeEl("modal-login-free") as HTMLButtonElement).click();
    await vi.waitFor(() => {
      expect(start.posted()).toBe(1);
    });
    closeModal(modal());
    await vi.waitFor(() => {
      expect(doors().every((b) => !b.disabled)).toBe(true);
    });
    openModal(modal());
    await startSignIn();
    start.release();
    await vi.advanceTimersByTimeAsync(0);
    expect(status().textContent).toContain("Code: ABCD-EFGH");
    await poll();
    await vi.waitFor(() => {
      expect(onLoggedIn).toHaveBeenCalledTimes(1);
    });
    expect(status().textContent).not.toContain("LATE-LATE");
  });
});

describe("the profile choice", () => {
  const CHOOSING: WhoamiResponse = {
    ...OLD_ACCOUNT_PENDING,
    loginChoices: [
      { id: "arn:a", label: "Team one", detail: "us-east-1" },
      { id: "arn:b", label: "Team two", detail: "eu-central-1" },
    ],
  };

  function profileButtons(): HTMLButtonElement[] {
    return [...queryAll<HTMLButtonElement>("#modal-status .modal-btn")];
  }

  // Closing the modal ends a sign-in a failed case left waiting. It also parks the modal's content, so this block runs
  // after the cases that read the start URL fields from the document.
  beforeEach(() => {
    openModal(maybeEl("login-modal") as HTMLDivElement);
  });
  afterEach(async () => {
    closeModal(maybeEl("login-modal") as HTMLDivElement);
    await vi.waitFor(() => {
      expect(doors().every((b) => !b.disabled)).toBe(true);
    });
  });

  /** POST /api/login/choice answers `answers` in turn, recording each body. */
  function answerChoices(...answers: Response[]): unknown[] {
    const posted: unknown[] = [];
    worker.use(
      http.post("/api/login/choice", async ({ request }) => {
        posted.push(await request.json());
        return answers[Math.min(posted.length - 1, answers.length - 1)];
      }),
    );
    return posted;
  }

  async function shownChoices(): Promise<HTMLButtonElement[]> {
    await startSignIn();
    await poll();
    return vi.waitFor(() => {
      const b = profileButtons();
      expect(b).toHaveLength(2);
      return b;
    });
  }

  it("shows the attempt's profiles, posts the pick and polls the same attempt until it signs in", async () => {
    const posted = answerChoices(new HttpResponse(null, { status: 204 }));
    whoami = [CHOOSING, { ...OLD_ACCOUNT_PENDING, loginState: "signed_in" }];
    const buttons = await shownChoices();
    expect(status().textContent).toContain("several Kiro profiles");
    expect(buttons.map((b) => b.textContent)).toEqual([
      "Team oneus-east-1",
      "Team twoeu-central-1",
    ]);
    buttons[1]?.click();
    await vi.waitFor(() => {
      expect(posted).toEqual([{ attempt: 2, choice: "arn:b" }]);
    });
    expect(onLoggedIn).not.toHaveBeenCalled();
    await poll();
    await vi.waitFor(() => {
      expect(onLoggedIn).toHaveBeenCalledTimes(1);
    });
  });

  it("shows a refused pick's text and takes a second pick", async () => {
    const posted = answerChoices(
      HttpResponse.json({ error: "That choice was not offered." }, { status: 400 }),
      new HttpResponse(null, { status: 204 }),
    );
    whoami = [CHOOSING, { ...OLD_ACCOUNT_PENDING, loginState: "signed_in" }];
    const buttons = await shownChoices();
    buttons[0]?.click();
    await vi.waitFor(() => {
      expect(status().textContent).toContain("That choice was not offered.");
    });
    expect(profileButtons().every((b) => !b.disabled)).toBe(true);
    expect(
      doors()
        .filter((b) => !profileButtons().includes(b))
        .every((b) => b.disabled),
    ).toBe(true);
    buttons[1]?.click();
    await vi.waitFor(() => {
      expect(posted).toEqual([
        { attempt: 2, choice: "arn:a" },
        { attempt: 2, choice: "arn:b" },
      ]);
    });
    await poll();
    await vi.waitFor(() => {
      expect(onLoggedIn).toHaveBeenCalledTimes(1);
    });
  });

  it("ends the sign-in with the server's text when nothing waits for the pick", async () => {
    answerChoices(
      HttpResponse.json({ error: "This sign-in is not waiting for a choice." }, { status: 409 }),
    );
    whoami = [CHOOSING];
    const buttons = await shownChoices();
    buttons[0]?.click();
    await vi.waitFor(() => {
      expect(status().textContent).toBe("This sign-in is not waiting for a choice.");
    });
    expect(doors().every((b) => !b.disabled)).toBe(true);
    const reads = whoamiReads;
    await vi.advanceTimersByTimeAsync(9000);
    expect(whoamiReads).toBe(reads);
  });

  it("shows the attempt's ending while the profiles wait, and reopens the doors", async () => {
    const posted = answerChoices(new HttpResponse(null, { status: 204 }));
    whoami = [
      CHOOSING,
      {
        ...OLD_ACCOUNT_PENDING,
        loginState: "failed",
        loginError: "The Kiro profile was not chosen in time. Sign in again.",
      },
    ];
    await shownChoices();
    await poll();
    await vi.waitFor(() => {
      expect(status().textContent).toBe("The Kiro profile was not chosen in time. Sign in again.");
    });
    expect(doors().every((b) => !b.disabled)).toBe(true);
    const reads = whoamiReads;
    await vi.advanceTimersByTimeAsync(9000);
    expect(whoamiReads).toBe(reads);
    expect(posted).toEqual([]);
  });
});

describe("loginPollVerdict", () => {
  const attempt = 2;
  it.each<[string, WhoamiResponse, ReturnType<typeof loginPollVerdict>]>([
    ["the attempt still pending", OLD_ACCOUNT_PENDING, { kind: "waiting" }],
    [
      "the attempt waiting for a choice",
      { ...OLD_ACCOUNT_PENDING, loginChoices: [{ id: "arn:a", label: "Team one" }] },
      { kind: "choose", choices: [{ id: "arn:a", label: "Team one" }] },
    ],
    [
      "a later attempt waiting for a choice",
      {
        ...OLD_ACCOUNT_PENDING,
        loginAttempt: 3,
        loginChoices: [{ id: "arn:a", label: "Team one" }],
      },
      {
        kind: "ended",
        text: "Another sign-in started, so this one stopped. Check the account menu.",
      },
    ],
    [
      "the attempt signed in",
      { state: "signed_in", loginAttempt: 2, loginState: "signed_in" },
      { kind: "signed_in" },
    ],
    [
      "the attempt signed in, then the account signed out",
      { state: "signed_out", loginAttempt: 2, loginState: "signed_in" },
      {
        kind: "ended",
        text: "The sign-in finished, then the account was signed out. Sign in again.",
      },
    ],
    [
      "a failure with no text",
      { state: "signed_out", loginAttempt: 2, loginState: "failed" },
      { kind: "ended", text: "The sign-in did not complete. Try again." },
    ],
    [
      "a sign-out cancelling the attempt",
      { state: "signed_out", loginAttempt: 2, loginState: "cancelled" },
      { kind: "ended", text: "The sign-in was cancelled. Try again." },
    ],
    [
      "a later attempt",
      { state: "signed_in", loginAttempt: 3, loginState: "pending" },
      {
        kind: "ended",
        text: "Another sign-in started, so this one stopped. Check the account menu.",
      },
    ],
    [
      "no attempt since marotte started",
      { state: "signed_in" },
      { kind: "ended", text: "marotte restarted before the sign-in finished. Try again." },
    ],
  ])("%s", (_name, wd, want) => {
    expect(loginPollVerdict(wd, attempt)).toEqual(want);
  });
});

describe("signing in with an API key", () => {
  const keyBox = (): HTMLInputElement => maybeEl("modal-api-key") as HTMLInputElement;
  const press = (id: string): void => {
    maybeEl(id)?.click();
  };

  it("sends the key, signs in and keeps it nowhere on the page", async () => {
    const sent: unknown[] = [];
    worker.use(
      http.put("/api/login/key", async ({ request }) => {
        sent.push(await request.json());
        return new HttpResponse(null, { status: 204 });
      }),
    );
    press("modal-login-key");
    keyBox().value = " a-key ";
    press("modal-key-submit");
    await vi.waitFor(() => {
      expect(onLoggedIn).toHaveBeenCalledTimes(1);
    });
    expect(sent).toEqual([{ key: "a-key" }]);
    expect(keyBox().value).toBe("");
  });

  it("shows the server's sentence and keeps what was typed when the key is refused", async () => {
    worker.use(
      http.put("/api/login/key", () =>
        HttpResponse.json({ error: "An API key is one line." }, { status: 400 }),
      ),
    );
    keyBox().value = "a key";
    press("modal-key-submit");
    await vi.waitFor(() => {
      expect(status().textContent).toBe("An API key is one line.");
    });
    expect(onLoggedIn).not.toHaveBeenCalled();
    expect(keyBox().value).toBe("a key");
    keyBox().value = "";
  });
});
