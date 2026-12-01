import { describe, it, expect, vi, beforeEach } from "vitest";

vi.mock("./api-client.js", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  apiGet: vi.fn(),
  apiGetTyped: vi.fn(() => Promise.resolve(null)),
  apiPost: vi.fn(() => Promise.resolve(null)),
}));

// The rows read is routed through the mocked client, so each case answers the forge list first.
vi.mock("./actions/forge-list.js", async (importOriginal) => {
  const { apiGetTyped } = await import("./api-client.js");
  return {
    ...(await importOriginal<Record<string, unknown>>()),
    listForges: {
      dispatch: () =>
        Promise.resolve(apiGetTyped("/api/forges", (v: unknown) => v)).then((v) => v ?? null),
    },
  };
});

import { resetActionFramework } from "@cplieger/reactive/actions/testing";
import indexHtml from "../static/index.html?raw";
import { apiGetTyped } from "./api-client.js";
import { initIntegrationsPanel, loadIntegrationsPanel } from "./settings-integrations.js";
import { _resetForTest as resetForgeStore } from "./forge-store.js";

const mockedApiGet = vi.mocked(apiGetTyped);
const KINDS = ["github", "gitlab", "codeberg", "gitea"];
const REPOS = "/api/forges/github%3Agithub.com/repos";

function answer(page: unknown, local: unknown = { repos: [] }): void {
  mockedApiGet.mockImplementation(((url: string, decode: (v: unknown) => unknown) => {
    if (url === "/api/forges") {
      return Promise.resolve({
        forges: [
          {
            id: "github:github.com",
            kind: "github",
            host: "github.com",
            username: "alice",
            account: "acct-1",
            status: "connected",
          },
        ],
        kinds: KINDS,
      });
    }
    if (url === "/api/git/repos") {
      return Promise.resolve(local === null ? null : decode(local));
    }
    if (url.startsWith(REPOS)) {
      return Promise.resolve(
        page === null ? null : decode({ account: "acct-1", ...(page as object) }),
      );
    }
    return Promise.resolve(null);
  }) as typeof apiGetTyped);
}

function repoReads(): string[] {
  return mockedApiGet.mock.calls.map(([url]) => url).filter((url) => url.startsWith(REPOS));
}

describe("the Integrations tab's forge accounts", () => {
  beforeEach(() => {
    resetForgeStore();
    resetActionFramework();
    document.body.innerHTML = `
      <div class="page-toolbar">
        <button type="button" id="integrations-refresh-forges-btn" class="action-pill" aria-label="Refresh accounts and repositories"></button>
      </div>
      <div id="integrations-forges-mount"></div>`;
  });

  function refresh(): HTMLButtonElement {
    return document.getElementById("integrations-refresh-forges-btn") as HTMLButtonElement;
  }

  it("reads nothing until the panel opens", async () => {
    answer({ repos: [] });
    initIntegrationsPanel();
    await new Promise((r) => setTimeout(r, 0));

    expect(mockedApiGet).not.toHaveBeenCalled();
    expect(document.getElementById("forges-panel")).toBeNull();
  });

  it("mounts the accounts in the Integrations panel when it opens", async () => {
    answer({ repos: [] });
    initIntegrationsPanel();

    loadIntegrationsPanel();

    const panel = document.getElementById("forges-panel");
    expect(panel?.parentElement?.id).toBe("integrations-forges-mount");
    expect(panel?.getAttribute("role")).toBe("region");
    await vi.waitFor(() => expect(repoReads()).toEqual([REPOS]));
  });

  it("reads every repository list past the server's cache, where opening the tab reads through it", async () => {
    answer({ repos: [] });
    initIntegrationsPanel();
    loadIntegrationsPanel();
    await vi.waitFor(() => expect(repoReads()).toEqual([REPOS]));

    refresh().click();

    await vi.waitFor(() => expect(repoReads()).toEqual([REPOS, `${REPOS}?refresh=1`]));
    await vi.waitFor(() => expect(refresh().dataset["asyncStatus"]).toBe("success"));
  });

  it("reports a repository list it could not read as a failed refresh", async () => {
    answer({ repos: [] });
    initIntegrationsPanel();
    loadIntegrationsPanel();
    await vi.waitFor(() => expect(repoReads()).toHaveLength(1));
    answer(null);

    refresh().click();

    await vi.waitFor(() => expect(refresh().dataset["asyncStatus"]).toBe("error"));
  });

  it("reports a workspace read it could not make as a failed refresh and keeps the clone state", async () => {
    const page = {
      repos: [
        {
          repo_id: "id:alice/alpha",
          owner: "alice",
          name: "alpha",
          full_name: "alice/alpha",
          clone_url: "https://github.com/alice/alpha.git",
          affordances: {
            has_issues: { support: "unknown", source: "unknown", detail: "" },
            can_push: { support: "unknown", source: "unknown", detail: "" },
            merge_train: { support: "unknown", source: "unknown", detail: "" },
            default_branch: "",
            merge_strategies: [],
          },
        },
      ],
    };
    const state = (): string | null | undefined =>
      document
        .querySelector(".forge-account-repo-state")
        ?.querySelector("[aria-label]")
        ?.getAttribute("aria-label");
    answer(page, { repos: ["alpha"] });
    initIntegrationsPanel();
    loadIntegrationsPanel();
    await vi.waitFor(() => expect(state()).toBe("Cloned"));
    answer(page, null);

    refresh().click();

    await vi.waitFor(() => expect(refresh().dataset["asyncStatus"]).toBe("error"));
    expect(state()).toBe("Cloned");
  });
});

describe("the shipped page", () => {
  const doc = new DOMParser().parseFromString(indexHtml, "text/html");

  it("holds the forge accounts in Settings → Integrations, with their refresh in the panel's toolbar", () => {
    const panel = doc.querySelector('#settings-view [data-settings-panel="integrations"]');
    expect(panel).not.toBeNull();
    expect(panel?.querySelector("#integrations-forges-mount")).not.toBeNull();
    expect(
      panel
        ?.querySelector(".page-toolbar #integrations-refresh-forges-btn")
        ?.getAttribute("aria-label"),
    ).toBe("Refresh accounts and repositories");
    expect(
      doc
        .querySelector('#settings-tab-bar [data-settings-tab="integrations"]')
        ?.textContent?.trim(),
    ).toBe("Integrations");
  });

  it("leaves the Git view's Sources tab one line linking to Integrations", () => {
    const sources = doc.querySelector('#git-view [data-git-panel="sources"]');
    expect(sources?.querySelector("#forges-panel, [id$='-mount'], button")).toBeNull();
    expect(sources?.querySelector(".page-toolbar")).not.toBeNull();
    const link = sources?.querySelector<HTMLAnchorElement>("a#git-sources-link");
    expect(link?.getAttribute("href")).toBe("/settings/integrations");
    expect(link?.closest("p")?.textContent?.replace(/\s+/g, " ").trim()).toBe(
      "Forge accounts and their repositories moved to Settings → Integrations.",
    );
  });
});
