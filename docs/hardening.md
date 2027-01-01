# Security

This page is for anyone deciding where to run marotte and who can reach it. It covers access, workspace trust, the user the container runs as, a read-only root, tool installs, MCP app views, what marotte sends out, and how kiro-cli is installed.

## Who can reach it

marotte has no login of its own. Anyone who can reach port 9847 (or the port `LISTEN_ADDR` names) can use the agent, which runs commands and reads and writes files under `/workspace` and any [additional directory](configuration.md#folders-the-agent-can-use-beyond-workspace) you add. They can also use the Kiro sign-in marotte keeps in `/config`. Keep the port on your private network, or put marotte behind a [reverse proxy](https://github.com/cplieger/docs/blob/main/docs/reverse-proxy.md) that asks for a login. Caddy forward-auth, oauth2-proxy and Authentik all work. Doing both is better.

Signing in on the page gives the agent your Kiro account. That is the agent's identity, and it does not protect marotte itself. marotte keeps the sign-in encrypted in `/config/sqlite-live/marotte.db`, and the key to it in `/config/keys/marotte.key`. Only the container's user may read or write the two. The agent's shell commands run as that user, so [they can read both](#the-agents-shell-commands). A backup has neither the credentials nor the key. An installation that ran an earlier version can still have `signin.json`, `mcp-secrets.json`, `vapid-keys.json`, `push-subs.json`, `forge-connections.json` and the folder `forge-store` in `/config`. They can hold credentials that are not encrypted, and marotte no longer reads them. Delete them, and leave them out of your own backups. It never reads the sign-in of a `kiro-cli` you run in the terminal.

MCP sign-ins are kept in the same way: each server's OAuth client and tokens, a confidential client's secret, and the organization sign-in's ID token and refresh token. Signing out on the **Organization sign-in** card, removing the provider or changing its issuer, client ID or endpoints removes the organization sign-in from the database. Removing or changing the provider also restarts the agent engine, so a sign-in the running engine began with the previous provider is never saved for the new one. If the database or the key cannot be read at start, MCP sign-ins are not saved, and until a start can read them the organization provider cannot be set up, changed or removed, so a previous provider's sign-in is never left beside a new provider. A server or provider address may not hold a user name or password. One saved before that rule is shown as `***`, and saving it asks for the address again. The settings pages also show the value of a query parameter named like a credential (`access_token`, `api_key`, `client_secret`) as `***`; saving the page unchanged keeps the stored value. A hidden header or variable is kept only while the server still sends it to the same place: a remote server's address keeps its scheme and host, a local server keeps its command and its arguments, an organization registry server keeps its catalog entry, and a local or registry server keeps every other variable. Any other change asks for the hidden value again.

The metrics page at `/metrics` answers with no login. It shows whether the agent engine is ready and how much memory it uses, and counts failed prompts by class. It also counts the outcomes of the permission requests marotte answered in automatic Bot turns. It shows no chat text, workflow name, path, command or credential. Behind a login proxy, exempt `/metrics` there, or scrape the container only from a network you already trust with the agent. [Monitoring and alerts](monitoring.md) lists every series.

List in `ALLOWED_HOSTS` every hostname you open marotte at, and set `TRUSTED_PROXIES` when a proxy sits in front. [Configuration](configuration.md) explains both. Requests that change state from another website are refused with `403`. The one route that skips `ALLOWED_HOSTS`, the [notify route](configuration.md#waking-a-chat-from-another-service-marotte_notify_token), answers only a request carrying `MAROTTE_NOTIFY_TOKEN`, and that token opens no other route.

A request with no `Origin` or `Sec-Fetch-Site` header comes from a program, not a browser page, such as `curl` run by the agent. Such a request cannot answer a permission request or a form, or approve a spec phase. It also cannot pin a file to a chat's context (`/context add`), change a chat's security profile or supervised mode, or change the permission profile or its rules. It cannot set up or change a Bot unless **Agents may set up Bots** is on. Nor can it change the security settings: the default security profile, automatic approval in a Bot's automatic turns, whether new chats start supervised, whether agents may set up Bots, the additional directories and Workspace trust. Nor can it [confirm the settings](configuration.md#confirming-the-settings) after an update or a restore, or [begin with a new key file](configuration.md#the-key-file). Each is refused with `403` and the reason `owner_only`, and the page works as before.

This stops an agent from approving its own requests by mistake. A program that sends one of those headers gets through, so it is no defence against a deliberate attacker.

**Agents may set up Bots**, off by default, opens that one thing. An agent can then start work that goes on by itself, spends your credits, and reads what its rules bring it, such as issues from strangers. It can also give a Bot you already have another goal and other rules, unless that Bot may do more than the agent's chat: a Bot with a wider security profile, or one without **Supervised** when the chat has it, is refused. Text an agent reads can talk it into either, so leave the switch off while your agents read what you do not trust. marotte gives a Bot an agent makes no more rights than the agent's own chat and a new chat have, never lets an agent turn **Supervised** off, and notifies you. Nothing is approved unattended for a Bot an agent saved last, whatever **Unattended Bot turns** says, until you save it yourself. A Bot cannot set up Bots under its own name, but one that may run shell commands without asking can write to another chat, whose agent then can, with that chat's rights. All of it, the switch too, stops mistakes and not intent: marotte has no sign-in of its own, so a program can send what the page sends, or name another chat as its own.

Every answer under `/api`, refusals included, carries `Cache-Control: no-store`, so neither the browser nor a proxy in front of marotte keeps a copy of a chat, a setting or a sign-in state. A file downloaded from the file browser is the one exception: it carries `Cache-Control: no-cache`, so a copy is checked with marotte each time it is opened.

The page itself keeps a little in the browser, where anyone who uses that browser can read it: the open tabs, the newest turns of the chat you saw last, how this screen is arranged, and the newest 200 lines of the shell for up to seven days. Signing out deletes all of it, in every window of that browser.

The file browser shows only the folders it is given, `/workspace`, `/config`, `/uploads` and the agent's additional directories by default. Credential and internal files under `/config`, such as SSH keys, cloud tokens, forge credentials, the Kiro sign-in, the chat store and the MCP configuration, stay hidden. The preview tab follows the same list. It refuses a page whose folder holds those files or sits among them.

When a git action in the git panel fails, the panel shows git's own message, so you can act on it. marotte removes the credentials it recognises in that message, such as a password or token in a URL, a token query value and an `Authorization` header's value, before the panel or the log gets it. That removal is best-effort: git, a hook or a remote can word a credential in a way it misses. The commit list and other repository content are shown as git wrote them. Clone progress and the messages of a successful push, pull, commit or checkout go through the same best-effort removal.

## Workspace trust

**Workspace trust** under **Agent engine** on the **General** tab in **Settings** is for working on a repository you do not trust. Trusted is the default, as in kiro-cli. Untrusted starts the agent engine with kiro-cli's `--workspace-trust=untrusted`, which needs kiro-cli 3.9.0 or later. On an older kiro-cli the engine does not start, and the banner says to choose Trusted or install a newer kiro-cli.

Under Untrusted, the engine loads nothing from your workspace folders: no steering, skills, custom agents, MCP servers from `.kiro/settings/mcp.json`, prompts, workflow recipes, nested `AGENTS.md` files or language servers. No hook runs, those in `~/.kiro` included, and Agent Plugins that declare hooks do not load. Every agent shell, MCP and power call asks first, and so does a write to a `.kiro` steering, skills or extensions folder or to the workspace's `.kiro` settings, unless your own kiro-cli permissions allow every file write. Kiro's safety check is off. The MCP servers you add in marotte and the steering in `~/.kiro/steering` still load. The browser Shell and marotte's own file operations are not affected. The mode does not cover a `KIRO_HOME` moved into the workspace or into a listed folder: kiro-cli loads it as global configuration, so its steering and MCP servers load whatever the trust.

The mode takes one protection away: `.kiroignore` and kiro-cli's other ignore files stop hiding files from the agent.

marotte follows the mode in five places:

- The steering marotte writes for the agent names each repository in `/workspace` but stops listing its `.kiro` steering, skills, agents and hooks, and tells the agent not to follow them unless you ask for a file by name. If marotte cannot rewrite that file, for example because `/config` is full, the engine stays down and no chat opens until a retry writes it. The server log says why.
- Automatic approval in a Bot's automatic turns approves nothing, even when it is on: a request nobody watches is refused, as it is with the switch off.
- kiro-cli cannot inspect, retry or delete a run whose state is kept in a repository's `.kiro/workflows` until Trusted is back.
- The **Docs** page still lists the workspace's steering, skills, agents and hooks, and says they do not load.
- A new chat's default model and effort come from `~/.kiro/settings/cli.json` alone, as kiro-cli reads no workspace settings file under Untrusted.

The choice covers every chat and workflow, because one agent engine runs them all. A change asks first, then restarts the engine, as **Restart now** does. While the restart waits, the row says which mode the engine still runs in. If marotte cannot read the choice when it starts, the engine waits rather than guess Trusted. Open chats reload under the new mode, but switching does not clear what a chat already read, so start a new chat for a repository you do not trust.

## The container user

The example `compose.yaml` runs the container as user 1000, or as the `PUID` and `PGID` from `.env`. The files it writes on the host then belong to you. You can run it as root instead with `user: "0:0"`. You then no longer give the host folders to user 1000, and you can install Debian packages from [OS packages](os-packages.md), which install only as root. It also makes the agent's terminal a root shell inside the container.

The image is built on Debian, which has the shell the terminal needs and runs kiro-cli as its own program.

## Read-only root

marotte runs with `read_only: true`, which stops anything inside the container from changing the image's own files. It needs one `tmpfs` beside the three folders the example already mounts. A `tmpfs` is a folder kept in memory that is emptied when the container stops. Add `read_only: true` and the `tmpfs:` lines to the service:

```yaml
services:
  marotte:
    image: ghcr.io/cplieger/marotte:latest
    user: "${PUID:-1000}:${PGID:-1000}"
    read_only: true
    tmpfs:
      - /tmp:rw,exec,nosuid,nodev,size=512m,mode=1777
    volumes:
      - "/opt/appdata/marotte/config:/config"
      - "/opt/appdata/marotte/workspace:/workspace"
      - "/opt/appdata/marotte/uploads:/uploads"
```

Each folder holds this:

- `/tmp` holds kiro-cli's logs in `/tmp/kiro-log` and its update check folder. It also holds what the **Shell** panel and the agent's commands write there, such as build files and test binaries. marotte itself uses less than 200 KB, so the 512 MB are room for those programs. Docker mounts a `tmpfs` with `noexec` by default, so the line adds `exec` for test runners that start programs from `/tmp`. Mode 1777 matches the image's own `/tmp`.
- `/config` holds the chats, the Kiro sign-in, the kiro-cli install with its unpacked runtime, and the tools you install.
- `/workspace` holds your repositories.
- `/uploads` holds the files you attach. Under `read_only: true` it must stay a mount, or attaching a file fails.

The `tmpfs` counts against the container's memory limit. A program in the **Shell** panel that writes anywhere else, such as `/var/tmp`, gets `Read-only file system`.

Debian packages from [OS packages](os-packages.md) do not install on a read-only root. apt and dpkg write the package database in `/var/lib/dpkg`, and they unpack each package into `/usr`, `/etc` and `/lib`, which are the image's own folders. A `tmpfs` on `/var/lib/dpkg` would hide the image's record of its installed packages, and one on `/usr` would hide its programs. Leave out `read_only: true` when you install Debian packages.

## The agent's shell commands

**Background jobs**, under **Agent capabilities** in **Settings**, is on by default, as in kiro-cli's own client. While it is on, kiro-cli runs the agent's shell commands itself. marotte does not see those commands, so it cannot refuse one that edits Kiro's permission files, and the agent can change a saved rule from its shell. Turn **Background jobs** off to have marotte run the commands instead. It then refuses one that names Kiro's permission files, unless it is one plain read such as `cat`.

In both modes, the agent's commands start without names ending in `_TOKEN` or `_SECRET`, the AWS key pair and `KIRO_API_KEY`. That keeps those values out of command output and the chat. It does not stop a command that looks for them on purpose, nor one that looks for an [API key you sign in with](features.md#signing-in-with-an-api-key), which kiro-cli holds in its environment.

A command runs as the container's user. It can read the container's starting environment from `/proc`, the files the container mounts, and marotte's credential files in `/config`: the Kiro sign-in, MCP sign-ins, push keys, and the forge sign-ins with the key they are encrypted with. It also gets forge tokens from git's credential helper. Untrusted under [Workspace trust](#workspace-trust) and keeping the port private are what protect them.

marotte starts the agent's shell commands at nice 10, a lower CPU priority. It also makes them the first processes the kernel stops when memory runs out, and limits each of their processes to the **Agent command memory limit** ([Configuration](configuration.md#agent-command-memory-limit)), 16 GiB by default, so a runaway command fails with an out-of-memory error before the machine runs out. The agent engine and marotte then keep running under a build that fills every core or uses up the memory. On an idle machine this costs nothing, because a command at nice 10 still gets every idle CPU cycle. It holds with **Background jobs** on or off, and the **Shell** panel and your own processes keep their priority.

Inside the agent's commands, `SHELL` names marotte's agent shell, `/opt/marotte/agent-shell/bash`, which lowers itself and then starts bash. A `SHELL` you set in the container therefore no longer picks the shell the agent's commands run in.

## Tool installs

Installing a tool from **Settings** runs as the container's own user. Anyone who can reach the port already has that user's shell, so the Add tool button gives no extra access.

The two kinds of source differ in what backs them. An `apt:` entry can only be a literal Debian package name, and Debian's signed package lists vouch for it. A `release:` entry downloads a file from a project's releases. Most of the catalog's release-based entries publish no checksum, so those installs are an unverified download, with the file picked by matching its name. Three things limit the risk. The owner and repository come from the pinned upstream registry, not from anything typed into the box. Nothing is reported installed until the tool has run. The row says `no checksum`.

## MCP app views

An MCP server can ship an app view with a tool: a small web page written by the server's author. marotte shows it in the tool call's card, below the card's header and at most 60% of the window high, once the card scrolls into view. The page runs on marotte's own address, so marotte puts it in a sandboxed frame:

- The frame may run scripts and nothing else. It runs at an origin of its own, so it cannot read marotte's pages, cookies or storage, and marotte refuses its requests to `/api` with `403`.
- It loads images, fonts, scripts and styles only from its own page and from the hosts its server declares, and it connects only to the `https://` and `wss://` hosts its server declares, none by default. Those requests go from your browser, not from marotte. A view that declares more than 16 hosts of one kind, or so many that the page's security header would pass 4 KiB, shows the tool's text output instead, with "The app view asks for too many hosts".
- App views need HTTPS, or `localhost`. Over plain HTTP from another address the card shows the tool's text output and "App views need HTTPS". A browser marks a request that comes from another site only on a secure page, and that mark is how marotte refuses the frame's requests to `/api`.
- A view gets only its own call's input and result. A page over 2 MiB, a result over 256 KiB, an input cut when the chat saved it, a tool call id that occurs twice in the chat, a call from before the chat moved to a new kiro-cli session, or a call the chat was rewound past shows the text output instead of a view with partial or unbound data.

A view can ask for three things:

- To run a tool of its own server. marotte decides as the chat's permission policy decides for that tool when the model calls it: allowed, denied, or asked in a dialog over the page with **Allow once** and **Deny**. The dialog shows the call's complete arguments. A tab shows one such dialog at a time, and the view cannot move it or take clicks while it is open. **Allow once** takes a click only half a second after a request appears in the dialog, so a click meant for the view, or for the request before, is not an answer. Escape denies. Only the tab that shows the view can answer. The policy is read again after **Allow once**, so a rule changed to deny meanwhile still denies, and an answer given after a turn started or ended in the chat is withdrawn. In a Bot's chat and in a chat whose record cannot be read, every such call is denied. A view can hold 16 calls waiting or running, with arguments of up to 1 MiB each and 4 MiB together. Each call is listed under the view and kept in the chat's history, with "Ran from the app; the model did not see it", up to 200 per card and then a count. A call is written to the history before it runs, and does not run if that write fails, so a restart while it runs leaves it listed with "no outcome recorded". Past 200, the first such call of each view writes a marker before it runs, under the same rule, so a restart before the count is written shows "at least 1 more app call; the count was not recorded". A call cancelled while it runs that kiro-cli does not confirm is listed as "cancelled, outcome unknown". The model never sees these calls, and kiro-cli keeps no record of them. A result over 8 MiB is refused.
- To open a link. The card shows the link and opens nothing until you click it. A link that is not `http` or `https`, a link to marotte itself, or a link to a path that starts with `/api` on any host, is refused.
- To suggest a message. The card shows "The app suggested a message", and **Insert** puts the text in that chat's message box when the box is empty, here and on every other device, labelled with the app's name until you edit, send or clear it. Nothing is sent for you. A Bot's chat refuses the suggestion.

A workflow run's page shows a step's tool cards with their text output only; app views open in chats.

A view can still send its own call's input and result to any address by moving its frame there. No browser rule stops a page from navigating itself, so trust an MCP server's app views as you trust the server.

## What marotte sends out

marotte sends no telemetry. Its outbound requests are these:

- the AI provider of the Kiro account you signed in with
- your organization's AI gateway, in place of that provider, when the organization sends Kiro's AI requests through one. kiro-cli sends each request with the gateway key you enter under **Organization gateway** in **Settings** and keeps the key in its own key file under `KIRO_HOME`. marotte never stores, shows or logs it.
- AWS's sign-in service in your account's region, to sign in and to renew the sign-in, and Kiro's account service, to read the account's Kiro profiles, whether each allows device flow sign-in, and the email at sign-in. marotte lists the profiles from the account service in every Kiro region of your account's AWS partition, such as us-east-1 and eu-central-1, reads each profile's sign-in setting from that profile's region, and reads the email from the region of the profile you use.
- any MCP server you add, and the authorization server it signs in through. A client secret you give a server goes only to the authorization server kiro-cli pins it to: the issuer the server's form names, or else the one the server's sign-in first uses. kiro-cli sends it to the token endpoint that issuer's metadata advertises, and that endpoint can change when the provider changes its metadata. Under **Client credentials, no browser**, kiro-cli uses that secret alone to get the server's access tokens, with no one at a browser.
- Kiro reviewer, Kiro's hosted review service, only while **Kiro reviewer** is on and only for a send the chat's permission policy allows
- your Kiro account, for the models you hide or reorder under **Manage models** in the model picker, only when you change them there. Kiro syncs that list to your other Kiro clients.
- Kiro's remote-sessions service, for the sandboxes listed under **Remote environments** and the changes you make to them, and AWS Systems Manager in the sandbox's region for a sandbox shell you open. kiro-cli hands marotte a session credential for each shell, which marotte passes to AWS's Session Manager plugin in the plugin's environment, readable only by processes running as marotte's own user, [the agent's shell commands among them](#the-agents-shell-commands), and never in its command line, a log line or anything sent to the browser.
- the identity provider you set up for an organization sign-in to MCP servers, for the discovery, sign-in and token requests kiro-cli makes to it
- the API of each forge you connect in the git panel, never on a private address unless that connection allows it
- the public MCP registry when you search it
- the kiro-cli download on first start, the tools you install, and the tool catalog refresh, once a day by default. When a github.com account is connected, its token goes with the tools' requests to GitHub's API and to no other host.

AWS may use what marotte sends the model, which is your chats and workflow runs, to improve its service. The **Share content with AWS for service improvement** switch under **Data sharing** in **Settings** decides it. It is on by default, as in kiro-cli, and a switch you turned off stays off. On an enterprise account, the organization's setting decides it instead. kiro-cli's usage telemetry also records whether the switch is on, and records it as off on an enterprise account once kiro-cli reports the account, as kiro-cli does. kiro-cli run in the Shell panel follows its own setting, which [Content sharing with AWS](configuration.md#content-sharing-with-aws) covers.

marotte tells the agent engine running in the container which files are open: the files in editor tabs and the documents of open spec tabs, as paths relative to the workspace. It does so before each message in a Spec, Quick Spec or Bug Fix chat, so the engine can tell which spec the chat is about, and for any agent whose prompt asks for the open files, which then sends the names to the model. It sends no file content and names no file outside the workspace, in kiro-cli's or marotte's own settings folders, or named `mcp.json` in a `.kiro/settings` folder.

**Memory** under **General** in **Settings** is Off by default. Under any other choice, the agent reads memories in every chat started after the change and in the workflow runs the agent or a script starts in such a chat. Under **Use and create new memories**, and **Use and create when asked** where kiro-cli set it, it also adds memories there. **Off** stops every chat, run and kiro-cli session on this machine from adding memories at once, through a rule marotte keeps in the user permissions file, a deny on `context` matching `memory`, and removes when you choose anything else. Open chats then reload in the background and read no memories; a run or kiro-cli session already in progress can still read them until it ends. **Use but don't create** reloads open chats, except that the agent in a chat started while Memory created memories can still save new memories on its own. A Bot and its runs never read or add memories. Under any choice but **Off**, a run already in progress keeps the memory choice it started with until it ends, its steps included, so let it finish or stop it and start a new one. The choice belongs to the Kiro account signed in on this machine and is shared with kiro-cli signed in to the same account.

**Kiro reviewer** under **Agent capabilities** in **Settings** is off by default, as in kiro-cli. While it is on, the agent can ask Kiro's hosted service to review a chat's git changes. Each send follows the chat's permission policy: it asks you first, showing what it will send, unless the policy or an approval you saved allows it. What it sends is the diff against the base branch, the commit messages, the repository's `REVIEW.md` and `AUTOSDE.yaml` rules, and any files the reviewer asks for, with secrets kiro-cli recognises replaced by a marker. The reviews and their findings stay with the Kiro account, and the git panel lists them under **Reviews**.

kiro-cli's own telemetry is on by default, as in kiro-cli. The **kiro-cli telemetry** switch under **Data sharing** in **Settings** covers both kinds: its usage telemetry, which sends usage data linked to your signed-in account, and its legacy toolkit telemetry. Turned off, it stops both. On an enterprise account, the organization's usage-analytics setting decides it instead. `KIRO_DISABLE_TELEMETRY` or `Q_DISABLE_TELEMETRY` set in marotte's environment, with any value, turns it off and locks the switch, over the organization's setting too. Push notifications go only to the browser vendors' push services, over HTTPS on port 443. Each push connection is checked again after the name is resolved.

## How kiro-cli is installed

kiro-cli is downloaded on first start, not built into the image, because the AWS Customer Agreement governs passing it on. You accept that agreement by starting the container. A newer kiro-cli arrives with a newer image tag. kiro-cli's own self-update is switched off.

The download is checked against a SHA-256 checksum pinned for your architecture before anything is installed. Each version goes into its own folder under `kiro-cli-versions/<version>/` in the tools folder (by default `/config/tools`, moved by `MAROTTE_TOOLS_DIR`), and it is checked again on every start. A replaced or half-restored install is refused rather than run. When another account can write to the folders on the way, marotte installs all the same and warns in the log ([Who can write to marotte's folders](configuration.md#who-can-write-to-marottes-folders)).

## The image

Images are published with cosign signatures and SBOM attestations, which [Checking a signature](https://github.com/cplieger/docs/blob/main/docs/images.md#checking-a-signature) and [Reading the software bill of materials](https://github.com/cplieger/docs/blob/main/docs/images.md#reading-the-software-bill-of-materials) show how to check. The image carries the license text of every bundled component under `/usr/share/licenses/`. It includes AWS's Session Manager plugin, which the image builds from AWS's source release pinned by version and checksum. Sandbox shells run it from `/usr/bin` only, never from a copy installed by the tools engine.
