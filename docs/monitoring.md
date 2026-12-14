# Monitoring and alerts

marotte serves a Prometheus metrics page and ships metric alert rules in [`alerts/promql.yaml`](../alerts/promql.yaml). The rules cover engine crashes, an engine running without its high throughput optimizations, prompt failures, memory pressure, schedules that stopped running, event rules that stopped launching and unattended runs that failed. marotte ships no log rules, so alerting needs a metric store. Without one, marotte's push notifications and its page tell you about turns, permission requests and workflow runs.

## What you get

| You run | You get | You set up |
| --- | --- | --- |
| Prometheus, Mimir or VictoriaMetrics, with Alertmanager | Every alert below, `up` for a dead container, and graphs of every series | A scrape job named `marotte` on port 9847 (or the port `LISTEN_ADDR` names), the scraped name in `ALLOWED_HOSTS` (none for an IP address), and `alerts/promql.yaml` in your ruler |
| Loki and Alertmanager, no metric store | No alerts: marotte's rules need a metric store | Push notifications, below |
| Grafana-managed alerting only | The same alerts, imported into Grafana | A Prometheus data source that scrapes marotte, and the rules imported from `alerts/promql.yaml` |
| Docker or Unraid only | Push notifications for finished turns and workflow runs and for permission requests, and Docker health | An uptime prober on `/healthz`, or something that watches Docker health |

Push notifications need marotte installed as an app over HTTPS, as [Features](features.md#notifications) describes.

## Metrics

The page is always on at `http://<host>:9847/metrics` (or the port `LISTEN_ADDR` names), on the same port as the web page, and answers `GET` only. It has no setting to turn it off.

A scraper that calls marotte by a name must use a name in `ALLOWED_HOSTS`, or marotte answers `403`. A Docker network name such as `marotte` works once you add it to the list, and an IP address needs no entry. [Host allowlist](configuration.md#host-allowlist-allowed_hosts) explains the setting.

The page has no login, and marotte has none of its own. If you put marotte behind a reverse proxy that asks for a login, exempt `/metrics` at the proxy. Otherwise, scrape the container directly, but only from a network you already trust with the whole agent, because anyone who reaches port 9847 (or the port `LISTEN_ADDR` names) can use it.

Labels carry fixed values only, with one exception. `rule_id` is the random id marotte gives a schedule or an event rule, and it names no workflow, path, repository or command. The Bot rule series carry no chat or rule label at all.

| Series | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `marotte_build_info` | gauge | `version` | Always 1. `version` is the release tag the image was built from, or `dev` for a build without one |
| `marotte_engine_up` | gauge | none | 1 while the agent engine is ready to take prompts, else 0 |
| `marotte_engine_exits_total` | counter | `cause` | Agent engine exits, by cause |
| `marotte_engine_resident_memory_bytes` | gauge | none | The running engine's resident memory at its last sample, taken every 60 seconds. Absent while no engine runs |
| `marotte_engine_heap_limit_bytes` | gauge | none | The running engine's JavaScript heap limit. Absent while the limit is unknown |
| `marotte_engine_high_throughput_off` | gauge | `reason` | 1 for why the ready engine runs without the [high throughput optimizations](configuration.md#high-throughput-optimizations) the setting asks for, 0 for the other reasons, and 0 for every reason while it runs with them, while the setting is off or while no engine is ready. `reason` is `node_path_set` (you set `KIRO_KAS_NODE_PATH`), `server_path_set` (you set `KIRO_KAS_SERVER_PATH`), `cli_unreadable` (marotte cannot read which Node.js kiro-cli bundles), `launcher_unknown` (marotte cannot find its own binary), `node_unverified` (the Node.js kiro-cli unpacked cannot be read or is not the one it bundles) or `node_version` (kiro-cli bundles a Node.js version the flags were not tested on, or its Node.js cannot report its version) |
| `marotte_prompt_failures_total` | counter | `class` | Failed prompts, by `fatal`, `pipe_death`, `busy`, `transient`, `throttled`, `rejected`, `auth` or `signin_outage`. `pipe_death` is a prompt the engine's own exit ended, and `signin_outage` a prompt failed at once while Kiro's sign-in service does not answer |
| `marotte_signin_state` | gauge | `state` | 1 for the Kiro sign-in's current state and 0 for the others: `ok`, `failing` (renewals have failed for 2 minutes and Kiro's sign-in service does not answer), `signed_out` (Kiro refused the sign-in or the `KIRO_API_KEY`) or `none` (no account, never signed in or signed out on purpose) |
| `marotte_signin_save_failures_total` | counter | `backend`, `reason` | Sign-in changes marotte could not save, by `staged_copy_left` or `write_failed` |
| `marotte_schedule_failed_slots` | gauge | `rule_id` | Consecutive slots of an enabled schedule that ended without a completed run. A completed run resets it to 0 |
| `marotte_schedule_next_due_timestamp_seconds` | gauge | `rule_id` | When an enabled schedule's next slot falls due, in Unix seconds. A slot waiting on a busy agent engine reads the end of its wait, the schedule's next slot |
| `marotte_schedule_slots_not_started_total` | counter | `event` | Schedule slots that started no run, by `launch_failed`, `signin_held` or `engine_busy` |
| `marotte_unattended_run_failures_total` | counter | `origin`, `reason` | Scheduled and triggered runs that failed with nobody watching. `origin` is `scheduled` or `triggered`. `reason` is `needs_approval`, `overran`, `stalled`, `paused`, `orphaned` or `cancel_given_up` |
| `marotte_unattended_approvals_total` | counter | `origin` | Tool requests of scheduled and triggered runs approved with nobody watching |
| `marotte_bot_unattended_answers_total` | counter | `answer` | Tool requests in Bot turns nobody watched (a turn a rule's prompt started, or the turn after a run such a turn launched) that marotte answered after 3 minutes, by `refused` or `approved` |
| `marotte_trigger_rule_blocked` | gauge | `rule_id`, `reason` | 1 while an enabled event rule launches nothing until someone acts, else 0, for each `reason`: `launch_failed`, `unnamed_run`, `too_many_items`, `state_unreadable` or `state_unwritten` |
| `marotte_trigger_queue_full` | gauge | `rule_id` | 1 while an enabled event rule's last poll left an event at the forge because its queue was full, else 0 |
| `marotte_trigger_poll_failures` | gauge | `rule_id` | Consecutive polls in which an enabled event rule's read of its repository failed. A good read resets it to 0, and a rate limit leaves it as it is |
| `marotte_trigger_catch_up_gaps` | gauge | `rule_id` | Time ranges an enabled event rule could not read back and nobody has dismissed on its row. It counts the gaps saved in the rule's state, so a restart keeps them |
| `marotte_rule_evaluations_total` | counter | `trigger`, `outcome` | Evaluations of a Bot's rules. `trigger` is the trigger kind, `every` or `at`, or `manual` for a **Run now** press. `outcome` is `fired` or `skipped` |
| `marotte_rule_deliveries_total` | counter | `outcome` | Tries at sending a Bot rule's prompt, by `delivered` (the prompt's turn opened), `retry` (the chat refused the prompt or its turn failed to start, so it goes again later), `failed` (given up after 10 tries, refused in a way no retry fixes, or the rule could not be evaluated or rendered) or `dropped` (the Bot was closed or deleted first, or the queued prompt was removed before its turn) |
| `marotte_rule_queue_events` | gauge | none | Events waiting in the queues of every Bot's rules |
| `marotte_rule_engine_write_failing` | gauge | none | 1 while marotte cannot write a Bot's record, so every Bot's rules are stopped, else 0 |
| `marotte_retention_removed_total` | counter | `kind`, `reason` | Finished workflow runs (`run`) and their step logs (`step_session`) removed from the agent engine's store. `reason` is `age` (**Days kept**), `cost` (the step-log prune) or `delete` (a person's delete, a chat delete or a tab close's stop) |
| `marotte_retention_removal_failures_total` | counter | none | Removals of a finished run, a step log or a leftover of an interrupted removal that failed, so their files stay on disk |
| `marotte_retention_deadline_timestamp_seconds` | gauge | none | When the retention scheduler's next pass is due, in Unix seconds. 0 before its first schedule |
| `marotte_retention_last_success_timestamp_seconds` | gauge | none | When the last retention pass whose run retention completed without error ended, in Unix seconds. 0 before one |
| `marotte_engine_index_write_seconds` | gauge | none | The highest median time the agent engine took to rewrite a workspace's session index, over the last 15 minutes of its own log that the step-log prune could judge. 0 before one |
| `marotte_retention_last_prune_timestamp_seconds` | gauge | none | When the step-log prune last removed step logs, in Unix seconds. 0 until it does after marotte starts |
| `marotte_retention_last_prune_step_sessions` | gauge | none | How many step logs that last removing batch took. 0 until one after marotte starts |
| `marotte_retention_index_signal_missing` | gauge | none | 1 while the agent engine keeps creating sessions and its log has shown no index write for 15 minutes, so the step-log prune cannot see its cost, else 0 |
| `marotte_retention_index_signal_parse_failures_total` | counter | none | Index-write lines in the agent engine's log that marotte could not read |
| `marotte_unowned_session_frames_total` | counter | none | Session frames from the agent engine that no chat, workflow step or sub-agent owned, so marotte dropped or refused them. A rise after a kiro-cli update can mean marotte no longer recognises a sub-agent's frames |

An engine exit's `cause` is one of these. marotte asked for `restart_confirmed`, `restart_auto`, `shutdown` and `stopped`. Another process sent `external_stop`. The engine ended by itself in `crash`, `stdin_stalled`, `parse_breaker` and `lane_overflow`.

A disabled or deleted schedule's or event rule's series leave the page. Every counter starts at 0 for each of its label values, so the first event after a start shows in `increase()`. `marotte_trigger_catch_up_gaps` counts the gaps saved in each rule's state, so a gap found before the first scrape after a restart still shows. `marotte_trigger_queue_full` and `marotte_trigger_poll_failures` describe this process's last poll, and read 0 after a restart until the rule's next poll.

The page also carries the Go runtime and process families (`go_*`, `process_*`) under the names Go's official Prometheus client uses, so stock Go dashboards work. marotte bundles no dashboard. These queries are a start in Grafana's Metrics Drilldown:

- `marotte_engine_up` shows when the engine was ready.
- `sum by (cause) (increase(marotte_engine_exits_total[1d]))` shows each day's engine exits by cause.
- `marotte_engine_resident_memory_bytes / marotte_engine_heap_limit_bytes` shows how close the engine runs to its limit.
- `marotte_engine_index_write_seconds` shows how long the engine's session index takes to rewrite, and the step-log prune acts once writes stay over half a second through 15 minutes.
- `sum by (kind, reason) (increase(marotte_retention_removed_total[1d]))` shows each day's removed runs and step logs by cause.

## Logs

marotte writes logfmt lines to the container's output at INFO, or at DEBUG when **Debug logs** on the **General** tab in **Settings** is on. No alert rule reads the log. The engine, prompt and sign-in alerts name the log line that says more. Each run retention pass logs `run retention: pass complete` with the runs and step logs it removed and how long it took, and each step-log prune logs `step-log prune: removed the step logs of the oldest finished runs` with the cost that triggered it, followed at the next judged window by `step-log prune: index write cost after the last prune`.

## Alerting

Load [`alerts/promql.yaml`](../alerts/promql.yaml) into Prometheus, Mimir or vmalert. It is the only rule file. [Loading metric alert rules](https://github.com/cplieger/docs/blob/main/docs/monitoring.md#loading-metric-alert-rules) shows how.

| Alert | Fires when | Severity |
| --- | --- | --- |
| `MarotteDown` | The scrape of job `marotte` failed or found no target for 5 minutes | warning |
| `MarotteEngineDown` | The agent engine has not been ready for 10 minutes | critical |
| `MarotteEngineCrashed` | The engine ended by itself in the last 15 minutes | warning |
| `MarotteEngineCrashLoop` | The engine ended by itself 3 or more times in 15 minutes | critical |
| `MarotteEngineStoppedExternally` | A signal from another process stopped the engine in the last 15 minutes | warning |
| `MarotteEngineMemoryHigh` | The engine's resident memory stayed above 80% of its heap limit for 2 minutes | warning |
| `MarotteEngineWithoutHighThroughput` | The ready engine runs without the high throughput optimizations while the setting is on | warning |
| `MarottePromptFailures` | 5 or more prompts failed in 15 minutes, leaving out engine exits (`pipe_death`), sign-in outages (`signin_outage`) and rate limits (`throttled`) | warning |
| `MarotteSignInFailing` | Kiro's sign-in service has not answered marotte's renewals for 2 minutes | warning |
| `MarotteSignedOut` | Kiro refused marotte's sign-in, its renewal or the `KIRO_API_KEY` | warning |
| `MarotteSignInStagedCopyLeft` | A sign-in save was refused because an earlier save's file is still on disk | warning |
| `MarotteScheduleFailing` | A schedule's last 2 or more slots ended without a completed run | warning |
| `MarotteScheduleStalled` | A schedule slot has been overdue by more than 10 minutes for 5 minutes | warning |
| `MarotteScheduleSlotNotStarted` | A schedule slot started no run in the last 24 hours | warning |
| `MarotteUnattendedRunNeedsApproval` | An unattended run failed on a refused permission request in the last 24 hours | warning |
| `MarotteUnattendedRunStopped` | marotte stopped an unattended run that overran its slot, stalled, paused or was orphaned, in the last 24 hours | warning |
| `MarotteUnattendedRunCancelFailed` | kiro-cli refused every cancel of an unattended run in the last 24 hours | critical |
| `MarotteUnattendedRunSelfApproved` | A tool request of an unattended run was approved with nobody watching in the last 24 hours | warning |
| `MarotteBotTurnNeedsApproval` | marotte refused a tool request in a Bot turn nobody watched in the last 24 hours | warning |
| `MarotteBotTurnSelfApproved` | marotte approved a tool request in a Bot turn nobody watched in the last 24 hours | warning |
| `MarotteTriggerRuleBlocked` | An event rule launches nothing until someone acts: its launches kept failing, a run it has no record of holds its workflow, it matches more than 5,000 open items, or its saved state does not load | warning |
| `MarotteLaunchRulesNotWritten` | marotte cannot write an event rule's saved state | critical |
| `MarotteTriggerQueueFull` | An event rule's last poll left events at the forge because its queue was full | warning |
| `MarotteTriggerPollFailing` | An event rule's read of its repository failed 3 or more polls in a row | warning |
| `MarotteTriggerCatchUpGap` | An event rule could not read back over a time range, so events in it may never launch. It fires until you dismiss the gap on the rule's row | warning |
| `MarotteRuleEngineWriteFailing` | marotte could not write a Bot's record for 5 minutes, so every Bot's rules are stopped until a write works | critical |
| `MarotteRunRetentionFailing` | marotte failed to remove a finished workflow run or its step logs in the last hour | warning |
| `MarotteRetentionStalled` | The retention scheduler's next pass has been more than 2 hours overdue, or never scheduled, for 10 minutes | warning |
| `MarotteStepIndexSignalMissing` | For 30 minutes the agent engine kept creating sessions while its log showed no index write, so the step-log prune cannot see how slow they are | warning |
| `MarotteRuleDeliveryFailing` | marotte gave up on a Bot rule's prompt in the last 30 minutes: 10 tries failed, or the rule could not be evaluated or rendered, or its text was refused | warning |

Thresholds and the `severity` labels are starting points. Keep the scrape job name `marotte`, which `MarotteDown` reads, or change the rule to your job name.

`MarotteTriggerRuleBlocked` names its `reason`, and each needs something different:

- `launch_failed`: the rule's launches kept failing for a day, failed in a way no retry fixes, or twice started a run that never reported its start. Fix the cause, then switch the rule off and on.
- `unnamed_run`: a run marotte has no record of launching holds the rule's workflow. Let it finish or cancel it.
- `too_many_items`: more than 5,000 open items match the rule. Narrow the rule.
- `state_unreadable`: the rule's saved state does not load. Edit or delete the rule.

A catch-up gap is an `outage` (marotte was down longer than the rule reads back), an `aged_out` run (still running at its last check and not seen to end) or a `result_window` (the forge lists no rows that far back). The rule's row on the **Workflows** panel names the range and its cause. Check the range by hand, then dismiss the gap there.

A requested engine restart is back within seconds, and a first start can spend up to 5 minutes downloading kiro-cli, so `MarotteEngineDown` waits 10 minutes. `MarotteUnattendedRunSelfApproved` reports what the **Unattended runs** switch on the **Permissions** tab in **Settings** allows. Turn the switch off, or delete the rule, if you do not want to hear about it. `MarotteBotTurnSelfApproved` does the same for the **Unattended Bot turns** switch on that tab, and `MarotteBotTurnNeedsApproval` fires while it is off and a Bot's turn needed an approval: add a rule for that tool, or turn the switch on.

## Knowing the app is alive

| Route | Method | Port | Login | Answers |
| --- | --- | --- | --- | --- |
| `/healthz` | `GET` or `HEAD` | 9847, or the port `LISTEN_ADDR` names | none. `ALLOWED_HOSTS` applies; IP addresses and requests from inside the container are always allowed | `200 {"status":"ok"}`, or `503 {"status":"unhealthy","reasons":["..."]}`. Any other method gets `405` |
| `/metrics` | `GET` | 9847, or the port `LISTEN_ADDR` names | none. Keep the port on your network | Prometheus text format |

**What healthy means.** The server is up and not shutting down, the pinned kiro-cli is installed at its exact version with its self-update off, and marotte is signed in to Kiro. [Health and repair](how-it-works.md#health-and-repair) lists each reason. The agent engine's state is not part of it, so `MarotteEngineDown` covers an engine that stays down.

**Docker health.** The image checks itself every 30 seconds with `marotte health`, which asks `/healthz` on the port `LISTEN_ADDR` names and prints why when the answer is not 200. Docker marks the container unhealthy after 3 failures, and allows 5 minutes after a start for the kiro-cli download. Docker's health status notifies nobody on its own, and Docker does not restart an unhealthy container. The example `compose.yaml` restarts a container that exits.

**Who is told.**

| You run | A dead app | A wedged app |
| --- | --- | --- |
| Prometheus with this app's rules | `MarotteDown` | `MarotteEngineDown` for the engine, `MarotteScheduleStalled` for the schedule runner |
| Loki only | an uptime prober on `/healthz` | the same prober, which sees a broken kiro-cli install but not a wedged engine |
| Docker or Unraid only | an uptime prober on `/healthz`, or something that watches Docker health | the same |

**Probing from outside.** Check `GET http://<host>:9847/healthz` (or the port `LISTEN_ADDR` names) and pass on status 200 only. Do not match the body. Use a 5-second timeout, check every 60 seconds, alert after 3 failures, and wait 5 minutes after a first start. Address marotte by its IP address or a name in `ALLOWED_HOSTS`, or it answers `403`. A Kubernetes liveness probe that must ignore readiness uses a `tcpSocket` probe on port 9847 (or the port `LISTEN_ADDR` names).
