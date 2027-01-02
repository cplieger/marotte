# Configuration

This page lists every environment variable marotte reads and explains the ones that guard access or change what the agent can do. Most people need none of them. Models, permissions, tools, notifications and chat and run retention are set on the page under **Settings**. Settings are changed there or with `PATCH /api/settings`, and lie in the database `marotte.db`.

Variables go in the `environment:` block of `compose.yaml` and are read at start, so recreate the container after a change.

## All variables

| Variable | Description | Default |
| --- | --- | --- |
| `LISTEN_ADDR` | Address the server listens on, as `host:port`. The host may be empty, `0.0.0.0` or `::`, which listen on every address, or `localhost` or a loopback address such as `127.0.0.1` or `::1` (without a `%zone`, and not `127.255.255.255`); any other host stops startup, because the healthcheck and the in-container API reach the server on loopback. Change it on a host-network install (`network_mode: host`) when another service on the host holds port 9847; `ports:` does not apply there. On the default network, change the host side of `ports:` instead. A value without a port number from 1 to 65535 stops startup. | `:9847` |
| `ALLOWED_HOSTS` | Hostnames you open marotte at, comma-separated. An IP address and `localhost` need no entry. Any other hostname gets `403`, also while this is unset. | _(unset: IP addresses and `localhost` only)_ |
| `TRUSTED_PROXIES` | Addresses or networks of your reverse proxy, comma-separated, so the logs record the real client address. | _(unset)_ |
| `KIRO_WORK_DIR` | Folder chats and the terminal start in. It must exist and must not be or contain `KIRO_CONFIG_DIR`, or startup fails. Startup also fails when its path holds a backtick, a line break, a tab or another control or invisible character, because marotte writes it into the agent's instructions. | `/workspace` |
| `KIRO_CONFIG_DIR` | Folder for chats, the Kiro sign-in, settings and the tools list, and by default the installed tools. The container creates it when it is missing, and it must be writable. Its path follows the same character rule as `KIRO_WORK_DIR`, or startup fails. The home folder stays `/config/home` unless you also set `HOME`. Each marotte needs its own: a second one started on the same folder refuses to start. | `/config` |
| `KIRO_HOME` | Where marotte and kiro-cli keep kiro-cli's own state: steering, settings, permissions and session files. A relative path, `/`, or a path that is `HOME` or holds `HOME` inside it is ignored with a warning at startup, as kiro-cli ignores it. kiro-cli's test for "inside" does not count a `HOME` whose path relative to `KIRO_HOME` starts with `..`, such as a `..home` folder directly below it, and marotte follows it. Each marotte needs its own: a second one started on the same folder refuses to start. | `$HOME/.kiro` |
| `KIRO_RUNTIME_DIR` | Where kiro-cli unpacks the programs it runs on: node, its agent server and its terminal UI, in one folder per kiro-cli version. Unset, they go to the `runtime/` folder in kiro-cli's data folder, `/config/home/.local/share/kiro-cli/runtime/`. Each time kiro-cli starts, it deletes every other version's folder that no running kiro-cli is using. It must be an absolute path. A relative one is ignored. | _(unset)_ |
| `MAROTTE_TOOLS_DIR` | Where the tools engine installs tools, on the persistent volume. Its `bin/` and `go/bin/` take the place of `/config/tools/bin` and `/config/tools/go/bin` on `PATH`, or go in front when you set a `PATH` without them, and `GOPATH` and `GOBIN` follow it unless you set them to another folder. When its path holds a colon, which `PATH` and `GOPATH` cannot carry, or a character `KIRO_WORK_DIR` refuses, marotte still starts but uses nothing in that folder: the tools engine stays off, kiro-cli is not installed, so chats stay unavailable, and the folder's `bin/` and `go/bin/`, spelled as you set them or as absolute paths, are removed from `PATH`, `GOPATH` and `GOBIN`, also from a `GOPATH` that lists other folders, which stay. Where the colon splits them into the image's system folders, such as `/usr/bin`, those stay. Settings > Tools and the server log name the variable and the character. Each marotte needs its own: a second one started on the same folder refuses to start. | `<KIRO_CONFIG_DIR>/tools` |
| `MAROTTE_TOOL_CATALOG` | Tool catalog built into the image. marotte starts from it unless the copy kept from its last catalog update is valid and at least as new. | `/opt/marotte/tool-catalog.json` |
| `MAROTTE_BUNDLED_TOOLS` | File inside the image naming the tools marotte bundles. A wrong path leaves the suggested language servers unable to install. | `/opt/marotte/bundled-tools.json` |
| `KIRO_DISABLE_TELEMETRY`, `Q_DISABLE_TELEMETRY` | Either one set, with any value, turns [kiro-cli telemetry](#kiro-cli-telemetry) off and locks its switch. | _(unset)_ |
| `MAROTTE_NOTIFY_TOKEN` | Bearer token another service sends to [wake a chat](#waking-a-chat-from-another-service-marotte_notify_token). `MAROTTE_NOTIFY_TOKEN_FILE` reads it from a file instead. | _(unset: off)_ |
| `ADMIN_SOCKET` | Where marotte listens for git inside the container, as a file path. git asks there for the sign-in of your [forge accounts](features.md#git-and-forges). Set it only when the disk of `/config` can hold no socket. Its folder must be one of its own, which marotte creates. | `<KIRO_CONFIG_DIR>/admin/admin.sock` |

## What was a variable before

These variables do nothing any more. Their work is done by a setting on the page, and marotte takes nothing over from the variable. While one is still set, the log names it at each start, and so does a notice at the top of **Settings**. Enter its value on the page, then remove it from `environment:`.

| Variable | Now | Takes effect |
| --- | --- | --- |
| `MAROTTE_BROWSE_ROOTS` | **Folders in the file browser** on the **Permissions** tab, separated by commas | at once |
| `MAROTTE_ALLOW_BRIDGE_ENV` | **Variables that pass through** on the **Permissions** tab. `KIRO_API_KEY` does not go there | at once for git and ssh, after the agent engine restarts for kiro-cli |
| `MAROTTE_KIRO_ACP_ARGS` | **Flags for kiro-cli** on the **Permissions** tab | after the agent engine restarts |
| `MAROTTE_TOOL_CATALOG_URL` | **Address of the tool catalog** on the **Tools** tab | at once |
| `VAPID_SUBJECT` | **Contact address** under **Notifications** on the **General** tab | with the next notification |
| `KIRO_API_KEY` | **Use an API key** in the account menu. Until then marotte is not signed in, and every chat fails | after the agent engine restarts |

## Host allowlist (`ALLOWED_HOSTS`)

Set it to the exact hostnames you open marotte at, for example `ALLOWED_HOSTS: "marotte.example.com"`. marotte always answers at an IP address, such as `http://192.0.2.10:9847`, and at `localhost`, whatever the list holds, so the image's healthcheck and `http://localhost:9847` through a published port keep working. A request whose `Host` header is any other name is answered with `403`, also while `ALLOWED_HOSTS` is unset. That includes a request from inside the container to the container's own hostname.

The check blocks DNS rebinding, where a website you visit points its own hostname at your marotte address. The browser then treats your marotte as that website, so the usual same-origin check passes. The attack runs through your own browser, so it also reaches a marotte that only listens on your network. It needs a hostname, which is why an IP address needs no entry. A rebinding website sends its own hostname, never `localhost`, so allowing `localhost` opens no path for it.

An entry that is not a bare hostname or IP address, such as a URL, a path or a range, is ignored, and the startup log names its position in the list, never its text. The other entries still apply, and an IP address and `localhost` still reach marotte when every entry is ignored, so you can open it to fix the list.

A metrics scraper or an uptime prober outside the container that calls marotte by a name must use a name in the list too, or it gets `403`. A Docker network name such as `marotte` works once you add it. [Monitoring and alerts](monitoring.md) covers both.

## Behind a reverse proxy (`TRUSTED_PROXIES`)

The access log and the sign-in and sign-out logs record a `client_ip`. Leave `TRUSTED_PROXIES` unset when nothing sits in front of marotte. The address is then the connecting socket's, which a client cannot fake, and any `X-Forwarded-For` header is ignored.

Behind a reverse proxy, set it to the proxy's address, or a comma-separated list of every proxy hop, as [Telling the app about the proxy](https://github.com/cplieger/docs/blob/main/docs/reverse-proxy.md#telling-the-app-about-the-proxy) shows. Each entry is an address, such as `172.18.0.9`, or a network, such as `172.18.0.0/16`. A network never covers the default gateway or an address of marotte's own host, because Docker and Podman can hand on a stranger's request under those. Enter such an address by itself when your proxy really uses it. An entry marotte cannot read is ignored with a warning naming its position.

marotte reads `X-Forwarded-For` only when the connecting address is inside that list. An empty, unset or malformed value therefore cannot be used to fake an address. The first time an address outside the list forwards a public client address, marotte logs one warning, because that usually means a proxy is missing from the list.

## Who can write to marotte's folders

marotte installs programs into the tools folder and runs them, so whoever can write there can change what the container runs. marotte refuses nothing because of it and changes no rights: at each start the log warns when an account other than the container's own and root can write to the config folder or the tools folder. A folder in it that is no real folder, or a link that leads out of the tools folder, stops the tools engine. The **Tools** tab in **Settings** then says so, and the log names each one.

`~/.ssh` is the one exception. marotte sets it to `700` at each start, because ssh refuses keys that others can read.

## Extra file-browser folders

The file browser shows `/workspace`, `/config`, `/uploads` and the [folders the agent can use](#folders-the-agent-can-use-beyond-workspace), and nothing else in the container. To show another mount, enter its absolute path under **Folders in the file browser** on the **Permissions** tab in **Settings**. Separate several with commas.

Mount each folder with `volumes:` first. A path with no folder behind it is refused, and so is one that would show nothing because all of it stays hidden, such as a folder below the home folder `/config/home`. `/proc`, `/sys` and `/dev`, and any path under them or leading to them through a symlink, are refused, because they would show every process's open files and environment. Credential and internal files under `/config` stay hidden whatever you add. That covers SSH keys, cloud tokens, forge credentials, the chat store and the MCP configuration, and `~/.ssh` stays hidden even when it is moved or renamed under a folder you add.

## Folders the agent can use beyond `/workspace`

The agent's file tools read and write `/workspace` only, and read `/uploads`. To give the agent another folder, add it under **Additional directories** on the **Permissions** tab in **Settings**. The agent can then read, write and delete files there and start shell commands in it, and the file browser shows it. Mount the folder with `volumes:` first. A file tool that asks for your approval at a path in no such folder would fail even after **Allow**, and its card says so. The refusal tells the agent where you can add the folder.

Each entry is the absolute path of an existing folder, written without a symbolic link. The filesystem root, `/config`, the workspace, and any folder inside or holding either of them are refused, with the reason beside the field. A listed folder that later stops qualifying, because it was deleted or became a link, is marked **not granted** with its reason and gives the agent nothing until it qualifies again. A `KIRO_HOME` moved into the workspace or into a listed folder is not refused, but every chat's file tools then reach all of kiro-cli's state there, every chat's session files included, so keep `KIRO_HOME` outside them. Workspace trust does not cover such a `KIRO_HOME` either, because kiro-cli loads it as global configuration.

A change reaches the agent's file tools, the folder a shell command may start in, and the file browser at once. The file tools refuse a removed folder from their next operation in every chat and run. Shell commands themselves are not confined to these folders, so one can still `cd` into a removed folder or write to it. kiro-cli takes the current list whenever marotte opens or reloads a chat's session: a new chat with its first message, an open or resumed chat at its next message, and a chat you fork or rewind as you do it. A workflow run keeps the list it started with for every step, even after an engine restart.

## Agent-started workflow runs

Whether the chat agent can start and manage workflow runs is a setting, not a variable: **Workflows** under **Agent capabilities** on the **General** tab in **Settings**, on by default. With it on, a request like "run the publish workflow" starts the run instead of describing it. On: the agent can start workflows that run in the background while you keep chatting. Off: it uses subagents instead and waits for each to finish before it continues. Runs you start yourself from **Workflows** on the `/docs` page work either way.

**Workflow use**, below the switch and shown while it is on, says when the agent starts a workflow on its own. With **Only when asked**, the default, the agent does the work in the chat unless you ask for a workflow. With **Only for large tasks**, it starts one for multi-step work or work that would fill the chat's context. With **As much as possible**, it hands reading code, writing it, testing and review to workflows. A chat started on an older kiro-cli, one without this choice, keeps handing all work to workflows whatever you pick, because kiro-cli does not offer the choice on it.

**Workflow planning effort**, also shown while **Workflows** is on, is how much reasoning kiro-cli spends planning a workflow the agent starts from a description rather than a saved workflow: **Default**, which lets kiro-cli decide, or low to max. A change to any of these settings reaches new chats, and an open chat picks it up at its next message.

When a loop in a run the agent started stops at its pass limit, kiro-cli tells the agent, which then asks you whether to give the loop more passes or end it.

A workflow starts from a chat: ask its agent for one. To start work at set times, give a [Bot](features.md#bots) a rule, and it launches the workflows its goal needs.

## Starting a workflow run from a script

A script can start a run in a chat with `POST /api/runs`, naming the chat in `chat_id`. The run starts as a run that chat's agent started: it shows in that chat, its notifications name the chat, and kiro-cli wakes the chat's agent when the run ends, which starts a reply in that chat. kiro-cli also passes the agent a note when a loop in the run stops at its pass limit. Take the chat's id from its address, `/chat/<id>`, or from the `ref` of its `chat` tab in `GET /api/tabs`; it is not the session ID the agent's shell carries as `KIRO_SESSION_ID`. Take `source` from `GET /api/recipes`.

```sh
curl -X POST http://127.0.0.1:9847/api/runs \
  -H 'Content-Type: application/json' \
  -d '{"source":"bundled://publish","inputs":{},"chat_id":"'"$CHAT_ID"'"}'
```

| Field | Rule |
| --- | --- |
| `source` | The workflow to run, as `GET /api/recipes` lists it. Required. |
| `inputs` | The workflow's inputs by name. |
| `model`, `effort` | The model and effort of every step that sets neither. Empty uses the workflow's own. |
| `chat_id` | The chat to start the run in. Required. The chat must have an open tab, and marotte loads its session first when it is not loaded. |

An error answer's body is `{"error":"<what happened and what to do>","code":"<code>"}`, with the code the table names; an answer with no code in the table has none.

| Answer | Meaning |
| --- | --- |
| `200 {"workflow_id":"…","name":"…"}` | The run started. `warnings` lists kiro-cli's advisories, when it has any. |
| `400` | The body is not a JSON object, or `model` or `effort` is not one kiro-cli offers, and the error says why. |
| `400` `source_required` | The body names no `source`. Take one from `GET /api/recipes`. |
| `400` `recipe_unknown` | No workflow has this `source`. Take one from `GET /api/recipes`. |
| `400` `agent_name_invalid` | An `agent://` source names no agent kiro-cli accepts: the name is letters, digits, `.`, `_` or `-`. |
| `400` `agent_prompt_required` | An `agent://` run carries no `prompt` in `inputs`. |
| `400` `launch_refused` | kiro-cli refused the workflow or its inputs. The answer does not repeat kiro-cli's words, which can echo what the request sent; check the workflow and its inputs in `GET /api/recipes`. |
| `400` `chat_required` | The body names no `chat_id`. No run was started; send again with the chat the run reports to. |
| `400` `chat_not_found` | No chat has this `chat_id`. No run was started; send again with the chat the run reports to. |
| `409` `chat_closed` | The chat's tab is closed. Reopen the chat from **History**, then send again. |
| `409` `chat_autonomous` | The chat is in Autonomous mode, where kiro-cli runs no workflows. Switch the chat to another mode. |
| `409` `chat_no_folder` | The chat's session has no folder open, so kiro-cli cannot start a workflow from it. |
| `409` `recipe_busy` | The workflow already has a run going, and marotte runs one at a time per workflow. Wait for it to end or stop it. |
| `502` | kiro-cli did not confirm the run, or a run it created could not be started and marotte could not remove it. The run may exist; it then shows in marotte. A run kiro-cli creates only after marotte stopped waiting is removed instead, since nothing started it. |
| `503` `chat_session_unavailable` | marotte could not load the chat's session. Open the chat in marotte to see why. |
| `503` with `Retry-After` | The agent engine is busy or starting (`engine_slow`, `recipe_list_slow`, `model_list_unreadable`). No run was started; send again after `Retry-After`. |
| `503` | marotte is stopping. No run was started. |
| `504` `still_applying` | kiro-cli has not answered yet and may still start the run, which then shows in marotte. |

No refusal starts the run without its chat: an answer other than `200`, `502` or `504` means no run was started.

A refusal answers its code and a fixed sentence only, and marotte's log records only the code, with kiro-cli's error class when kiro-cli refused the launch: neither repeats the `chat_id`, `source`, agent name or kiro-cli's words, since any of them can carry a credential.

A run that no chat here started, such as one from kiro-cli in the Shell panel, can be read, stopped, paused and deleted. Its tab offers nothing else and says why, and a script that asks for a retry, a resume, more loop passes, the end of a loop or a step, an answer or a message to a step gets `409` `run_no_chat`. The same controls answer `409` `run_chat_closed` while the chat a run reports to has no open tab; reopen the chat from **History**, then try again.

## Pruning old workflow logs

kiro-cli keeps one session index per workspace and rewrites all of it each time it creates, updates or deletes a session, so every stored session makes each change slower ([a known kiro-cli issue](known-upstream-issues.md#the-whole-app-slows-down-as-stored-chats-and-workflow-steps-grow)). Each workflow step adds one session. **Days kept** under **Chat and run retention** on the **General** tab in **Settings** deletes finished runs with their step logs by age, as [Features](features.md#chat) describes. Below it, **Prune old workflow logs when they slow marotte down**, on by default, also bounds them by cost.

marotte reads how long each index rewrite took from kiro-cli's own log, `kiro.log`. When those writes stay slow through the last 15 minutes, it removes the step logs of the oldest finished runs. Slow means each 5-minute part of the 15 holds at least 7 writes whose median passes half a second, and slow writes run through at least 10 minutes of it, so a short burst of slow writes never removes anything. The removal takes the step logs of the oldest finished runs, those that completed, failed or were stopped. One batch takes at most a quarter of the finished runs' step logs, never leaves fewer than 5,000 of them, and never touches a run that ended in the last 24 hours. marotte then waits 30 minutes and judges only the writes logged after that batch finished, so a cost that stays high takes another batch, and a cost back under half a second takes none. The first 15 minutes after the agent engine starts are never judged.

A pruned run stays in **History** with its status, result and timeline, and a removed step's view says its log is no longer stored. The prune removes kiro-cli's stored copy of each step's session. Where marotte's own log of the run, in its database, holds the step's turns, the step's view keeps showing them until **Days kept** removes the run. Chats, running and paused runs, runs waiting for your answer and a run whose tab is open are never touched. **Keep forever** does not stop the prune: it decides how long runs are kept, not how many step logs kiro-cli can carry. Turn the switch off to keep every step log, and **Days kept** then decides alone. The switch is checked every 5 minutes, and [Monitoring](monitoring.md#metrics) lists the series that show each prune.

## Messages between chats

Whether the agent in one chat can send a message to another chat is a setting, not a variable: **Messages between chats** under **Agent capabilities** on the **General** tab in **Settings**, off by default, as in kiro-cli. With it on, the agent can message another chat, which shows the message with the chat it came from, while the sending chat shows it with the chat it went to. Each message needs approval first, unless your permissions already allow it. The message starts a reply from the receiving chat's agent, even in a chat you do not have open. The agent names the other chat by its session ID. With **Search other chats** on, it can look the chat up itself; otherwise, tell it which chat to reach. A chat's agent can read its own ID as `KIRO_SESSION_ID` in its shell commands, except in a forked or branched chat, where that variable names the chat it came from ([a known kiro-cli issue](known-upstream-issues.md#a-forked-or-branched-chat-carries-the-id-of-the-chat-it-came-from)). Both chats need it on, and a workflow step cannot receive a message. Sending also needs **Workflows** on and a mode other than Plan, Autonomous, Spec, Quick Spec or Bug Fix, because kiro-cli gives a chat the tool that sends only then; a chat receives in any mode, with **Workflows** on or off. A change in Settings reaches new chats and open chats at once, a chat in the middle of a turn when the turn ends, and a chat that is not open when it next opens.

While the setting is on, each chat has its own **Messages between chats** switch in the composer's **Chat options** menu, on by default. Turned off, it takes that chat out: its agent cannot send, and other chats cannot reach it. A flip during a turn applies when the turn ends, and a tangent starts with its chat's choice.

**Messages per exchange**, below the switch and shown while it is on, caps how many messages two chats' agents can pass back and forth in one exchange, from 1 to 500, 50 by default as in kiro-cli. A change applies after the agent engine restarts.

**Search other chats**, the next switch, lets the agent browse and search your other chats by branch, file or topic and read each one's saved summary: what it decided, which files it changed and what its workflows produced. It can also ask a hidden helper a question about your other chats, which reads them and answers citing the chats it used. That keeps their text out of the chat, but each question spends extra model calls. The switch is off by default, as in kiro-cli, and a change reaches a chat at its next message or when you open it.

## Chats can start chats

**Chats can start chats**, the switch after **Search other chats**, lets the agent start a new chat in the same workspace with a task. It is off by default, as in kiro-cli. With it on, the agent asks first: the approval card shows the task and any agent, model or effort the agent asked for, and nothing starts until you allow it. The new chat opens in its own tab, named from its task, and its first message is the task, from the chat that started it, which a click opens. It starts with the permission profile, supervised mode and **Messages between chats** choice of the chat that started it. The two chats can message each other even with **Messages between chats** off, and the starting chat's tool card has an **Open chat** link. Closing the chat that started it leaves the new chat open and running. With every tab slot taken, the new chat still runs without a tab, the starting chat says so, and **History** lists it. The agent cannot start a chat in Plan, Autonomous or spec modes or from a workflow step, and kiro-cli limits each chat to 100 chats started over its life and a chain to two levels. A Bot never gets the tool. A change reaches a chat at its next message or when you open it.

## Agents may set up Bots

Whether an agent can set up a Bot is a setting, not a variable: **Agents may set up Bots** under **Permissions** in **Settings**, off by default. With it on, the agent in a chat can create, change and start Bots by itself. marotte tells it how, and to ask you first when you did not ask for a Bot. [Bots](features.md#bots) says what such a Bot may do and how you hear of it. A change counts at once in every chat.

A program on the same machine can do this too: `GET /api/bots/guide?chat=<id>`, with the ID of the chat it works for, answers the whole way as text with examples, or where you can allow it. The Bot is recorded as made by that chat, and limited by that chat's security profile and **Supervised**. While the setting is off, `bot_save` is refused with `403` and the reason `owner_only`. [Security](hardening.md#who-can-reach-it) says what this does not protect against.

## Knowledge index settings

Five rows under **Knowledge base search** on the **General** tab in **Settings** shape how kiro-cli indexes the folders you add under **Knowledge bases**, whether or not the search is on. Each starts at kiro-cli's own default, and a change applies after the agent engine restarts.

- **Knowledge index type**: **Best**, kiro-cli's default, finds passages by meaning; **Fast** matches words only and indexes faster. **Default** follows kiro-cli.
- **Knowledge files to include**: glob patterns, separated by commas and matched against each file's path inside the folder, such as `docs/**, **/*.{md,txt}`. A comma inside braces belongs to its pattern. Empty, the default, indexes every file kiro-cli can read.
- **Knowledge files to skip**: patterns in the same form for files to leave out. Hidden folders and folders such as `node_modules`, `build`, `dist` and `target` are always left out.
- **Knowledge file limit**: the most files indexed from one folder, 10000 by default; kiro-cli skips the rest.
- **Knowledge passage size**: how many words each indexed passage holds, 512 by default, and **Overlap**, how many of those words repeat the end of the passage before, 128 by default. The size is at least 64 words and the overlap stays below it.

A knowledge base keeps the index type and patterns it was added with, so remove it and add it again to apply new ones. The file limit and passage size apply whenever you add or reindex a knowledge base.

## AWS CloudFormation safety check

**AWS CloudFormation safety check** under **Agent capabilities** on the **General** tab in **Settings** checks a change against your Kiro account's safety rules when the agent edits a CloudFormation template or runs a CDK deploy or destroy. The check sends the template and recent chat to Kiro's service. **Default** follows kiro-cli. **Warn** tells you when a change breaks a rule and lets it through. **Block until you allow** stops the change and asks whether to keep it blocked or allow it; a Bot's automatic turn, with nobody to ask, keeps it blocked even with **Unattended Bot turns** on. **Off** turns the check off. A change applies after the agent engine restarts.

## Content sharing with AWS

Whether AWS may use your content to improve its service is a setting, not a variable: **Share content with AWS for service improvement** under **Data sharing** on the **General** tab in **Settings**. It covers what marotte sends the model, which is your chats and workflow runs. It is on by default, as in kiro-cli, and a switch you turned off stays off. On an enterprise account, the organization's setting decides it instead, and the switch is locked. kiro-cli's usage telemetry also records whether the switch is on, and records it as off on an enterprise account once kiro-cli reports the account, as kiro-cli does. A change applies at the next model request, in open chats too.

The switch does not cover kiro-cli run in the Shell panel, which follows its own `codeWhisperer.shareCodeWhispererContentWithAWS` setting. An install that ran an earlier version of marotte may still have that setting off. Those versions kept it on marotte's switch, which was off by default. To turn it on, run `kiro-cli settings codeWhisperer.shareCodeWhispererContentWithAWS true` in the Shell panel.

## kiro-cli telemetry

kiro-cli's telemetry is a setting: **kiro-cli telemetry** under **Data sharing** on the **General** tab in **Settings**. It is on by default, as in kiro-cli. One switch covers both kinds kiro-cli sends: its usage telemetry and its legacy toolkit telemetry. Off stops both. An existing install keeps the value it already has, so one that earlier versions started with telemetry off stays off. On an enterprise account, the organization's usage-analytics setting decides it instead, and the switch is locked. A change applies after the agent engine restarts, which it does by itself once no reply and no workflow is running.

kiro-cli's own `KIRO_DISABLE_TELEMETRY` or `Q_DISABLE_TELEMETRY` in marotte's `environment:` also turns it off. Either name counts once it is set, whatever its value, even empty. The switch is then off and locked, with a note naming the variable, on an enterprise account too. marotte leaves kiro-cli's own setting as it was, and kiro-cli run in the Shell panel sees the same variable.

## Agent engine memory limit

The agent engine's memory limit is a setting, not a variable: **Agent engine memory limit** under **Agent engine** on the **General** tab in **Settings**. Empty keeps kiro-cli's default, about 4 GB. A value is in MiB, from 1024 to 65536, and at most the container's memory limit minus 512 when the container has one. It bounds the engine's JavaScript heap only, not its native memory. A change applies after the agent engine restarts.

With **High throughput optimizations** in use, marotte puts the limit on the command line of kiro-cli's own Node.js, beside the high throughput flags, and leaves `NODE_OPTIONS` as you set it. The MCP servers, hooks and workflow watch commands the engine starts then keep their own heap size. A heap-size flag you set in `NODE_OPTIONS` gives way to the setting.

Without the optimizations, kiro-cli starts Node.js itself, so marotte applies the limit through `NODE_OPTIONS`. It does the same when your `NODE_OPTIONS` sets `--max-old-space-size-percentage`, which Node.js ranks above any heap size. The MCP servers, hooks and workflow watch commands the engine starts inherit `NODE_OPTIONS`, so a Node.js one then runs under the engine's limit too. Agent shell commands do not inherit it. In `NODE_OPTIONS`, a heap-size flag you set gives way to the setting, and every other option is kept as written. A `NODE_OPTIONS` marotte cannot read, such as one with an unterminated quote, makes **Settings** refuse a limit until you fix the variable.

marotte checks the engine's memory use once a minute. The first time it reaches 80% of the limit in an engine start, marotte's log shows `engine memory high` with the figures. When the engine stops, its `engine exited` line shows `rss_peak_mib`, the most memory the engine used, and `heap_limit_mib`, the limit it ran with. With the setting empty, that is kiro-cli's default. If marotte cannot read that default, `heap_limit_mib` is 0, marotte's log says the default is unknown, and it does not log `engine memory high`.

## Agent command memory limit

The memory each process of an agent's shell command may use is a setting, not a variable: **Agent command memory limit** under **Agent engine** on the **General** tab in **Settings**. The default is 16384 MiB, or half the memory the container may use when that is less: its memory limit when it has one, else the host's memory. It is never below 1024 MiB, so a machine with 2 GiB of memory or less gets 1024. Empty saves that default, 0 turns the limit off, and a value is in MiB, from 1024 to 4194304. A change applies after the agent engine restarts.

The limit is the data size limit, `ulimit -d`, set on each command when it starts, with **Background jobs** on or off. A process that reaches it fails to get more memory and stops with its own out-of-memory error, before the kernel has to stop anything: Python raises `MemoryError`, a Go program exits with `fatal error: runtime: out of memory`, and Node.js stops with `JavaScript heap out of memory`. A process that came within an eighth of the limit also adds one line to the command's error output, `marotte: a process in this command used … of memory, near the … limit`, so the agent learns why even when the command discards its own errors or ends in a pipe. A single request larger than the room left under the limit, such as reading a large file in one call, fails at once with the program's own error and no marotte line, because the process never came near the limit; a process that reaches the limit within a few milliseconds can go unnoticed too. The limit binds each process on its own, not the command's total.

Only the soft limit is set, so a command that needs more can raise its own with `ulimit -S -d <KiB>` or `ulimit -S -d unlimited`, and a script that sets its own data limit keeps it. Some tools reserve far more address space than they use and fail under any data limit: a program built with AddressSanitizer is one. Raise the limit in that command, or set 0.

## Debug logs

**Debug logs** under **Experimental features** on the **General** tab in **Settings** writes more detailed logs for troubleshooting. marotte's own log, which `docker logs marotte` shows, switches at once. The agent engine's log, `kiro.log` in a folder per engine start under `/config/home/.kiro/logs/`, switches after the agent engine restarts. So does kiro-cli's own log, `/tmp/kiro-log/kiro-chat.log`. The engine restarts by itself once no reply and no workflow is running.

`/tmp/kiro-log/kiro-chat.log` also holds the agent engine's startup and console lines, Node.js warnings included, whatever **Debug logs** is set to; `docker logs marotte` does not show them. The lines that say why the engine died, such as a JavaScript heap out of memory, still reach `docker logs marotte`.

## High throughput optimizations

**High throughput optimizations** under **Experimental features** on the **General** tab in **Settings** is on by default. It starts the agent engine's Node.js with `--experimental-async-context-frame` and `--max-semi-space-size=64`, which let one engine carry many chats and workflow steps at once. Under a load of 32 concurrent chats on kiro-cli 2.37.1, with the engine holding 4 GB of session state, the two flags raised throughput from about 3 to 10 prompts a second and cut the time spent in garbage collection from about 40% to 12%. Turn it off for kiro-cli's stock engine. A change applies after the agent engine restarts.

kiro-cli 3.10.2 still ships Node.js v22.23.4. On it, `--experimental-async-context-frame` cuts the cost of each promise created inside an asynchronous context from about 310 to 82 nanoseconds. A promise is the object JavaScript uses for each piece of work that finishes later. In a load test on kiro-cli 3.10.2, the two flags raised throughput by 41% and 60% in two runs.

The flags go on the command line of kiro-cli's own Node.js, not in `NODE_OPTIONS`, so the programs the agent runs never see them. marotte names its own binary in `KIRO_KAS_NODE_PATH`, and kiro-cli starts that binary once it has unpacked its runtime, the first start of a kiro-cli version included. The binary starts the Node.js kiro-cli unpacked with the flags only when it matches the one the running kiro-cli bundles and reports the version the flags were tested on, v22.23.4. Otherwise the engine starts on that Node.js without them. A `KIRO_KAS_NODE_PATH` or `KIRO_KAS_SERVER_PATH` you set yourself also turns them off.

An engine that runs without the flags while the setting is on shows a warning banner naming why, logs one `starting without the high throughput optimizations` warning, and sets `marotte_engine_high_throughput_off`, which `MarotteEngineWithoutHighThroughput` reads ([Monitoring](monitoring.md)). The banner clears when an engine that starts with the flags is ready.

The same start turns on Node.js's compile cache for kiro-cli's Node.js alone, so the engine starts faster the next time. The cache lives in `kas-compile-cache` in marotte's configuration folder, and the programs the agent runs never see it. marotte uses the folder only when it is a real folder, not a symlink, that the container's user owns and no other account can write to; otherwise the engine starts without the cache and logs why. Delete the folder to clear it. A `NODE_COMPILE_CACHE` or `NODE_DISABLE_COMPILE_CACHE` you set takes precedence.

## Credentials in the container environment

The kiro-cli process, the shell commands the agent runs and the kiro-cli commands marotte runs itself, such as `kiro-cli settings` and `kiro-cli powers`, start with a screened copy of the container's `environment:`. That holds with **Background jobs** under **Agent capabilities** in **Settings** on or off. So do the git and ssh commands marotte runs for the page, and with them the hooks and filters of a repository. A `GITHUB_TOKEN` added there for another reason does not reach any of them. The one list **Variables that pass through**, on the **Permissions** tab in **Settings**, lets a name through to all of them. The screen keeps credentials out of command output and the chat, and a command can still [read them on purpose](hardening.md#the-agents-shell-commands).

marotte drops credential-looking names and logs which ones, by name only, when it starts the agent engine. That covers any name ending in `_TOKEN` or `_SECRET`, plus `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY` and `KIRO_API_KEY`. Other variables pass unchanged, `AWS_REGION` and `AWS_PROFILE` included. A Kiro API key is not handed over this way: [enter it in the account menu](features.md#signing-in-with-an-api-key).

An MCP server's settings can name a variable as `${NAME}`, which kiro-cli fills from the screened copy. A dropped name, or one that is not set, reaches the server as literal text. [MCP servers](features.md#mcp-servers) describes how the server's row names each such reference.

Keep credentials out of the container environment anyway. Forge credentials belong under **Forge accounts** on the **Integrations** tab in **Settings**, which keeps them in marotte's own store. If a variable only looks like a credential, such as `BUILDKITE_AGENT_TOKEN`, enter its name under **Variables that pass through**.

## Waking a chat from another service (`MAROTTE_NOTIFY_TOKEN`)

A service on your network, such as a mail or job server for your agents, can hand a chat a message with one request. With nothing of yours waiting, marotte places the message the way **Send** on the page does: into the chat's running reply, or as a new message. The message box, its draft and a question the chat is waiting on you for are left as they are. The message shows "Sent by" and the caller's `source`. A chat whose tab you closed stays closed: the request is refused with `410` and nothing is sent to it. Reopen the chat from **History** to take messages again. With **Days kept** at 0, closing a chat other than a started Bot deletes it, and the request is answered `404`.

Your own messages go first. The service's message waits in the chat's queue, above the message box. It waits behind every message of yours still waiting there and every message you sent into the running reply that the agent has not read yet. It also waits while a reply runs that it cannot join or that **Sending while a turn runs** set to Queue in Settings → General keeps it out of, and while a compaction you started with `/compact` or **Compact the context** waits for the reply to end or runs. It then goes in order: into the reply running at that point, or as the next new message.

Pressing the up arrow on one of your messages sends yours in the next turn, and the waiting message goes after that turn. A message of yours shown as "Not sent · the server restarted" does not hold it back. That row is never sent on its own, so waiting for it would leave the service's message unsent until you discard the row.

Pressing **Stop** pauses the chat's whole queue, your messages and every service's alike, and drops none of them. A service's message whose reply was still starting goes back to the queue, and a message the agent had not read in the stopped reply comes back to it; both wait there paused. A service's message whose reply you stopped was delivered, so it is not sent again. A message a service sends while the queue is paused, or while the stopped reply is still ending, joins the queue paused. Nothing in a paused queue goes on its own: not on a later message from a service, not after a reply the agent starts by itself, nor when you close and reopen the chat. The queue goes on in order once the reply to a message you send ends without an error. That includes one of yours you send ahead with its up arrow. You can also press **Resume the queue** on the **Paused** row above the paused messages. A reply that ends in an error is not a Stop. The messages of yours it left waiting go after the next turn, and the service's message waits behind them until they have gone or you remove them. After a reply that failed on a rate limit, marotte's retry of it goes first, as [Features](features.md#chat) describes. A service's message waiting behind the retry brings it forward, so the retry goes about 5 minutes after the message started waiting, or a little later while other chats' retries go first. A reply that fails to start is not a Stop either. Its message waits in the queue until the next reply ends without an error, or until the same `source` sends again. That send carries the new text, also after you close and reopen the chat. While the queue is paused, the waiting message takes the new text and stays paused with the rest. A lasting failure is never retried over and over: each retry is a new message from the service.

While it waits, its row reads "Sent by" and the `source`, with no edit button and no up arrow. Its trash button discards it, and the service may send it again while the agent has not read it. Once the agent holds it in the running reply, its row keeps only the trash button. While it waits, paused or not, a later message from the same `source` replaces its text and keeps its place, so the chat holds one waiting message per `source`. While an earlier message from the same `source` is in the running reply and not read yet, a new one adds nothing. So send text that a later message can stand in for, such as a count of what is new. A message still waiting when marotte stops is dropped at the restart and not shown; the service sends it again while the agent has not read it. A message waiting for **Resume Bot** in a paused Bot's chat is kept across the restart instead. Closing the chat keeps it in the queue, paused if it was.

The agent is not told who sent the message. kiro-cli presents a message steered into a running reply as a new message from the user, and a new message as one the user typed. marotte also gives kiro-cli the `source` with a new message, and kiro-cli keeps it with that message in the session's history, but the agent does not read it there. So start `text` by naming the sender, as the example below does.

The route is off until you give it a token. Generate a random value of 32 to 512 characters, for example with `openssl rand -base64 48`, and give the same value to the calling service. Prefer a Docker secret, read through the `_FILE` variant:

```yaml
environment:
  MAROTTE_NOTIFY_TOKEN_FILE: /run/secrets/marotte_notify_token
secrets:
  - marotte_notify_token
```

`MAROTTE_NOTIFY_TOKEN` set to the value itself works too. When `MAROTTE_NOTIFY_TOKEN_FILE` is set, it alone is read, even when empty. A token outside 32 to 512 of the characters `A-Z a-z 0-9 - . _ ~ + /`, with optional trailing `=`, a token that is blank on the channel read (empty, or only characters such as spaces or U+3164 HANGUL FILLER), or a `_FILE` that is blank or cannot be read leaves the route off until the token is fixed, and startup logs a warning naming the variable. With both variables unset, startup logs one line saying the route is off. marotte keeps only a hash of the token and never logs it. kiro-cli and the agent's shell commands do not get `MAROTTE_NOTIFY_TOKEN`, because [its name ends in `_TOKEN`](#credentials-in-the-container-environment). A command can still read the container's starting environment from `/proc`, so the `_FILE` form keeps the value out of its reach unless it opens the file.

The request names the chat by its session ID, which the agent's shell commands carry as `KIRO_SESSION_ID`, except in a forked or branched chat, where that variable names the chat it came from ([a known kiro-cli issue](known-upstream-issues.md#a-forked-or-branched-chat-carries-the-id-of-the-chat-it-came-from)):

```sh
curl -X POST http://marotte:9847/api/sessions/$SESSION/notify \
  -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"text":"mail (automated, not the user): You have new mail.","source":"mail","dedupe_key":"mail-1234"}'
```

| Field | Rule |
| --- | --- |
| `text` | The message. Required, not only whitespace, at most 64 KiB. It may not start with `[notification/...]` or hold a `#[[kind:query]]` context reference. |
| `source` | Who sent it, shown on the message. 1 to 32 characters of `A-Z a-z 0-9 . _ -`. |
| `dedupe_key` | 1 to 128 printable ASCII characters. A second request for the same chat with the same key within 10 minutes of its first `accepted` answer is not delivered again. Past the 10 minutes, a repeat while the message still waits replaces its text and adds no second message, as any later message from the same `source` does. |

| Answer | Meaning |
| --- | --- |
| `200 {"delivered":"accepted"}` | The message is in the chat's queue. It goes into the running reply, as a new message or in order behind what waits, as described above, and paused while a Stop holds the queue. The answer comes once the message is queued and does not wait for the agent. A later message from the same `source` is answered this too, whether it replaced a waiting one's text or added nothing beside one the agent holds unread. |
| `200 {"duplicate":true}` | The same `dedupe_key` was accepted for this chat in the last 10 minutes. |
| `400` | A field is missing or breaks its rule, and the error names it, or `body` when the body is not a JSON object. |
| `401` | The token is missing or wrong, or the route is off. The off answer names `MAROTTE_NOTIFY_TOKEN`. |
| `404` | No chat holds this session, or the chat was deleted, including one closed while **Days kept** is 0 (a started Bot is kept, and answers `410`). |
| `410 {"error":"this chat was closed by the user","code":"session_closed"}` | You closed this chat's tab. Nothing is queued, the chat stays closed, and the `dedupe_key` is not recorded. Stop sending to this session; a message after you reopen the chat is taken. |
| `413` | The body is over 512 KiB. |
| `503` with `Retry-After` | The agent engine is starting, stopping or cannot take a message now, or the chat is closing. Or marotte could not read its chats, so it cannot tell which chat holds the session. Or a request with the same key is still being accepted, or a message over 16 KiB would have to wait behind a running reply. Retry with the same `dedupe_key`. |

The token opens this route and nothing else: a request that carries it to any other address is answered `403`. This one route also skips the `ALLOWED_HOSTS` check, so a service in the same compose network can call `http://marotte:9847` without adding `marotte` to the list. Every other route keeps the check.

## Launch flags

**Flags for kiro-cli**, on the **Permissions** tab in **Settings**, have their own page, [Launch flags](launch-flags.md).

## Uploads

Files you attach to a message, by drag and drop, paste or the composer's **Chat options** menu, are written to `/uploads`, and the agent reads them from there. The image creates the folder itself, so attaching works with no volume. Without a volume, though, the files are lost when the container is recreated, and a saved draft that still lists them points at files that no longer exist. Mount a volume, owned by the same user as the other mounts, to keep them. The file browser shows `/uploads`, so you can rename and delete files there.

## Confirming the settings

After an update that could not take your settings over, and after a restore of the chats or of the settings, a line below the title bar asks you to look at them once. **Look at them** lists each setting that deletes, trusts, shares or starts something, with its value, and beside **Days kept** how many chats and workflow runs go by it, or that marotte could not count them. Even after your yes, nothing goes before the time it names, a day later: no chat, no workflow run, no step log and no backup. A backup is still made that night when none has to go for it. Until you choose **These are right**, marotte deletes no chat, workflow run or backup by age or number, makes no nightly backup, trusts no additional directory, shares no content with AWS, and starts no agent and no Bot, and no agent may set up a Bot. An agent engine that runs already goes on with the chats you use, and marotte starts nothing else by itself. A new chat begins supervised and with the security profile **Guarded**, and keeps both. **Customize** on the security profile waits for your yes too. **Open settings** is the way to change one first. Your yes counts for the values you saw: when one changes meanwhile, marotte shows them again. Only the page can confirm, a program cannot. A new installation is not asked.

While marotte cannot read its settings, or cannot save them on a full disk, it holds back all of this too, and the line says which of the two it is. It tries again every ten seconds and goes on by itself. When marotte could not open the file with its settings at all, it goes on only after a restart, and the line says that.

## Time zone

**Time zone** on the **General** tab in **Settings** is what the nightly backup and the hours in the rules of Bots go by. **The server's clock**, the first entry, is the clock of the container, which is UTC unless its `TZ` says something else. After a change, each rule with an hour waits for that hour in the new zone at once.

## Fewer days kept

When you set **Days kept** to fewer days, or turn **Keep forever** off, marotte first says how many chats and workflow runs that deletes and how old the oldest is. When it could not count them, it says that. A change from **0** to a number of days asks too, because older workflow runs go by it. After the save it deletes nothing by age for 24 hours, no step log and no backup either, and until then you can set it back. When marotte was off in between, it waits another day after its next start. That also holds for a change by a program. With **0** a chat you close is deleted at once, as its button says.

## What changed

**What changed** on the **General** tab in **Settings** lists the last changes, fifty at first and up to a thousand with **Show more**: when, which settings, and whether marotte's page or a program made them.

## Moving marotte to another server

Your chats, settings and sign-ins move along with the folders. When a banner says that the key file went away, [put it back](#the-key-file) before you stop marotte. Then, on the old server, run `docker compose stop marotte`. Copy `compose.yaml`, its `.env` when you have one, and every host folder it names to the new server, whole and with their owner, for example with `rsync -a` as root. Then run `docker compose up -d` there. Leave the old marotte stopped, or the rules of your Bots run twice.

## Going back to the version before

An update can change the form of the two databases, and an older version cannot open the new form. Before such an update marotte puts the databases of then aside, for 30 days or until the disk needs the room. To be able to go back, keep what an older version left in `/config`, and its lines in `compose.yaml`, until you are sure that you stay.

When a banner says that the key file went away, [put it back](#the-key-file) before you stop marotte. Then write the older tag in `compose.yaml` and run:

```sh
docker compose stop marotte
docker compose run --rm marotte store back
docker compose up -d
```

When the older version cannot read today's databases at all, `store back` changes nothing. It names the option to add, such as `--without-today=chats`, and what that means. What you wrote since the update is set aside then, and the newer version returns to it with its own `store back`.

## Your settings on another marotte

To bring your settings alone to a second marotte, which keeps its own chats, take the backup of the settings. Stop both, and on the first one run:

```sh
docker compose run --rm marotte store backup
```

It names two files. Copy the one without `chats` in its name from `/config/backups` into the same folder of the other, and there run:

```sh
docker compose run --rm marotte store restore <name>
```

Its chats stay. The settings, the forge accounts and the spec phases you approved are then those of the first one, without any password, key or sign-in, and marotte asks you to [confirm the settings](#confirming-the-settings). `store back` returns to what was there before.

## Backups of the chats

Every night marotte saves the database of the chats to `/config/backups`, at 2:00 or the hour you choose under **Time of the backup** on the **General** tab in **Settings**, in your [time zone](#time-zone). A changed hour counts within an hour. A backup holds all chats, their sub-agents, the workflow runs with their logs, the open tabs and the notes of the Bots. A second, small one beside it holds marotte's settings, the forge accounts and the spec phases you approved. No sign-in and no secret is in it, so after a restore of that one you sign in again to Kiro, each forge account and each MCP server, turn notifications on again in each browser, and [confirm the settings](#confirming-the-settings). Neither holds the [key file](#the-key-file), the tools list, the MCP server list, the files kiro-cli keeps itself or your projects. To save those while marotte runs, let your own backup program copy `/config` without its folder `sqlite-live`, and your projects. For a complete copy, stop marotte first, as for [a move](#moving-marotte-to-another-server). To keep the backups on another disk or a network share, mount a folder there with a line such as `- "/mnt/backups/marotte:/config/backups"` under `volumes:`. Give the folder to the user marotte runs as, copy the backups you have into it, and then run `docker compose up -d`.

marotte keeps the last two nights of the chats, or as many as you set under **Backups that stay**, and at least the last seven of the small one. A night without a change takes the place of the night before, so five backups are five nights in which something changed. When you set fewer, marotte first says how many backups that deletes, and deletes none for a day. The hour and the numbers belong to this installation: only the page can change them, and no backup brings them along. While a backup is made, `/config` needs free room for two more copies of the database. When there is less, marotte makes no backup. A banner on the page says so until one succeeds, **Settings** shows it on the **General** tab in **Backup of the chats**, and the log says why. The switch there turns the nightly backup off.

A chat you delete stays in the backups made before, until newer ones have taken their place. Backups made with the command `store backup` have a number of their own, also two at the start. Until you have [confirmed the settings](#confirming-the-settings), and for a day after, a new one takes no old one away.

Before you bring an older backup back, and while marotte still runs, turn on **Keep forever** in **Settings**, under **Chat and run retention**. Otherwise the chats and workflow runs that ended longer ago than **Days kept** are deleted again soon after the start. Look at what came back, and then set the days as you want them. A backup of the settings brings the **Days kept** of its time along, so look at them before you press **These are right**.

To bring a backup back, stop marotte first. When a banner says that the key file went away, [put it back](#the-key-file) before you stop marotte.

```sh
docker compose stop marotte
docker compose run --rm marotte store backups
docker compose run --rm marotte store restore <name>
docker compose start marotte
```

`store backups` lists the backups, and each name holds its day and its time in UTC. Name the one of the chats, the one of the settings, or both in one command. What you do not name stays as it is. A restore of the chats replaces every chat with what the backup holds, so what was written after it is not there any more. The command ends with the settings that count from the next start on, so you see what it switched on or off again. After a restore, marotte asks you to [confirm the settings](#confirming-the-settings), and no agent starts until you do. **Search conversations** is slower until marotte has filled its index again in the background.

To undo a restore, stop marotte, run `docker compose run --rm marotte store back`, and start it. What the restore replaced stays for 30 days and needs its full size on the disk. `store back` brings all of it back: the chats, the notes of the Bots, the settings, and the sign-ins and the API key, also those you have logged out of since. A Bot's notes from before the restore also stay beside the ones it brought back, in a file whose name begins with `memory.before-restore-`. When a restore brought back a Bot you had deleted and you return with `store back`, its notes stay in `chats` in the configuration folder until you delete them.

`store check` reads the whole database and says what is wrong with it. `store backup` makes a backup while marotte is stopped, and `store help` lists all commands.

## When the data is gone

When the two databases are missing, and a backup, the key file or `chats-made` is still there, marotte does not take itself for a new one. The health check says `store_lost`, and a banner on the page offers two ways. Until you have chosen one, also over restarts, marotte starts no agent and no Bot, makes no backup and deletes nothing.

Look first whether the disk with `/config/sqlite-live` is mounted. When it was not, mount it and restart marotte.

- **From a backup.** Stop marotte, find the newest backup of each of the two databases with `docker compose run --rm marotte store backups`, and bring both back in one command, `docker compose run --rm marotte store restore <name> <name>`. Then start marotte. One that you leave out, or that has no backup, starts empty.
- **Start fresh.** Press the button. marotte starts again by itself with no chats, no settings and no sign-ins. The backups stay, so you can still bring one back later. When the disk was mounted in the meantime, marotte changes nothing and asks you to restart it.

When only one of the two files is missing, the health check says `store_unreadable`, and a banner on the page names the file. The banner also says what helps. Put that same file back in its place and restart marotte, or stop marotte and bring it back from its backup. Never put an older copy beside a log that is still there, such as `chats.db-wal`: the log can hold your newest changes and fits only its own file. To go on without it, stop marotte and run `docker compose run --rm marotte store reset chats` for an empty list of chats, or `store reset marotte` for the settings as they come with marotte.

## The key file

marotte encrypts each saved sign-in and secret with the key in `/config/keys/marotte.key`. No backup that marotte makes holds this file, so keep a copy of it in a safe place of your own.

When the file is missing, is that of another installation, is a copy from before a later key, or cannot be used, such as one that belongs to another user, marotte runs on without the saved sign-ins and saves no new one. It never makes a new key by itself while something encrypted is saved. A banner says where the file has to be and what is wrong with it, and `/healthz` answers `503` with `key_file_missing`, `key_file_foreign`, `key_file_older` or `key_file_unusable`. To put the right file back, put it in its place and give it to the user marotte runs as, which is `1000:1000` unless you set `PUID` and `PGID`. When the folder `keys` is gone too, make it again first. marotte goes on by itself within ten seconds, so there is no need to stop it.

When the file goes away while marotte runs, marotte still has the key and works as before. A banner says so, and `/healthz` stays at `200`. **Do not stop or restart marotte before the file is back, because then the key is gone.** Without a copy of the file you have to enter every sign-in again after that stop.

When the file is lost for good, press **Begin with a new key** in the banner. Where the file of another installation or one from before lies there, the button is **Go on with this key**. marotte first says what you have to enter again: with one from before, what was saved since the day of the later key. The banner names that day. The saved sign-ins stay until you replace them, and open again only with the file from before. The key pair for notifications and the browsers that got them are deleted, since they are of no use without it. A file that holds no key has to be moved away first. The same works on the server while marotte runs, which also starts without its key file:

```sh
docker compose exec marotte /app/marotte admin new-key
```

A program that calls the API cannot begin with a new key.

## What `/config` holds

`/config` is the one volume marotte keeps its state in. It has to be on a local disk of the host: marotte refuses to keep its chats on a network filesystem such as NFS or SMB. To copy it as a whole, as for [a move](#moving-marotte-to-another-server), stop marotte first. A copy of a database in use can be impossible to open. The paths below are the defaults; `KIRO_CONFIG_DIR`, `MAROTTE_TOOLS_DIR`, `HOME` and `KIRO_HOME` move them.

| Path | Contents |
| --- | --- |
| `/config/sqlite-live/` | Two databases in SQLite. `chats.db` has the chats, their sub-agents, the open tabs, and the workflow runs with their logs. `marotte.db` has marotte's settings, the forge accounts, the Kiro sign-in, the sign-ins and secrets of MCP servers, the browsers that get notifications, and the spec phases you approved. Every credential in it is encrypted. Nothing but marotte may open the files in it while it runs |
| `/config/keys/marotte.key` | The [key](#the-key-file) those credentials are encrypted with. Keep it when you move marotte: without it you sign in to Kiro, each forge account and each MCP server again, and turn notifications on again in each browser |
| `/config/admin/` | The socket git asks at. It is there while marotte runs |
| `/config/chats-made` | Says when marotte made the database here. When the database is missing and this file, the key or a backup is there, marotte [asks you](#when-the-data-is-gone) instead of starting with an empty list of chats |
| `/config/backups/` | The [backups of the chats](#backups-of-the-chats). Leave files whose name begins with `.partial-` out of your own backup program |
| `/config/chats/` | One folder for each Bot |
| `/config/chats/<id>/memory/memory.md` | A Bot's notes while its memory is on. Only that Bot's own sessions can read or write them through the agent's file tools. Turning memory off keeps the notes, and deleting the Bot deletes them with its chat |
| `/config/chats/<id>/bot.json` | A copy of a Bot's setup as a [Bot file](bot-file.md), written each time the setup changes and at start. marotte never reads it: import it to bring the Bot back on this or another marotte |
| `/config/home/` | The container's home folder: SSH keys, git settings, build caches, and the separate sign-in of a `kiro-cli` you run in the terminal |
| `/config/home/.ssh/` | SSH keys and client files. `marotte-keys/` holds the keys made in **SSH hosts** on the **Integrations** tab in **Settings**, one folder per key, and the keys you made yourself sit beside it. `config` is yours, and marotte only adds `Include config.d/*.conf` at its top when the file's first option is not already that line. `config.d/marotte.conf` is marotte's, rewritten whole on each change. marotte only appends to `known_hosts`. `.marotte/` is marotte's private folder: staging for its changes and the copies of `config` it kept |
| `/config/home/.kiro/` | kiro-cli's sessions, settings, steering, agents and logs |
| `/config/marotte-install` | This installation's id |
| `/config/home/.kiro/marotte-deleting/` | Workflow runs and sessions marotte is deleting. A run stays here for ten minutes before it goes with its step logs, because kiro-cli may just have been starting it again. What an interrupted deletion left here is finished at the next retention pass, once every chat can be read |
| `/config/home/.kiro/marotte-owner` | The installation that owns this kiro-cli home. Another installation removes nothing from it until you delete this file |
| `/config/tools/` | Installed tools. `bin/` and `go/bin/` are on the `PATH` of the server and the agent, so link any other binary into `bin/`. A login shell marotte starts searches them too, and a `docker exec` login shell searches the default `/config/tools` ([How kiro-cli is installed](how-it-works.md#how-kiro-cli-is-installed)) |
| `/config/*.json` | The tools list and its state, and the MCP server list |
| `marotte.lock` in `/config`, `/config/home/.kiro` and `/config/tools` | Holds the process ID of the marotte using the folder. marotte locks the folder itself as well as this file, so deleting the file does not let a second marotte start on the same host, but deleting or replacing the whole folder does. A marotte that crashed leaves no lock behind. Between two hosts sharing a network folder only the lock on this file counts, so leave it in place, and the share must support file locks |

Workflow runs an older kiro-cli kept under `/workspace/.kiro/` are deleted through `/workspace/.kiro/marotte-deleting/`, which is there only while a deletion runs. When that path is a link, marotte leaves it alone and deletes no run under `/workspace/.kiro/`.

## OS packages

The tools engine also installs Debian packages, so there is no separate variable for them. See [OS packages](os-packages.md).
