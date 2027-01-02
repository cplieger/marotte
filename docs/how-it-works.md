# How marotte works

This page explains how chats stay in sync, how marotte talks to kiro-cli, and how kiro-cli is installed and repaired. Read it when something behaves unexpectedly or before you change the volumes.

## One copy of each chat, on the server

marotte runs one `kiro-cli acp` program, the agent engine, and each open chat is a session inside it. marotte talks to it over the Agent Client Protocol (ACP), the same protocol code editors use to drive coding agents. Several tabs or devices on the same chat share that chat's session.

The server keeps the only copy of each chat, in the database `/config/sqlite-live/chats.db`. Every action goes to the server first, is saved, and is then sent back to every connected page over a live stream (Server-Sent Events). A page shows a message only after the server has saved it. That is why a chat open on a phone and a desktop shows the same thing, and why a reconnecting page catches up instead of guessing.

When the server cannot be reached for ten seconds, a line under the top bar says so in every view: "Offline since 14:32. What you see is from then." The page goes on trying by itself, and **Try again** tries at once.

After you update or restart marotte, a page still open from before no longer matches the server, so it stops loading data from it. A page in a background tab reloads itself, so it is current when you come back to it. A page on screen says so in a line under its top bar with a **Reload** button, "marotte was updated. Reload to keep working." after an update or "marotte restarted. Reload to keep working." after a restart on the same version, and reloads by itself the next time you switch away from it. A restart of the agent engine alone does not stop the page, because the server stays the same.

Before it reloads, by itself or from **Reload**, the page saves the setting you were typing in and sends what it still had waiting to save, and it reloads only once the server has answered every change. While it waits, the page shows "Saving and reloading marotte…" and takes no typing or clicks until it reloads, and Escape does not close that message. If a change cannot be saved, the page shows an error and does not reload, and you can use it again. A rollback to the page's own version restarts marotte too, so the page still reloads.

Typed text that only the page holds, such as unsaved edits to a file, a commit message or a form you have not sent, stops the page from reloading by itself. The line then says "marotte was updated. Save your changes, then reload." or "marotte restarted. Save your changes, then reload.", you can still save, and **Reload** asks before it discards your text, as the other **Reload** buttons on marotte's own screens do. A message you are writing in a chat, and its list of attached files, hold the page only when the server refused to save them, because marotte saves them as you change them and sends the last of them before the reload. After such a refusal the page does not reload by itself, and **Reload** names the unsaved draft or file list in its question. The page never sends it again: **Discard and reload** reloads without it. If a draft or file list you changed just before the reload cannot be saved, the error names it, such as "Your message draft could not be saved, so marotte did not reload.", and the page does not reload. A message you type, or files you attach, with no chat open hold the page until a chat you open or start takes them, or you clear the box, because nothing saves them before then.

## The agent engine

One engine serves every chat, every workflow run and the short sessions marotte opens for its own reads, such as the permissions page. A new or reopened chat opens a session on the running engine instead of starting a program. Closing a tab answers at once: marotte stops the closed chats' replies and releases their sessions in the background, and a chat reopened meanwhile waits for that to finish. When the engine needs the Kiro account, it asks marotte, which answers from its own sign-in (see [Features](features.md#kiro-account)).

A few settings apply only when the engine restarts. Their rows on the **Settings** page say "Applies after the agent engine restarts", and after a change a banner says so too. The engine then restarts by itself as soon as no reply and no workflow is running. **Restart now**, in the banner and under **Agent engine** in **Settings**, restarts it at once. Its confirmation names the chats whose reply would stop and the workflows that would pause. Running replies stop and are marked interrupted, open permission cards close, and the workflows resume by themselves once the engine is back. A newly activated kiro-cli version, and a few account switches, wait for a restart the same way.

If the engine stops on its own, every running reply in every chat stops at once and is marked interrupted. A banner says the agent engine is restarting, marotte starts it again, waiting longer after each failed start, up to a minute, and the running workflows resume once it is back. After any restart, each open chat's next message first waits while marotte reloads that chat's session, as when you reopen a chat. If kiro-cli reopens a chat without its earlier turns, or cannot reopen it, marotte starts a new session and the chat shows a Context reset row: the agent does not remember the turns above it.

A reopen keeps the chat's session when it fails because the engine is stopping, its connection dropped, kiro-cli says the session is still closing or its answer cannot be read. The next message tries again. Only the session that started a workflow can drive it. So a chat whose workflows are still paused or running keeps its session, unless kiro-cli no longer holds that session. The same holds when a reply ends with no output: marotte retries it on a new session only if no workflow of the chat needs the current one. Answering or resuming a workflow while its session cannot reopen says so and asks you to try again.

A chat can still end up on a new session while its earlier workflows are going. Once no workflow started from the new session is still going, marotte tries to take the chat back to the session that started them. If kiro-cli no longer holds that session, the chat stays where it is. If the session fails to reopen for another reason, resuming one of those workflows tries again. After a return, the chat shows a Context reset row, because that session holds none of the turns in between.

## How kiro-cli is installed

kiro-cli is not built into the image. On first start the server downloads the version the image pins, about 140 MB, and checks it against the SHA-256 checksum for your architecture. It installs it under `kiro-cli-versions/<version>/` in the tools folder, which is `/config/tools` unless `MAROTTE_TOOLS_DIR` in [Configuration](configuration.md) moves it. The server starts listening before the download, so the page works while it runs and chats wait.

On every start, marotte runs the installed kiro-cli to confirm it is the expected version, and switches off kiro-cli's own self-update. A replaced or half-restored install is refused rather than run. The previous version stays on the volume as the fallback for a broken new one, and older versions are removed.

`kiro-cli` in the tools folder's `bin/` points at the active version. A tools folder whose path holds a colon or a refused character gets no install, so chats stay unavailable (`MAROTTE_TOOLS_DIR` in [Configuration](configuration.md)). Debian's `/etc/profile` replaces the PATH of every login shell, whatever user the container runs as, and the image's `/etc/profile.d/10-marotte-path.sh` puts the tools folder back. A login shell that marotte starts, such as the browser **Shell** panel, gets that start's PATH, so it finds a moved tools folder too. A login shell started from outside, such as `docker exec marotte bash -l`, gets the image's PATH, as a plain `docker exec marotte kiro-cli --version` does. Both `docker exec` forms find kiro-cli by name only while the tools folder is the default `/config/tools`. For a moved folder, run an installed tool there by its full path, under `bin/` in the folder `MAROTTE_TOOLS_DIR` names.

## Health and repair

`GET /healthz` reports healthy once the server is up and the pinned kiro-cli is installed, runs at that exact version, and has its self-update switched off. It also looks every ten seconds at marotte's own databases, folders, key file and jobs. Anything that stands answers `503` with `reasons`, a list of every reason that holds, in the order of this table. A reason with a code is the code, a colon and a sentence that says what helps. It names no path and no host, since `/healthz` has no login.

| Reason | Meaning |
| --- | --- |
| `starting up or shutting down` | The server is not serving yet, or is stopping. |
| `store_lost` | Both databases are gone, and a backup or the key is still there. [You choose on the page](configuration.md#when-the-data-is-gone) how marotte goes on. |
| `store_end_unknown` | Nobody knows whether the last save arrived, so marotte saves nothing more until a restart. |
| `store_gone` | A database was moved, deleted or replaced while marotte runs, or its disk went away. |
| `store_saves_failing` | For two minutes or more the disk has taken no save, as when it is full or read-only. |
| `store_unreadable` | The database of the chats, or the one with the settings and sign-ins, did not open, or it alone is missing. The banner on the page names it and says what helps, and the container log says why. |
| `backup_failed`, `backup_folder_gone` | The last [backup](configuration.md#backups-of-the-chats) could not be written. marotte tries again every 15 minutes. |
| `key_file_missing` | marotte has started without its [key file](configuration.md#the-key-file) while something encrypted with it is saved. |
| `key_file_foreign` | The key file is that of another installation. |
| `key_file_older` | The key file is one from before a later key, which is missing. The banner names its day. |
| `key_file_unusable` | marotte cannot use the key file that lies there, or cannot make one. The banner says why and what helps. |
| `folder_takes_nothing` | marotte can write nothing in a folder that you mounted for it: the configuration folder, the tools folder, the home folder, Kiro's folder or `/uploads`. A workspace that you mount read-only is no fault. |
| `loop_stalled` | One of marotte's own jobs hangs, such as the nightly backup or the deletion by age. The sentence names the job. Restart marotte. |
| `kiro-cli installing` | The download or install is running. |
| `kiro-cli install retrying` | An attempt failed and the next one is waiting. |
| `kiro-cli unavailable` | Four attempts failed. A container restart starts again. |
| `kiro-cli required settings not enforced` | marotte could not switch off kiro-cli's self-update. |
| `sign-in required` | A chat's last turn or a workflow step failed because marotte is not signed in to Kiro, or Kiro refused the sign-in. The next chat turn that succeeds clears it. |

Attempts wait 30 seconds, then double each time up to 10 minutes. The page shows a banner for a kiro-cli reason, and only chats wait. It also shows one over a [key file](configuration.md#the-key-file) that is missing, the wrong one, an old one or of no use, and one when a database cannot be opened. Without that of the chats it shows no chat, none can start and nothing is deleted, while settings, files and the terminal go on working. Starting up or shutting down shows no banner. When a start takes more than three seconds, as after an update that changes the database of the chats, every address answers `503` with a page that says so and loads again by itself. `sign-in required` shows no banner of its own: the sign-in banner described in [Kiro account](features.md#kiro-account) follows the sign-in itself, including an outage of Kiro's sign-in service, which never makes `/healthz` unhealthy.

While a database or the key file is away, full or of no use, a call that needs it answers `503` with the same code, or with `store_full` on a full disk, a sentence that says what helps, and `Retry-After`. A program may send the call again. Nothing was saved then, and only with `store_end_unknown` nobody knows. On a full disk you can still read your chats. Once there is room again, marotte goes on by itself within half a minute. A database that did not open at the start needs a restart, and so does `store_end_unknown`.

The page also shows a banner for what does not turn the health check red: a damaged database, a disk with little room left, and a key file that went away while marotte runs, also when another file lies in its place. In that last case do not restart marotte. It still has the key, so put your copy of the file back first. What another service does, and a setting that is wrong, never turn the health check red, except for the sign-in to Kiro.

To repair an install by hand, fix `kiro-cli-versions` in the tools folder (by default `/config/tools`) inside the container, then run `curl -X POST localhost:9847/api/kiro-cli/rescan` (if you set `LISTEN_ADDR`, use its port, and its host too when that is a loopback address other than `localhost`) from inside the container. marotte picks it up without a container restart. When the rescan activates another version, the agent engine moves to it at its next restart. The command works only from inside the container.

## Language servers and code intelligence

**Code intelligence** under **Agent capabilities**, on by default, gives every chat, workflow step and Bot kiro-cli's code tool, whose symbol search, file outlines and structural search need no language server. An installed, enabled language server adds navigation, references, rename and error checks for its language, in live chats too, and the line under the switch shows the languages it covers. The first activation saves the detected languages to `/workspace/.kiro/settings/lsp.json`. After you add a language to the workspace, delete that file, and marotte writes it again on the next start.

## Leftover processes

The agent's commands start programs such as git, language servers and build tools, and some of those leave child processes behind when they exit. Those leftovers are handed to the container's first process. The image makes that first process tini, a small init program that cleans them up, so finished processes cannot pile up until the container is unable to start new ones. Because the image already runs tini, the compose example needs no `init: true` line of its own.
