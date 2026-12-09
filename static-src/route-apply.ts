import { get, getActiveId } from "./store.js";
import { admitLocation, settleDeepLinkedChat } from "./deep-link.js";
import { switchSession } from "./chat.js";
import { closeBotAdvanced, openBotAdvanced } from "./bot-advanced.js";
import {
  activateTab,
  filesTabForRoute,
  historyPaneTab,
  leaveHistoryView,
  openTab,
  showHistoryView,
  showUnshownTab,
  tabIdFor,
} from "./tabs.js";
import { replaceRoute } from "./router.js";
import type { RouteOrigin } from "./router.js";
import type { Route } from "./route-path.js";
import { openFile } from "./editor-openers.js";
import { pointFilesTab } from "./files.js";
import { normalizeDirPath } from "./files-shared.js";
import { flushURLHighlight } from "./settings-highlight.js";

/** Apply a route. RESOLVES when the view it names is open, which is what lets the router hold
 *  its claim on the location for the whole application: the `run` and `subagent` arms reach
 *  their opener through a dynamic `import()`, and while that import is in flight the active row
 *  is still whatever the boot restored. */
export function applyRoute(route: Route, origin: RouteOrigin = "deeplink"): Promise<void> {
  // Asked FIRST, because every branch below is an opener and from a Route alone they cannot be told
  // apart. `deep-link.ts` owns what a location is allowed to mean.
  if (admitLocation(route, origin) === "canonicalized") {
    return Promise.resolve();
  }
  switch (route.kind) {
    case "chat": {
      // A `#turn-<n>` lands through the rail's own jump once the chat is on screen; the tab's route
      // carries no fragment, so the next projection emit drops it with router.ts's
      // replace-on-fragment-drop rule.
      const id = route.id;
      const turn = route.turn;
      const page = route.bot === true;
      const land = (): void => {
        if (page) {
          // The page is a Bot's alone; on any other chat the segment names nothing.
          if (get(id)?.bot === undefined) {
            replaceRoute({ kind: "chat", id });
          } else {
            openBotAdvanced(id);
          }
        } else if (get(id)?.bot !== undefined) {
          // Back from the page lands here: it gives way to the view under it.
          void closeBotAdvanced(id);
        }
        if (turn !== undefined && getActiveId() === id) {
          // Dynamic, like the `run` arm: the rail's graph stays out of the router's.
          void import("./turn-rail.js").then((m) => m.jumpToTurn(id, turn));
        }
      };
      if (id !== "" && get(id) !== undefined) {
        // The chat EXISTS, so `switchSession` either activates its tab or OPENS one. Voided: a
        // refusal has already raised its own notice through `openTabCommand`.
        void switchSession(id).then(land);
      } else if (id !== "") {
        // The id names NO ROW. Everything that decision needs — whether asking the server can be
        // answered at all, what its answer licenses, whether a verdict that arrived a round trip
        // late still describes the screen — lives in `deep-link.ts`. None of it is routing.
        void settleDeepLinkedChat(id).then((outcome) => {
          if (outcome === "opened") {
            land();
          }
        });
      } else if (historyPaneTab() !== null) {
        leaveHistoryView();
      } else if (getActiveId() !== "") {
        replaceRoute({ kind: "chat", id: getActiveId() });
      }
      break;
    }
    // The three singleton routes name their sub-tab in the open, which a subject cannot carry (its
    // `ref` is empty).
    case "settings":
      void openTab({ kind: "settings", route }).then(() => {
        // One-shot, so a later popstate does not re-flash the control.
        flushURLHighlight();
      });
      break;
    case "git": {
      // Hoisted rather than read inside the callback: TypeScript discards the narrowing of a
      // property access across a function boundary, so `route.pr` re-widens to `string | undefined`
      // at a call inside the `.then()` and `requestPRFocus(identity: string)` rejects it under
      // `strict`.
      const pr = route.tab === "prs" ? (route.pr ?? "") : "";
      // The row's route carries no `pr`: router.ts's fragment-drop rule replaces it away.
      void openTab({ kind: "git", route: { kind: "git", tab: route.tab } }).then(() => {
        if (pr !== "") {
          // Dynamic, like the `docs` and `run` arms: the PRs tab must not join the boot bundle.
          void import("./git-prs-tab.js").then(({ requestPRFocus }) => {
            requestPRFocus(pr);
          });
        }
      });
      break;
    }
    case "files": {
      const dir = normalizeDirPath(route.path);
      // A legacy or `.`-spelled path resolves to the same folder as its canonical form, so the
      // address bar is corrected BEFORE anything reads it. A replace rather than a push, or the
      // activation's own push stacks an entry that renders identically.
      replaceRoute({ kind: "files", path: dir });
      // A files route names a FOLDER rather than a tab, so it RE-POINTS an open browser and mints
      // only when none is open: a pasted /files/config moves the browser the reader has, and
      // middle-click is the door that asks for a second one.
      const { id, ref } = filesTabForRoute(dir);
      if (id === "") {
        void openTab({ kind: "files", ref: dir });
        break;
      }
      // `activateTab` rather than `openTab`: the browser found may be open at another folder, a ref
      // openTab's (kind, ref) lookup would miss and open a second browser for.
      pointFilesTab(ref, dir);
      void activateTab(id);
      break;
    }
    case "file":
      openFile(openedFilePath(route.path), route.line);
      break;
    case "docs":
      // Through docs.js: only the page knows whether the Memory setting withdrew the category.
      return import("./docs.js")
        .then(({ resolveDocsTab }) => {
          const tab = resolveDocsTab(route.tab);
          void openTab({ kind: "docs", route: { kind: "docs", tab } });
        })
        .catch(showUnshownTab);
    case "history":
      showHistoryView(route.tab ?? "chats");
      break;
    case "run":
      // RETURNED rather than voided: the router's claim on this location stands until it resolves,
      // so no unrelated projection emit can write the URL while the chunk loads.
      return import("./run-view.js")
        .then(async ({ openRunView }) => {
          // Deep link: the run's name is not in the URL, so the tab is titled by id until the fetch
          // supplies the real name.
          await openRunView(route.id, route.id, "", route.node ?? "");
        })
        .catch(showUnshownTab);
    case "spec":
      // RETURNED for the run arm's reason: the claim on this location stands until the open
      // settles, a server round trip when the strip has no row for the spec.
      return openTab({ kind: "spec", ref: route.dir, owns: false })
        .then(() => undefined)
        .catch(showUnshownTab);
    case "web":
      // Returned so the location claim stands until the open settles, a round trip when the strip
      // has no row for the page.
      return openTab({ kind: "web", ref: route.path })
        .then(() => undefined)
        .catch(showUnshownTab);
    case "subagent":
      // A delegate's page has nothing to fetch — its blocks are already in the chat store, or they
      // are not resident and the page says so — so this is just the tab.
      return import("./subagent-view.js")
        .then(async ({ openSubagentView }) => {
          // AWAITED for the reason the run branch above is: the claim on this location is released
          // when this promise settles, so releasing it before the tab exists lets an unrelated emit
          // write the restored tab's route over the reader's URL.
          await openSubagentView(route.chat, route.id);
        })
        .catch(showUnshownTab);
  }
  return Promise.resolve();
}

/** ServeMux answers `/file//workspace/x` with a 307 to `/file/workspace/x`, so a reload or a new
 *  browser tab parses the path without its leading slash, which `/api/file` reads as `/` + path.
 *  The tab already open under either spelling wins; otherwise the absolute one, which every
 *  in-app opener uses. */
function openedFilePath(path: string): string {
  if (path.startsWith("/") || tabIdFor("editor", path) !== "") {
    return path;
  }
  return `/${path}`;
}
