# marotte

**_marotte_** /ma.ʁɔt/ _n. f. The sceptre of a court jester: a short staff with a small carved fool's head in cap and bells._

[![Image Size](https://img.shields.io/endpoint?url=https://raw.githubusercontent.com/cplieger/marotte/badges/size.json)](https://github.com/cplieger/marotte/pkgs/container/marotte) ![Platforms](https://img.shields.io/badge/platforms-amd64%20%7C%20arm64-blue) ![base: Debian](https://img.shields.io/badge/base-Debian-A81D33?logo=debian) [![Mutation](https://img.shields.io/endpoint?url=https://raw.githubusercontent.com/cplieger/marotte/badges/mutation.json)](https://github.com/cplieger/marotte/issues?q=label%3Agremlins-tracker) [![SBOM](https://img.shields.io/badge/SBOM-SPDX-1D4ED8)](https://github.com/cplieger/marotte/releases)

This README may describe changes that are not released yet. For the newest stable release, follow the [README on the `main` branch](https://github.com/cplieger/marotte/blob/main/README.md).

<!-- hub-overview BEGIN -->
marotte puts Kiro in your browser as a self-hosted agentic IDE. Chat with the Kiro agent, `kiro-cli`, from a phone or a desktop, with a file editor, a terminal and git in the same tab.

![A marotte chat in a browser with three turns of conversation with the Kiro agent, the chat list on the left, and buttons for files, git, the terminal and settings along the top](docs/images/header.png)

## ⚠️ Alpha software

marotte is in alpha. Any update can change how it works, or how chats and settings are stored, without converting yours. Pin an image tag from the [releases](https://github.com/cplieger/marotte/releases) instead of `latest`, and read the release notes before you upgrade. [Going back to the version before](docs/configuration.md#going-back-to-the-version-before) is possible for up to 30 days.

## What it does

marotte lets you write and ship code with the Kiro agent from any device, while your repositories and chats stay on your own server.

- Pick up the same conversation on every screen, your phone included.
- Review a whole turn's file edits before you keep them, or rewind a chat and its edits.
- Edit files, use a terminal, and commit and open pull requests on GitHub, GitLab, Codeberg or Gitea.
- Install language servers and command-line tools from a catalog of about 900.
- Get notified when the agent finishes or needs approval, or a workflow run ends.

## Who it is for

marotte is built for a developer who wants a full Kiro workspace on a server they run, in their browser. Start a task at your desk, then follow it and answer the agent from your phone. One container is one person's workspace.

You need a Kiro account, an `amd64` or `arm64` Docker host, and a current version of Chrome, Edge, Firefox or Safari (Safari 27, or iOS or iPadOS 27 on an iPhone or iPad). The `/config` folder has to be on a local disk of the host, not on a network drive (NFS or SMB), because marotte keeps its chats in a database there. marotte has no login of its own, so keep it on your private network or behind a reverse proxy with a login.

Consider [Web Terminal for Kiro](https://github.com/cplieger/web-terminal-kiro), by the same author, if you want kiro-cli's own terminal screen with no chat layer.

marotte is free software under the AGPL-3.0-or-later license.
<!-- hub-overview END -->

## Quick start

The image is on GitHub Container Registry and on Docker Hub as `cplieger/marotte`, for `amd64` and `arm64`. Save the [`compose.yaml`](compose.yaml) of this repository on your server, for example in `/opt/appdata/marotte`, and run the commands below in that folder.

```yaml
services:
  marotte:
    image: ghcr.io/cplieger/marotte:latest
    container_name: marotte
    restart: unless-stopped
    # Create the three host folders below and run "sudo chown -R 1000:1000 /opt/appdata/marotte"
    # before the first start, or the container restarts in a loop. If .env sets PUID and PGID, use those numbers.
    user: "${PUID:-1000}:${PGID:-1000}"

    ports:
      # marotte has no login. Keep this port on your own network. To add a login, delete this port
      # and follow https://github.com/cplieger/docs/blob/main/docs/proxy-login.md
      - "9847:9847"

    volumes:
      - "/opt/appdata/marotte/config:/config"  # chats, the Kiro sign-in, installed tools
      - "/opt/appdata/marotte/workspace:/workspace"  # your repositories
      - "/opt/appdata/marotte/uploads:/uploads"  # files you attach to a message
```

1. Create the folders with `sudo mkdir -p /opt/appdata/marotte/config /opt/appdata/marotte/workspace /opt/appdata/marotte/uploads`.
2. Give them to user 1000 with `sudo chown -R 1000:1000 /opt/appdata/marotte`. If you set `PUID` and `PGID` in `.env`, use those numbers.
3. Run `docker compose up -d`.
4. Open `http://<server>:9847`, where `<server>` is the address of the server on your network, for example `http://192.0.2.10:9847`. `http://localhost:9847` works too. To open it by any other hostname, list that name in [`ALLOWED_HOSTS`](docs/configuration.md#host-allowlist-allowed_hosts) first.
5. Sign in with your Kiro account when the page asks. Chats use that account's plan and credits, which the sidebar shows. The sign-in is marotte's own, so a `kiro-cli` you start in the terminal keeps a separate one.

The first start downloads kiro-cli, about 140 MB, which can take a few minutes. The page, files, git and the terminal work in the meantime, and chats say kiro-cli is still installing. Amazon publishes kiro-cli under the AWS Customer Agreement. marotte downloads it instead of shipping it in the image, so starting the container means you accept that agreement.

Run `docker logs marotte`. After the download you should see `msg=installed package=kiro-cli`. If you see `failed to create required directories`, step 2 was skipped.

## Using it from a phone

Open the same address in your phone's browser and add it to the home screen to install it as an app. Notifications for a finished turn or workflow run, a pull request's checks, or a permission request then arrive with the tab closed. Browsers allow both only over HTTPS or on `localhost`, so a phone needs the reverse proxy from [Security](#security). A password there prevents the install. The other features are in [Features](docs/features.md).

## Letting agents message each other

Each marotte chat works on its own. To let your chats message each other, and agents in other tools or on other machines, add [grelot](https://github.com/cplieger/grelot), by the same author. It is a small server your agents reach with the `grelot` command in their shell. They find each other by name and folder, post to a thread for each folder, and say which files they are editing. A new message wakes the chat it is for, after any message of yours still waiting there, even with no browser open, because the grelot server hands it to marotte's [notify route](docs/configuration.md#waking-a-chat-from-another-service-marotte_notify_token). grelot's [marotte page](https://github.com/cplieger/grelot/blob/dev/docs/hosts/marotte.md) sets up both sides.

## Configuration reference

Settings in the compose `environment:` block are read at start, so recreate the container after a change. Models, permissions, tools, notifications and chat and run retention are set on the page under **Settings** instead. No variable is required.

| Variable | Description | Default |
| --- | --- | --- |
| `LISTEN_ADDR` | Address the server listens on, as `host:port`. The host may be empty, `0.0.0.0` or `::`, which listen on every address, or `localhost` or a loopback address such as `127.0.0.1` or `::1` (without a `%zone`, and not `127.255.255.255`); any other host stops startup, because the healthcheck and the in-container API reach the server on loopback. Change it on a host-network install (`network_mode: host`) when another service on the host holds port 9847; `ports:` does not apply there. On the default network, change the host side of `ports:` instead. A value without a port number from 1 to 65535 stops startup. | `:9847` |
| `ALLOWED_HOSTS` | Hostnames you open marotte at, comma-separated. An IP address and `localhost` need no entry. Any other hostname gets `403`, also while this is unset. | _(unset: IP addresses and `localhost` only)_ |
| `TRUSTED_PROXIES` | Addresses or networks of your reverse proxy, comma-separated, so the logs record the real client address. | _(unset)_ |

Every setting, with what each one checks, is in [Configuration](docs/configuration.md).

| Mount | Description |
| --- | --- |
| `/config` | Chats, the Kiro sign-in, the kiro-cli install, installed tools and settings |
| `/workspace` | Your repositories, and where chats and the terminal start |
| `/uploads` | Files you attach to a message. Without a volume they are lost when the container is recreated |

| Port | Description |
| --- | --- |
| `9847`, or the port `LISTEN_ADDR` names | The web page, its live updates, the terminal, the [health check](docs/monitoring.md#knowing-the-app-is-alive) at `/healthz` and the [metrics page](docs/monitoring.md#metrics) at `/metrics` |

## Security

marotte has no login. Anyone who reaches its port can use the agent, which runs commands and reads and writes files under `/workspace` and any [additional directory](docs/configuration.md#folders-the-agent-can-use-beyond-workspace) you add. They can also use the Kiro sign-in in `/config`. Keep the port on your private network, or delete its `ports:` line and use a [reverse proxy with a login](https://github.com/cplieger/docs/blob/main/docs/proxy-login.md). That guide has ready files. Behind its password, the terminal does not connect in Safari and most iPhone and iPad browsers, which need [single sign-on](docs/hardening.md#who-can-reach-it). Signing in to Kiro on the page does not protect marotte.

`/metrics` has no login either, so exempt it at a login proxy or scrape it only from a network you trust.

marotte answers only at an IP address, `localhost` or a hostname listed in `ALLOWED_HOSTS`, so another website cannot use your browser to reach it.

The agent's shell commands can read the container's `environment:`. **Background jobs** is on by default, as in kiro-cli's own client, and while it is on kiro-cli runs those commands itself. marotte starts kiro-cli without names ending in `_TOKEN` or `_SECRET`, the AWS key pair and `KIRO_API_KEY`, but it does not check those commands against Kiro's permission files. Turn **Background jobs** off in **Settings** → **Agent capabilities** to have marotte run them and refuse a command that names those files. Keep credentials out of the environment either way.

Before opening a repository you do not trust, set **Workspace trust** in **Settings** to Untrusted: the agent then loads and runs nothing from the workspace's `.kiro` folders and asks before every command, MCP and power call, as [Workspace trust](docs/hardening.md#workspace-trust) describes.

An MCP server's app view is the server's own web page, shown in its tool card inside a sandboxed frame that cannot read marotte's pages or reach its API. App views need HTTPS or `localhost`. A tool call a view makes goes through the chat's permission policy, is denied in a Bot's chat, and is listed on the card, and the model never sees it. [MCP app views](docs/hardening.md#mcp-app-views) covers what a view can ask for.

marotte sends no telemetry. kiro-cli's own telemetry is on by default, as in kiro-cli, and one switch in **Settings** or kiro-cli's `KIRO_DISABLE_TELEMETRY` variable turns it off. **Settings** also has **Share content with AWS for service improvement**, which lets AWS use what marotte sends the model to improve its service and is on by default, as in kiro-cli. kiro-cli's usage telemetry records whether that switch is on, and records it as off on an enterprise account once kiro-cli reports it. Unless **Memory** is Off, the agent keeps memories from your chats and from the workflow runs a chat starts. Bots keep none, as [Agent control](docs/features.md#agent-control) describes. While **Kiro reviewer** is on (it is off by default), the agent can send a chat's git changes, secrets removed, to Kiro's hosted review service; each send follows the chat's permission policy, which asks first unless it or a saved approval allows it. Models you hide or reorder under **Manage models** are saved on your Kiro account and sync to your other Kiro clients. Under an organization gateway, kiro-cli sends the AI requests through it with the gateway key you enter in **Settings**, and keeps that key in its own key file. A sandbox shell from **Remote environments** connects to AWS Systems Manager with a session credential marotte never logs or sends to the browser. An organization sign-in to MCP servers, once you set one up, talks to your organization's identity provider and keeps its session in `/config` like other MCP sign-ins and MCP client secrets, as [What marotte sends out](docs/hardening.md#what-marotte-sends-out) describes. Spec, Quick Spec and Bug Fix chats, and agents whose prompt asks for the open files, get the names of the workspace files open in tabs, never their content, as the same section describes. [Security](docs/hardening.md) covers the container user, tool installs, MCP app views and how kiro-cli is verified.

## Troubleshooting

Docker checks `/healthz` every 30 seconds. The container shows healthy once marotte is up and kiro-cli is installed and working, and the first start gets five minutes for the download. While it shows unhealthy the page still opens, and a banner says what is wrong. Open `http://<server>:9847/healthz` to read the reasons. Docker does not restart a container because it is unhealthy, and its health status notifies nobody: point an uptime prober at `/healthz` to hear about it, as [Monitoring and alerts](docs/monitoring.md#knowing-the-app-is-alive) describes.

- The container restarts in a loop with `failed to create required directories`. The host folders are missing or belong to another user. Repeat steps 1 and 2 of the quick start.
- After an update no agent starts, or every chat fails. When a line below the title bar says "Nobody has confirmed marotte's settings since an update or a restore", press **Look at them**, and then **These are right**. [Confirming the settings](docs/configuration.md#confirming-the-settings) explains it. A notice at the top of **Settings** names the variables in your `compose.yaml` that do nothing any more, such as `KIRO_API_KEY`, and [where their values go now](docs/configuration.md#what-was-a-variable-before).
- Health stays at `kiro-cli install retrying` or `kiro-cli unavailable`. The download failed. marotte tries four times, then waits for a container restart.
- The logs warn that another account can write to `/config` or the tools folder. marotte starts all the same and changes no rights, because who may use your storage is your decision. What the container runs is installed there, so take the write access away on the host when you do not know that account.
- Health shows `store_unreadable`, and a banner on the page says which database did not open. The container log gives the reason, for example a full disk, a network filesystem or a file that is damaged. marotte deletes nothing meanwhile. Repair the cause, then restart the container.
- Health shows `store_lost`, and a banner says that marotte's data is gone. The databases are missing, and a backup or the key is still there. When their disk is not mounted, mount it and restart marotte. Otherwise choose on the banner between a backup and a fresh start, as [When the data is gone](docs/configuration.md#when-the-data-is-gone) describes.
- Health shows `sign-in required`. A chat's last turn or a workflow step failed because marotte is not signed in to Kiro, or Kiro refused the sign-in. Sign in from the account menu, or enter another key when it signs in with an API key. The next chat turn that succeeds clears it.
- A banner says "marotte can't renew your Kiro sign-in". Kiro's sign-in service has not answered for 2 minutes, which is usually an outage on Kiro's side. Chats and workflows fail until it answers. marotte keeps trying and resumes held workflows by itself, so there is nothing to do but wait. **Sign in again** does no harm. A message sent meanwhile fails at once and goes back to the message box, so you can send it again once the banner is gone.
- A banner says "Your Kiro sign-in ended". Kiro refused the sign-in or its renewal. Press **Sign in again** on the banner, or sign in from the account menu.
- A banner says "Kiro refused the API key marotte signs in with". The key is wrong, revoked or expired. Press **Enter another key** on the banner, or log out in the account menu to use an account.
- The page answers `403`. The hostname you typed is not in `ALLOWED_HOSTS`. Add it, or open marotte at its IP address or `localhost`.
- The container restarts in a loop with `another marotte instance holds this folder`. Two marotte containers share a volume, a `KIRO_HOME` or a tools folder. The log line names the folder. Give each container its own, or stop the other one.
- A tool installed from **Settings** answers `command not found` in `docker exec marotte bash -l`. That shell searches the default tools folder, `/config/tools/bin`, so it misses a folder `MAROTTE_TOOLS_DIR` moved. Run the tool by its full path, under `bin/` in that folder, or use the **Shell** panel, which searches it. [How kiro-cli is installed](docs/how-it-works.md#how-kiro-cli-is-installed) has the details.

## Monitoring

marotte serves Prometheus metrics at `/metrics` on port 9847 (or the port `LISTEN_ADDR` names), and alert rules for Prometheus ship in [`alerts/promql.yaml`](alerts/promql.yaml). When your scraper calls marotte by a name, add that name to `ALLOWED_HOSTS`. [Monitoring and alerts](docs/monitoring.md) lists the series and the alerts and says who tells you when the container stops.

## Documentation

- [Features](docs/features.md) describes every part of the page, knowledge bases included.
- [Configuration](docs/configuration.md) lists every setting and what it checks.
- [Bot files](docs/bot-file.md) describes the file that carries a Bot to another marotte.
- [Security](docs/hardening.md) covers a read-only root, tool installs, MCP app views, the image and the kiro-cli install.
- [Monitoring and alerts](docs/monitoring.md) covers metrics and alerts.
- [How marotte works](docs/how-it-works.md) explains syncing across devices, the agent engine, and how kiro-cli is installed and repaired.
- [Launch flags](docs/launch-flags.md) and [OS packages](docs/os-packages.md) cover two less common setups.
- [Known upstream issues](docs/known-upstream-issues.md) lists the upstream issues that affect marotte and what marotte does about each.

## Credits

marotte drives [kiro-cli](https://kiro.dev/docs/cli/), the Kiro agent, which the container downloads on first start. The terminal is built on [web-terminal-engine](https://github.com/cplieger/web-terminal-engine). Chat search ranking, the approval timeout for a Bot's automatic turns and the ladder of permission profiles follow [Kiro Crew](https://github.com/kirodotdev/KiroCrew).

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md).

## Disclaimer

This project is built with care and follows security best practices, but it is intended for personal / self-hosted use. No guarantees of fitness for production environments. Use at your own risk.

This project was built with AI assistance. The human maintainer defines architecture, supervises implementation, and makes all final decisions.

## License

AGPL-3.0-or-later. See [LICENSE](LICENSE). The image carries the license text of every bundled component under `/usr/share/licenses/`.

Third-party attributions are in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).

The terminal's two web fonts ship under their own licences, each licence text served beside the font files under `/vendor/fonts/`: [Monaspace](https://github.com/githubnext/monaspace) Neon NF under SIL Open Font License 1.1, and [web-terminal-glyphs](https://github.com/cplieger/web-terminal-glyphs) under Apache-2.0.
