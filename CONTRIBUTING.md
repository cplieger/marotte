# Contributing to marotte

The [shared rules](https://github.com/cplieger/.github/blob/main/CONTRIBUTING.md) for commits, releases, synced files and checks apply here.

## Scope

A change to how chats or settings are stored adds no migration code, compatibility layer or reader for files an older build left behind.

## Rules

- Every change a user makes to chat state goes through `POST /api/command`, is written to disk, and reaches every open tab over `/api/events`. The transcript draws a user message only after `turn_opened` arrives, so two devices never show different chats.
- A chat's record is removed only by `delete_chat`, by closing its tab while chat retention is off, and by the retention purge. A session or engine exit, model switch, restart or error never removes one.
- kiro-cli's ACP notifications become marotte entries and events in `internal/translate` before anything reaches a client. Never forward a raw ACP frame. The client has no type or decoder for one, so it would drop or misread it.
- A failed user action shows its action's toast. A form validation error shows beside the field that failed, and a condition the user must see on every view is a banner in `banner-stack.ts`. Background polls and stream errors only log.
- An action whose failure a form or a banner already shows sets `error: false`, or the user sees the same failure twice.
- A control in the prompt-pill row opens through `pill-expand.ts`, never a floating popup. A popup outside it breaks the one-pill-open-at-a-time rule the other pills share.
- The image build installs every non-dev package in `static-src/package-lock.json` (`scripts/fetch-npm-deps.sh`), so a version change is just `npm install` in `static-src/`.

### Kept copies

- `static-src/legacy-ui/` copies widgets that `@cplieger/ui` dropped after 1.2.0-dev.7, and marotte's interface still runs on them. A change there is a bug fix only, because the move to the package's new widgets deletes the folder in one change.
- `static-src/tabs-drag.ts` twins the tab drag code of `@cplieger/web-terminal-ui`, `src/features/tabs/strip.ts` and `index.ts`, at the version `static-src/package-lock.json` pins. A shared module would add a runtime dependency to every app that embeds the terminal.
- Keep the twin's names and constants equal to its source. Change a marked declaration in web-terminal-ui first, then here with the version bump, since CI compares it with the pinned `strip.ts`. The twin stays until the maintainer retires it.
- A declaration that equals its source carries a `copy-of:` comment naming that source, and CI compares the two. A fix in `static-src/legacy-ui/` that changes such a declaration deletes its comment, or CI fails.

## Checks

The census tests in `internal/kascap` compare the capability table with kiro-cli's own agent-server bundle, which they read from the runtime root of the `kiro-cli` on `PATH`: `$KIRO_RUNTIME_DIR`, else `lib/kiro-cli` beside its `bin/`, else the `runtime/` folder of kiro-cli's data dir in your own home (`$XDG_DATA_HOME/kiro-cli`, else `~/.local/share/kiro-cli`), which the tests read even though they run under a temporary `HOME`. On a pull request that changes `KIRO_CLI_VERSION` or a `KIRO_CLI_SHA256` digest, CI downloads each release archive whose pin changed, x86_64 and aarch64 alike, checks its sha256, reads the agent server out of it and runs them against each. Every other CI run skips them.

After a change to that package, run `go test -v ./internal/kascap/` on a machine with the pinned kiro-cli, and check that no census test reports SKIP. A failure prints the `-update` command, and every line it adds is a capability to judge. `TestKASConsentIsReadByHand` has no such command. It fails for an agent server nobody has read yet, and its message says what to read and what to write down.

To unpack a pinned kiro-cli that is not installed, run it once against a scratch home. `env -u` keeps an inherited `KIRO_KAS_*` path, `KIRO_RUNTIME_DIR`, `XDG_DATA_HOME` or `KIRO_HOME` from pointing it at another tree:

```sh
curl -fsSLO https://prod.download.cli.kiro.dev/stable/<version>/kirocli-x86_64-linux.zip
unzip -q kirocli-x86_64-linux.zip
env -u KIRO_KAS_SERVER_PATH -u KIRO_KAS_NODE_PATH -u KIRO_RUNTIME_DIR -u XDG_DATA_HOME -u KIRO_HOME HOME=<scratch> ./kirocli/bin/kiro-cli acp --agent-engine v3 --auth-method client </dev/null
env -u KIRO_RUNTIME_DIR -u XDG_DATA_HOME -u KIRO_HOME HOME=<scratch> PATH="$PWD/kirocli/bin:$PATH" go test ./internal/kascap/
```

The `e2e-sse` test project runs against a real server binary. In CI, ts-ci builds it from the `sseFixture` and `sseFixtureTags` keys in `static-src/package.json` and passes it to every shard as `SSE_FIXTURE`, so the project runs there, and its setup fails a CI run where `SSE_FIXTURE` is unset rather than skipping. Locally it skips unless `SSE_FIXTURE` names a binary. After a change to the SSE stream, the sync digest or how the chat store publishes headers, build that binary and run the project:

```sh
go build -tags marotte_test -o /tmp/marotte-test .
cd static-src && SSE_FIXTURE=/tmp/marotte-test npx vitest --run --project e2e-sse
```

A second marotte you start by hand needs its own `KIRO_CONFIG_DIR`, `HOME` and `KIRO_HOME`, or it finds the running one's lock and refuses to start.

To look at the Kiro sign-in banners without an outage, start that `marotte_test` binary with `MAROTTE_TEST_SIGNIN_STUB=1`, and optionally `MAROTTE_TEST_SIGNIN_GRACE=20s` to shorten the 2 minute grace. It signs a fake Builder ID account in at boot, asks for a credential every 15 seconds as kiro-cli does, and answers every renewal from the file `qa-signin-mode` in `KIRO_CONFIG_DIR`: `ok` (or no file), `transient` for an unreachable sign-in service, `rejected` for an ended sign-in. Signing in from the app completes on its own after 2 seconds.

## Performance

On a pull request, CI runs the `pr` set of `tests/perf/plan.json` on a hosted runner and guards each timing cell against `dev`'s baseline, which the performance trend (below) writes. A cell is one scenario at one fixture scale (`x1` or `x10`), browser engine and width. Its scenarios are listed under `scenarios` in `plan.json`.

A timing metric is a CPU time (`cpu_ms`), a server route's CPU time (`server_cpu_ms`) or a memory size (`heap_mb`, `rss_mb`). A timing cell fails the job when the median of its reps is over twice its baseline and more than 250 ms over it for `cpu_ms` or 10 ms for `server_cpu_ms`, or over 1.25 times its baseline and more than 2 MB over it for `heap_mb` or 50 MB for `rss_mb`. CI measures such a cell again on fresh runners first, and fails the job when the median of all six reps is still over. A red `server_cpu_ms` route that the re-measure did not request is judged on its first three reps instead. These limits sit well past the spread of GitHub's runners, so a red guard is a real regression: fix it, or explain it in the pull request. A deliberate slowdown past the guard keeps that cell red on other pull requests until the guard's five-point median takes the new values: the trend measures `dev`'s newest commit again until then, so that is three points, about a day, even when nothing else merges. Agree such a slowdown with the maintainer before it merges. The job also fails when the `perf-trend` branch holds no `series/dev/baseline.json` or that file names no `runner`, when a baselined `cpu_ms`, `heap_mb` or `rss_mb` cell of a window the job still measures was not measured, when a timing cell measured no reps, when no measured timing cell has a baseline, and when a measure job does not finish, which includes a failing `tests/perf/*_test.py`, since each measure job runs those first. A timing cell with no baseline on `dev`, such as one a pull request adds to `plan.json`, is reported and not guarded. A baselined `server_cpu_ms` route the job did not measure is only a notice, because a route's cell exists only when its window requests the route, and so is a baselined cell of a window that the scenario's `windows` in the head `plan.json` no longer lists. Every other metric, such as a route's reads, an answer's size or a window's `sse_frames`, is information: the job summary lists each count that differs from `dev`'s and never fails on one. A window's `sse_frames` counts the stream's frames without the hub's own `sse:` frames (hello, reset) and without the keepalive event the stream's hello names, so a window that runs past the server's 15-second keepalive counts the same frames as one that does not.

A timing cell's baseline is its median over the last five trend points of `dev` on the newest point's runner, counting only that runner's points since it last took over, and a count's is the newest point's value. While those points hold fewer than five runs between them, as after the trend moves to another runner or back, the guard reports a pull request without guarding it; one ten-run point holds five alone. Against one or two points a pull request would fail falsely about 10 % and 1 % of the time, against five it never did in 54,600 samples. The guard reads them from the `perf-trend` branch, never from the pull request, so a pull request cannot move its own baselines. `tests/perf/plan_test.py` checks that the `pr` set's slowest shard fits the pull request's job, and that one shard fewer would be slower. Both checks read each cell's `seconds`: the time its reps take, plus its one profiled rep for a cell marked `profile`. The trend keeps them honest: its run summary lists each cell of a set that lists no `windows` whose measured seconds are more than 20 % off its `seconds`. Set those to the point's `units` value rounded up, its `seconds` plus, for a cell marked `profile`, its `profile_seconds`. A cell that lists `windows`, such as the `pr` set's WebKit cold cells, takes the median `seconds` of its unit over recent pull requests' `perf-results` artifacts, rounded up.

The performance trend, `.github/workflows/perf-trend.yaml`, measures the `full` set of `dev` at 01:17, 09:17 and 17:17 UTC, whenever `dev` or the runner changed since the last point, a scenario waits on a confirming point or on its second good one, or the guard's baseline does not hold the last point yet. A run that measures nothing still repairs an issue write an earlier run lost. Each point is one run of three reps per cell; a unit with `"runs": 2` in `plan.json` is measured in two runs and its point is the median of both, which the four units whose cells were noisiest at one run carry. Each point is a file on the `perf-trend` branch, `series/dev/points/<date>-<commit>.json`, beside `series/dev/state.json`, each scenario's state, and `series/dev/baseline.json`, the guard's baselines; read them with `git fetch origin perf-trend`. A ruleset forbids deleting or rewriting the branch, and a run fails while it is missing rather than starting a new history. A timing cell is bad at a point when it is past the guard's limits above against the median of its last seven good points on the same runner since it last took over, judged once five such points measured it, and a scenario is bad when the median ratio of three or more of its cells over the floor is past 1.3 for `cpu_ms` or 1.1 for `heap_mb` and `rss_mb`. When the same cell or scenario is bad at two points in a row, the trend opens one issue, `Performance regression in <scenario>`, labelled `performance`, with the cells' values before and after, the commits between the last good and first bad point, and the runs. A further bad point updates it, two good points in a row close it, and closing it by hand accepts the new values as the baseline. A count never opens an issue: the run's summary lists the counts that changed, and an open issue gets one line of its scenario's counts that changed. A runner change closes every open issue with a comment, and the new runner is judged from its own first five points; a runner that returns starts again from its first five points since it took over. Removing a scenario from `plan.json` closes its issue the same way.

To measure a branch as its own series, run the workflow by hand with `ref` set to the branch, `series` to a short lowercase name other than `dev`, and `only` to the scenarios to keep. Its points and issues are its own, titled with `(<series> series)`, and until it has seven points it is judged against `dev`'s.

To measure one cell on your machine, build the test binary once, write the cell to a file, and run it. The run generates a synthetic fixture, then starts each rep on a fresh instance with a fake kiro-cli and a fake forge. It never touches your own marotte, and `serve.sh` refuses a `PERF_PORT` that would bind 9847:

```sh
tests/perf/build.sh /tmp/perf-build
(cd static-src && npx playwright install chromium webkit)
echo '[{"scenario": "chat-long", "scale": "x10", "engine": "chromium", "width": "desktop", "seconds": 240}]' >/tmp/cell.json
PERF_BUILD=/tmp/perf-build PERF_PORT=20151 PERF_REPS=1 tests/perf/run.sh /tmp/cell.json /tmp/perf-out
```

`/tmp/perf-out/results.json` holds every metric of every window, and `/tmp/perf-out/raw/` holds each rep's own record. Add `"profile": true` to the cell for one more rep that records a CPU profile, and `"windows": ["cold"]` to measure only the windows it lists. `run-drive` measures the server alone: use engine `server` and width `none`. A rep that does not settle exits 1 and names the window it waited for.

To guard a result as the pull request's `perf` job does, run `perf_gate.py` from a clone of `cplieger/ci` against `dev`'s baselines. It guards only results measured on the runner the baselines name, so the copy below takes that runner's name, and a time measured on your machine is then held to baselines CI's runner measured. The guard reads results only from folders named as CI's artifacts, `perf-results-<prefix>-measure-shard-<i>-of-<n>-attempt-<k>`, so the copy goes into one such folder and `--prefix` names it:

```sh
git clone --depth 1 https://github.com/cplieger/ci.git /tmp/cplieger-ci
git fetch origin perf-trend
git show origin/perf-trend:series/dev/baseline.json >/tmp/perf-baseline.json
shard=/tmp/perf-res/perf-results-cplieger-marotte-measure-shard-1-of-1-attempt-1
mkdir -p "$shard"
python3 - /tmp/perf-baseline.json /tmp/perf-out/results.json "$shard/results.json" <<'EOF'
import json, sys
baseline, results = (json.load(open(p)) for p in sys.argv[1:3])
results['runner'] = baseline['runner']
json.dump(results, open(sys.argv[3], 'w'))
EOF
python3 /tmp/cplieger-ci/scripts/perf_gate.py --trend /tmp/perf-baseline.json \
  --results /tmp/perf-res --prefix cplieger-marotte --plan-doc tests/perf/plan.json --set pr \
  --only chat-long --remeasure-out /tmp/perf-remeasure.json
```

A timing cell over the guard shows `remeasure` in the "Status" column of "Guarded timing cells": CI measures it again on fresh runners before it fails the job. With `PERF_REPS=1` the median is the one rep. A count that differs from `dev`'s is listed under "Counts that differ from dev (information)".

The `max_bytes` counts of `GET /api/settings`, `GET /api/tabs` and `GET /api/version` differ on your machine with no change of yours: those answers hold values of the machine the instance runs on, such as the instance's own directory, which lies under `RUNNER_TEMP` on the runner and under `TMPDIR` or `/tmp` on yours. The answer of `GET /api/engine` holds the time the engine last changed state and a sequence number, so its size moves with the clock on any machine. A count can also differ when a frame lands at a window's edge or a rep meets a race.

`--only chat-long` keeps every `pr` cell of that scenario, so the plan also holds its WebKit cell, which measures only the `cold` window. Its `cpu_ms` and `rss_mb` cells have baselines, so a run that did not measure that cell lists them under "Failures" as cells "no shard measured", and the command exits 1. Those lines name cells CI measures, not a fault in the cell you measured.

Two families of counts run with the ordinary test suites and need no trend baseline, because they come out the same on every machine.

The read budgets in `static-src/perf/read-budget/` hold one file per browser scenario of `plan.json`. Each boots the whole app in Vitest Browser Mode against the recorded answers in `static-src/perf/canned/`, replays the recorded stream on a fake clock through the scenario's five windows (`cold`, `rest`, `live`, `away`, `back`), and counts each route's reads and its largest answer in each window. `static-src/perf/read-budgets.json` holds those counts, and a count that differs either way fails. A change that moves a read by design rewrites the entries, and its pull request names the counts that moved:

```sh
cd static-src && READ_BUDGET_RECORD=1 npx vitest --run perf/read-budget/
```

A scenario added to `perf/views.ts` needs its own file there and its own entry; `perf/read-budget.test.ts` fails until it has both.

`static-src/perf/canned.test.ts` decodes each recorded answer with the generated decoder that `tests/perf/canned-routes.json` names for its route, and fails when the set is over 5 MiB, so a wire change that leaves the recording stale fails it. Record the set again from a fresh x1 instance, then rewrite the read budgets as above, since their counts come from the set:

```sh
tests/perf/build.sh /tmp/perf-build
PERF_BUILD=/tmp/perf-build PERF_PORT=20151 tests/perf/record-canned.sh
```

The recorder refuses an answer from a route that `canned-routes.json` does not name. Add the route with the decoder its client read uses: a `wire/decoders.gen.ts` name, that name with `[]` for an array, a map of field names to decoders for an answer the client wraps in a local decoder, or `null` for a route with no generated type. A `null` route's answers are held in Go instead, by a test in the handler's package. A route whose handler writes a struct is held by `testsupport.HoldCannedShape`, which reads each answer into that struct and fails a field it lacks or writes differently. An answer the handler writes as a map literal is held the same way against a struct the test declares with the map's top-level keys, so only its nested types follow the server: a renamed top-level key needs the test's struct changed with it. The two run views, the three `204` reports and the tools catalog are `testsupport.HoldCanned` holds with their own checks. `TestCannedRoutes_EveryNullRouteIsHeld` (`internal/testsupport`) fails a `null` route no Go test holds.

The `*Cost_*` tests in `internal/chat`, `internal/agent`, `internal/filebrowse`, `internal/git` and `internal/server` hold what each server read costs per request, in allocations and bytes, at the x1 and x10 fixture sizes, within 5% either way. Their tables hold the `-race` build's costs, because CI runs Go tests only with `-race`, and the tests skip without it. A cost that moves by design rewrites its entry in the same diff. `-v` logs every entry's measured cost in the table's own form:

```sh
go test -race -run 'Cost_' -v ./internal/chat/
```
