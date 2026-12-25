# Known upstream issues

This page lists the upstream issues that affect marotte and is updated when one is reported, fixed or worked around. Each entry says what you see, links the upstream report with its state, and says what marotte does about it.

## Agent engine

### Chats in a spec mode wait for each other

A reply in Spec, Quick Spec or Bug Fix waits while any other such reply runs, in any chat. The waiting chat says which chat it waits for, and the wait can last minutes. Workflow steps do not wait, because kiro-cli runs every step as an agent, never in a spec mode. Chats in every other mode, Plan, Autonomous and agents included, run their replies side by side from kiro-cli 3.4.0.

Reported as [kirodotdev/Kiro#11995](https://github.com/kirodotdev/Kiro/issues/11995), closed once kiro-cli 2.37.0 let Default v2 replies run side by side. From kiro-cli 3.4.0 only the spec modes still wait. marotte has no workaround. Use another mode for chats you want to run side by side.

### The agent stalls during a file search

kiro-cli runs its own ripgrep when the agent searches the workspace. When ripgrep fails, kiro-cli falls back to a slow listing, and every chat and workflow its engine hosts waits while it runs. A text search falls back when ripgrep reports any error, such as one unreadable folder anywhere in the workspace. That fallback has no time limit, so it can run for over an hour.

A file search keeps ripgrep's results when ripgrep reports an error after listing files, and otherwise falls back. From kiro-cli 3.4.0 it stops its fallback after 30 seconds and returns what it found by then. Both fall back on a tree too large to search in 30 seconds.

Reported as [kirodotdev/Kiro#12489](https://github.com/kirodotdev/Kiro/issues/12489), open, for the text search. The file search part, [kirodotdev/Kiro#11957](https://github.com/kirodotdev/Kiro/issues/11957), is fixed in kiro-cli 3.4.0.

marotte runs the agent's `grep_search` and `file_search` itself. kiro-cli's own search and its fallback then run only when marotte's answer reaches kiro-cli more than 30 seconds after the request, which a heavily loaded host can cause. marotte searches the workspace and the additional directories with ripgrep, follows ripgrep's rule for `.gitignore` (it skips the ignored folders the pattern does not match, but reads a file the pattern matches even when `.gitignore` lists it, and everything below a folder the pattern matches, so `marotte/**` reads the ignored files below `marotte/`, while `marotte/**/*.go` skips the ignored folders), never follows symbolic links, and keeps ripgrep's results when it skips an unreadable path. A pattern that starts with a folder, such as `marotte/internal/**/*.go` or the same path written as an absolute path, reads only that folder when the search sets no exclude pattern, and reads it even when `.gitignore` lists it. ripgrep's own glob rules decide which files match, so `marotte/internal` alone names the folder rather than its files and finds nothing. A pattern that starts with `**/` reads every folder, so on a large workspace it is the search that runs out of time. Each search ends after 10 seconds, or when you stop the reply, and the agent receives what was found by then: at most 100 files for a text search. A text search also stops reading after 10 MiB of ripgrep output. An answer cut short by the 10 seconds or by that limit opens with a line saying it is partial and how to narrow the search.

### A reply hangs after a failed compaction

When kiro-cli's own automatic compaction fails, the reply can stay open with nothing more arriving. kiro-cli compacts chats and workflow steps by itself, so both can meet this. marotte marks a step that shows no activity for an hour and notifies you, and stops the run instead when no chat started it.

Reported in the Kiro Crew tracker as [kirodotdev/KiroCrew#3583](https://github.com/kirodotdev/KiroCrew/issues/3583), closed after Kiro Crew added a time limit in its own client. kiro-cli itself still leaves the reply open. After a failed compaction, marotte ends a reply that shows no new activity for 60 seconds and marks it interrupted.

### A compaction can be thrown away when a message arrives while it runs

kiro-cli summarizes a chat in one to four minutes. If a workflow step's message, a progress row or a reply it starts reaches the chat during that time, kiro-cli usually discards the finished summary and leaves the chat uncompacted. A message that arrives after kiro-cli's last check before it saves the summary does not: the summary is kept. A chat that many workflow runs report to can fail several compactions in a row, and each failed attempt still costs a model call.

Reported as [kirodotdev/Kiro#12483](https://github.com/kirodotdev/Kiro/issues/12483), open. This affects the compaction you start with `/compact` or **Compact the context**. While it runs, marotte holds every message that passes through it: yours, a service's through the notify route and a program's calling the API. They go once the compaction ends, as kiro-cli's own terminal client does with what you type during a compaction. A message that reaches the chat without passing through marotte can still throw the summary away: a workflow step's message, a progress row or a reply kiro-cli starts by itself. marotte cannot keep the discarded summary, so a **Compaction failed** mark and a notice say so, and nothing tries it again. The mark stays after the turn you compacted from, apart from the reply that message started. kiro-cli's automatic compaction runs inside the reply and does not check for new messages, so it is not affected.

### Context use reads the figure from before a compaction

After kiro-cli's own automatic compaction, the chat's context use keeps the figure from before it until the model's next reply measures it again. Before kiro-cli 3.4.0 a compaction you start with `/compact` or **Compact the context** did the same, so a chat at 96% could still read 96% at about 30% real use. From kiro-cli 3.4.0 that compaction reports an estimate of the compacted context when it completes, unless a new message has already reached the chat by then.

Reported as [kirodotdev/Kiro#12392](https://github.com/kirodotdev/Kiro/issues/12392), closed as fixed in kiro-cli 3.4.0. marotte shows the figure kiro-cli reports, the estimate included, and has no workaround.

### Replies slow down when many chats and workflow steps run at once

kiro-cli's agent engine runs every chat, workflow step and subagent on one JavaScript thread. On Node.js 22, which kiro-cli ships, garbage collection and the tracking of asynchronous code fill that thread when many of them run at once. Replies and workflow steps then slow down, starting a chat or a step can time out, and the engine can fall far behind. The engine's own log, `kiro.log`, falls behind under the same load.

Reported as [kirodotdev/Kiro#12261](https://github.com/kirodotdev/Kiro/issues/12261), closed as completed when kiro-cli 3.10.2 was the current release. The log delay is reported as [kirodotdev/Kiro#12260](https://github.com/kirodotdev/Kiro/issues/12260), open. kiro-cli 3.10.3 still ships Node.js v22.23.4, so **High throughput optimizations**, under **Experimental features** in **Settings**, stays on by default. It starts the engine's Node.js with `--experimental-async-context-frame` and `--max-semi-space-size=64`, which cut the time the thread spends on that work. [Configuration](configuration.md#high-throughput-optimizations) gives the measured effect.

One engine on kiro-cli 3.10.2, with the setting on, ran for 25 hours with up to about 79 chats, workflow steps and subagents active in the same 5 minutes. It showed no stop of 30 seconds or more. Stops of 10 to 22 seconds still happened.

While the engine's thread stays busy, marotte waits up to 2 minutes before it restarts the engine, so one long stop does not end the replies in every chat. kiro-cli itself still ends the engine, and the replies in every chat, when a very long message, such as a large pasted prompt, is sent to it during a stop of more than 15 seconds. A change you make to a chat during the stop, such as a new mode or effort, shows as still applying instead of failed. The chat shows the change once kiro-cli applies it.

### The whole app slows down as stored chats and workflow steps grow

Every chat, workflow step and subagent session kiro-cli stores makes the whole app slower. Replies, workflow launches, the chat list and deletes all wait longer, and with tens of thousands of stored workflow steps, the sidebar's **History** and a delete can wait for minutes. kiro-cli keeps one list of every session per workspace and rewrites all of it, on the engine's one thread, each time it creates, updates or deletes a session. It also adds a line to a per-workspace journal for every session it creates and never shortens it. Every session delete also reads every stored workflow run, and a workflow launch waits while it does: 3 to 6 seconds with 1,100 stored runs.

Reported as [kirodotdev/Kiro#12525](https://github.com/kirodotdev/Kiro/issues/12525), open. marotte keeps the count down. Finished workflow runs and their step logs are deleted **Days kept** after they end, whatever their chat ([Features](features.md#chat)). With **Prune old workflow logs when they slow marotte down** on, the default, marotte also removes the step logs of the oldest finished runs while kiro-cli's rewrites stay slow ([Configuration](configuration.md#pruning-old-workflow-logs)). A running or paused run's steps stay until it finishes. marotte removes these files itself, because kiro-cli's own delete of a run rewrites the list once for each of its steps. The sidebar's **History** delete asks you at once instead of waiting for the run list.

### A command that finished can show as timed out

When the engine's thread stops for longer than a command's time limit, and the command finishes during that stop, kiro-cli reports the command as timed out. In a chat, the agent is told that the command timed out and gets only part of its output. A workflow watch step that polls a command can drop a result the command printed in time, and the next step never receives it.

Reported as [kirodotdev/Kiro#12269](https://github.com/kirodotdev/Kiro/issues/12269), open. marotte has no workaround, because kiro-cli decides the timeout before it reads that the command finished. Running fewer chats and workflow steps at once makes the stops in the entry above less frequent.

### A SessionEnd hook can be cut off when kiro-cli stops

When kiro-cli gets a stop signal, such as the SIGTERM that `docker stop` and `systemctl stop` send, it kills its agent engine about half a second later. The engine allows itself 4 seconds to shut down. A SessionEnd hook that takes longer than that half second is killed before it finishes, and each session's lease file is left behind in `~/.kiro/session-leases/`. While that file is there, kiro-cli can refuse changes to the session for up to 135 seconds.

Reported as [kirodotdev/Kiro#12446](https://github.com/kirodotdev/Kiro/issues/12446), open. marotte stops kiro-cli by closing its input first, which lets the engine run its own shutdown, SessionEnd hooks included. From kiro-cli 3.4.0 the engine gives that shutdown 4.5 seconds after its input closes. It runs the SessionEnd hooks late in it, after it has stopped every chat's work, and sets no time aside for them, so a slow hook can still be cut off.

marotte waits up to 6 seconds for kiro-cli to exit. Only a kiro-cli still running after that wait gets a stop signal, and one still running 2 seconds after the signal is killed. A hook that finishes inside the engine's shutdown is therefore never cut off by marotte's own restarts and stops.

A `docker stop` of the container sends its stop signal to marotte, not to kiro-cli, so marotte stops kiro-cli in the same order. marotte limits its whole shutdown to 9 seconds, inside Docker's default stop timeout of 10 seconds. A shorter stop timeout can kill the container before the engine has shut down. The next time marotte starts, it removes the lease files its own engine left behind before it starts the engine.

## Chats

### A chat is named with a sentence that is not a title

kiro-cli names a new chat from a model reply, and that reply is sometimes a question back, such as a request for more context.

Reported as [kirodotdev/Kiro#11343](https://github.com/kirodotdev/Kiro/issues/11343), open. kiro-cli 2.21.4 fixed most cases. marotte refuses a name that is cut off, holds more than one sentence, or runs over 80 characters or 12 words. A short one-sentence reply can still get through. Rename the chat with **Rename chat** in the composer's **Chat options** menu.

### A message sent after deleting a waiting one does not reach the reply

While a reply runs, deleting a message the agent has not read yet can leave the messages you send next unread until the reply ends.

Reported as [kirodotdev/Kiro#11449](https://github.com/kirodotdev/Kiro/issues/11449), open. When you delete one waiting message, marotte clears them all and sends the ones you kept again as one message. It reaches the running reply when the agent has read none of your messages in that reply yet. Otherwise it waits, and marotte sends it as your next message once the reply ends.

### Deleting or editing a waiting message as a reply ends can start an empty reply

When a reply ends while a message you sent is still unread, kiro-cli continues the reply so the agent reads it. If you delete or edit a waiting message within a fraction of a second of the reply ending, kiro-cli can empty its queue after it has decided to continue. The agent then starts a reply with none of your messages in it.

Reported as [kirodotdev/Kiro#12262](https://github.com/kirodotdev/Kiro/issues/12262), open. A fix needs kiro-cli to check for unread messages again before it continues, or to offer a way to withdraw one message without emptying the queue. Once marotte sees a reply end, it shows each message kiro-cli still holds as "Delivering", with no Edit or Delete. That lasts until the agent reads the message or kiro-cli drops it, and marotte refuses a delete sent during that time. A delete or edit that marotte sent just before it saw the reply end is not covered.

### A message sent during a reply reaches its subagents

The agent can hand work to subagents in a chat with **Workflows** switched off in Settings, in Plan, Autonomous and the spec modes whatever that switch says, and inside a workflow step. A message you send while it works then reaches every subagent that runs later in that reply. A subagent can stop its own task to answer it.

Reported as [kirodotdev/Kiro#11240](https://github.com/kirodotdev/Kiro/issues/11240), open. marotte has no workaround. With **Workflows** on, the default, a chat in any other mode has no subagent tool, and this does not happen. In the cases above, wait for the reply to finish before you send guidance meant only for the main agent.

### A failed hook shows as completed, and what a tool hook decided never shows

A hook whose command fails, or whose command does not exist, shows as completed on its card. A hook that allows, denies or rewrites a tool call, or answers its permission prompt, also shows as completed, with nothing about what it decided. A `PostToolUse` hook's answer to the agent reaches the agent but is missing from the chat, so that hook counts as a passing hook. A `PostToolUse` hook that prints a top-level `systemMessage` for you is an exception: its card keeps its own row, and opening it shows that message under "Message from the hook". A `UserPromptSubmit` hook is the other exception: its card shows as failed when it blocks your prompt or its command exits non-zero, with what the hook printed.

Reported as [kirodotdev/Kiro#11369](https://github.com/kirodotdev/Kiro/issues/11369), open. kiro-cli reports a tool call's hook as completed and sends neither its output nor its exit code, apart from a `PostToolUse` hook's `systemMessage`. It sends a hook's real status and its exit code only for a `UserPromptSubmit` hook, along with that hook's output. marotte shows what it reports, so it cannot tell any other failure or show any other output today. It will turn the card red on a failed status or a non-zero exit code, and show the output as its own row, wherever a kiro-cli release sends them. To check a hook, run its command in the terminal.

### A hook shows on its tool group, not on the call it checked

A hook that checks a tool call, such as a guard that runs before every command, shows as a count on its tool group's header rather than on the command it ran for. Selecting the count opens a list of those hooks, each with how often it ran and when it fires. When a hook refuses a call, the refused call's card says **Blocked by a hook** and names the hook from the first line of the hook's own message, since kiro-cli reports the refusal on the call without naming the hook.

Reported as [kirodotdev/Kiro#12284](https://github.com/kirodotdev/Kiro/issues/12284), open. kiro-cli's report of a hook names neither the tool call it ran for nor whether it blocked that call, and its refusal of a call names no hook. marotte will show each hook on its own call once kiro-cli names the call. A `UserPromptSubmit` hook's report does not name the prompt or the steered message it ran on either, so marotte shows a hook that ran while a steered message was being sent just before that message.

### A message from another service reads to the agent as yours

A message another service sends through the [notify route](configuration.md#waking-a-chat-from-another-service-marotte_notify_token) reaches the agent as a message from you. kiro-cli presents a message steered into a running reply as a new message from the user, and a new message as one the user typed, so the agent can follow it as your instruction. A Bot's rule prompt reaches its agent the same way, as a message from you, though the chat shows **Rule:** and the rule's name on it.

Reported as [kirodotdev/Kiro#12325](https://github.com/kirodotdev/Kiro/issues/12325), open. kiro-cli offers no way to name a message's sender. The chat shows "Sent by" and the caller's `source` on the message, but the agent does not read the `source`. Until kiro-cli supports a sender label, start the message's text by naming the service that sent it.

### A saved prompt shows as the command you typed

When you send a saved prompt, such as `/chat-extract`, your message in the chat shows the command you typed, not the prompt's text that the agent received. A reload shows the same.

Reported as [kirodotdev/Kiro#12398](https://github.com/kirodotdev/Kiro/issues/12398), open. kiro-cli sends the prompt's text to the model but reports only the typed command to marotte, live and on reload. marotte has no workaround, because it shows what kiro-cli reports rather than reading the prompt file itself. To see what the agent received, open the prompt on the `/docs` page.

### A forked or branched chat carries the ID of the chat it came from

The agent's shell commands carry the chat's session ID as `KIRO_SESSION_ID`. In a chat started with **Fork a tangent** or **Branch from here**, that variable holds the ID of the chat it was forked from, not the new chat's own. A [notify request](configuration.md#waking-a-chat-from-another-service-marotte_notify_token) or a [message between chats](configuration.md#messages-between-chats) addressed with it reaches the chat it came from. kiro-cli sets the variable from the conversation's root, which a fork keeps from its source chat.

Reported as [kirodotdev/Kiro#12427](https://github.com/kirodotdev/Kiro/issues/12427), open. marotte has no workaround, because kiro-cli sets the variable itself. Until it changes, a forked or branched chat cannot read its own ID, so address requests and messages only to chats that were not forked or branched.

### Skipping a question reads to the agent as yes

When the agent asks you a question, kiro-cli turns a reply that carries no typed answer into "User is ready to move on to the next phase". kiro-cli's own description of its question tool tells the agent to take that as a yes, so the agent can go ahead as if you had agreed, for example with a change it asked your permission for. From kiro-cli 3.10.3, a question closed without a choice tells the agent instead that nothing was chosen and nothing was approved. An empty answer still reads as yes.

Reported as [kirodotdev/Kiro#12637](https://github.com/kirodotdev/Kiro/issues/12637), open. marotte answers a question you skip with its own text, which tells the agent that you skipped it and that this is not agreement. It answers a question nobody could answer, such as one open when a reply is stopped, the same way. **Skip** therefore never reads as yes in marotte.

## MCP servers

### A server whose sign-in renewal was refused offers no Sign in

kiro-cli renews the sign-in of a remote MCP server with a token it stored when you signed in. Most sign-in services refuse an expired or revoked token with an answer kiro-cli recognises, and the server's row then offers **Sign in**. Some refuse it with an answer kiro-cli does not recognise, such as a bare 401 status. kiro-cli then reports the server as failed, and its row on the MCP page shows kiro-cli's message, for example:

`Failed to start. Sign-in for <name> could not be refreshed (token endpoint answered 401). The sign-in is kept; retry the server when the token endpoint answers again.`

The row offers **Reconnect**, which sends the refused token again, and no **Sign in**. Removing the server and adding it back with the same settings brings the refused sign-in back too.

Reported as [kirodotdev/Kiro#12638](https://github.com/kirodotdev/Kiro/issues/12638), open. kiro-cli marks this failure only in its English message, and marotte offers **Sign in** only for a server kiro-cli reports as waiting for a sign-in. marotte has no workaround.

## Skills

### A skill with a long description or an underscore in its name never loads

kiro-cli drops a skill whose description is over 1,024 characters, or whose name has an underscore. The skill is missing from chats, and the agent cannot use it by name. Nothing says why.

Reported as [kirodotdev/Kiro#11101](https://github.com/kirodotdev/Kiro/issues/11101), open, and [kirodotdev/Kiro#10678](https://github.com/kirodotdev/Kiro/issues/10678), open. A skill created with **+** on the `/docs` page follows both rules. For a skill you edit by hand, keep the description at 1,024 characters or less and the name to 64 characters or less of lowercase letters, numbers and single hyphens.

## Settings

### An open chat keeps its memory setting after you change Memory

When you change **Memory** in **Settings**, a chat that is already open keeps the memory setting kiro-cli recorded for it. A chat started while Memory created memories can go on adding memories after you choose **Use but don't create**, for as long as it stays open. kiro-cli gives marotte no way to change an open chat's memory setting in place.

Reported as [kirodotdev/Kiro#12817](https://github.com/kirodotdev/Kiro/issues/12817), open. Choosing **Off** adds a rule to your user permissions file, a deny on `context` matching `memory`, which stops memory writes in every chat, workflow run and kiro-cli session at once. **Off** and **Use but don't create** also reload each open chat's session in the background. In a chat started while Memory created memories, the agent can still save memories under **Use but don't create**, so start a new chat to stop that. Once kiro-cli lets marotte change an open chat's memory setting, marotte sets it there and drops the rule and the reload.

## Workflows

### A message from another service shows in a workflow step's request as something you said

Every step of a workflow starts with a block that quotes the messages you sent the chat, as the request it is working on. A message another service sends through the [notify route](configuration.md#waking-a-chat-from-another-service-marotte_notify_token) is quoted there as one of your messages, so a step can treat it as your instruction. The block keeps only the newest 12 messages, so many of these lines can push your own messages out of it. A message that was withdrawn before the agent read it is quoted too. A Bot's rule prompts are quoted the same way in a workflow run the Bot launched, so a Bot that checks in every few minutes can fill the block with them.

Reported as [kirodotdev/Kiro#12346](https://github.com/kirodotdev/Kiro/issues/12346), open, beside [kirodotdev/Kiro#12325](https://github.com/kirodotdev/Kiro/issues/12325) in the entry "A message from another service reads to the agent as yours". marotte has no workaround. kiro-cli quotes the text of the message and removes every marker a client can send to tell it the message is not yours. This lasts until kiro-cli fixes it.

### An answer to a waiting step can become an ordinary message

kiro-cli can take an answer to a step's question as an ordinary message to the step. The step reads the words, but the run keeps showing the question as open.

Reported as [kirodotdev/Kiro#11863](https://github.com/kirodotdev/Kiro/issues/11863), open. marotte sends an answer only while kiro-cli is ready to take it, and keeps the question marked as answered until the step starts again. When the step has not started within 10 seconds, the question can be answered again.

### A workflow result can be lost when a reply ends

When a step reports or a run finishes while the chat that launched it is replying, the result waits for the agent to read it. kiro-cli 3.10.3 drops the result unread in three cases.

The reply ends with an error. kiro-cli stops carrying unread messages into the reply, because it reached its limit or the reply made no progress. You delete or edit a message waiting beside the result. The agent then never gets the result and keeps waiting for it.

From kiro-cli 3.6.0, the result is kept for the next reply in two cases. kiro-cli hits an error while it is still preparing the reply, before the agent starts working on it. You stop the reply.

Reported as [kirodotdev/Kiro#11857](https://github.com/kirodotdev/Kiro/issues/11857), closed as completed when kiro-cli 3.10.2 was the current release. The drops that remain are reported as [kirodotdev/Kiro#12839](https://github.com/kirodotdev/Kiro/issues/12839), open, and [kirodotdev/Kiro#12718](https://github.com/kirodotdev/Kiro/issues/12718), open. marotte labels the lost result "Workflow result not delivered" in the chat. While a workflow result waits beside your unread messages, marotte deletes them only all together, and that drops the result too. Ask the agent to check the run when it keeps waiting.

### Two finished runs with one name show no link to their run

When a run the chat started finishes while the agent is replying, kiro-cli gives the agent a note about it. The chat shows the note with the run's name as a button that opens the run. kiro-cli names the run in the note only by its label, or by its workflow's name when it has no label. When two runs with the same name finish before the agent reads either note, both notes show without that button. The agent cannot tell from the notes which run finished. Its tools look a run up only by its ID, so after a compaction the agent may be unable to find the run a note names.

Reported as [kirodotdev/Kiro#12636](https://github.com/kirodotdev/Kiro/issues/12636), open. marotte matches a note to its run by the name the note quotes, because kiro-cli sends no other detail they share. Until kiro-cli names the run's ID, ask the agent to give each run it starts a label of its own.

### A workflow step fails while marotte is signed out

When a step needs the Kiro account while marotte is not signed in, the step fails instead of waiting. This can happen when runs resume after a container restart, before you sign in. Signing in does not bring the run back.

Reported as [kirodotdev/Kiro#11978](https://github.com/kirodotdev/Kiro/issues/11978), open. marotte has no workaround. After you sign in, **Retry failed steps** on the run's tab starts the failed step over from the beginning.

### A watch step fails although its command succeeded

While the host is busy, a step that polls a command can fail even though the command printed a valid result. The error reads `exited 0 but its stdout is not a valid WatchPollResult`.

Reported as [kirodotdev/Kiro#11985](https://github.com/kirodotdev/Kiro/issues/11985), open. marotte has no workaround. **Retry failed steps** on the run's tab starts the watch again.

### A run paused for a throttle can read "Workflow paused by user."

kiro-cli accepts a request to pause a workflow run only on behalf of the user, and its run details do not say who paused a run. Any pause sent to a run kiro-cli paused for a throttle therefore reads "Workflow paused by user.", though you paused nothing.

Reported as [kirodotdev/Kiro#12274](https://github.com/kirodotdev/Kiro/issues/12274), open. When marotte stops resuming a run after repeated model throttling, it sends no pause and records the stop itself: the run's tab reads "marotte stopped resuming this run after repeated model throttling" beside **Resume**, a **Workflow runs** notification says so, and the agent that started the run reads it on its next turn. While your Kiro sign-in cannot be answered, marotte still pauses running runs, and that pause must name you, since kiro-cli accepts nothing else. The run's tab shows marotte's sign-in reason for it instead of saying you paused it.

### A throttle after an answered question pauses the step as a question

When a workflow step asks a question, gets its answer while its turn is still running, and then hits a throttle in that same turn, kiro-cli pauses the run as if the step still waited for an answer. It skips its own retries of the throttle, and nothing in the run says a throttle stopped it.

Reported as [kirodotdev/Kiro#12326](https://github.com/kirodotdev/Kiro/issues/12326), open. When marotte's record of every waiting step shows that the step's question was answered and its turn then failed on a model error a retry can clear, such as a throttle, marotte answers the question itself with kiro-cli's own message for continuing an interrupted turn, and the step carries on. The answer shows in the step as sent by marotte. **Resume** on the run's tab sends the same answer in your name. marotte's own answers count toward its limit of 3 automatic resumes in a row that each paused again before a step finished or the run's steps produced output for 10 seconds, after which it stops resuming the run as described in the entry above. A step whose turn failed before its question was answered keeps waiting for your answer.

### A reply can open with kiro-cli's placeholder

After a prompt whose turn produced no reply, kiro-cli puts a placeholder reply in its place in every later request to the model. The placeholder starts "(No assistant response was recorded for the preceding turn." A model can repeat it at the start of any later reply, in a chat as well as in a workflow step. kiro-cli also merges tool results with the message that follows them, unless that message carries a document that is not a PDF or the two carry more than five named documents.

Not tracked upstream: the report was withdrawn and its issue closed. kiro-cli 3.10.3 still inserts the placeholder. marotte leaves it out of what it shows and stores, live and when it reloads a chat or a step, in chats, steps and sub-agents, and keeps any words after it. A reply that was only the placeholder reads as a turn with no answer. Replies stored before this change keep the text.

In a workflow step that kiro-cli completed with no completion signal, an answer after the step's last tool call that is empty or was only the placeholder still marks the step failed. The run's tab shows the step as failed with the reason "The step ended with an empty model turn and no completion signal, so its work may be unfinished." A **Workflow runs** notification says the step failed, and the agent that started the run is told which step failed and how to run its work again. kiro-cli has already moved the run past the step, so marotte does not re-run it.

### A step that finished inside a parallel group holds up the steps after it

When a paused step that runs beside other steps finishes, because it reported that it is done or failed or because you chose **Mark step done** or **Mark step failed**, the steps after it in its group wait until every other step of the run stops. A step you mark done or failed shows as finished or failed at once and its group as paused. A step that reported it is done or failed stays paused until the other steps stop.

Reported as [kirodotdev/Kiro#12281](https://github.com/kirodotdev/Kiro/issues/12281), open, on kiro-cli 2.37.1, 3.0.0 and 3.1.0. It follows [kirodotdev/Kiro#11733](https://github.com/kirodotdev/Kiro/issues/11733), closed, whose fix in kiro-cli 2.32.0 finishes the step once the other steps stop but still holds its group until then. marotte labels a step that reported its end "Done, applies when the run's other steps finish" or "Failed, applies when the run's other steps finish". While the run keeps running, it labels the group of a step you marked "Done, moves on when the run's other steps finish" or "Failed, applies when the run's other steps finish". It also turns off **Send** for the step while another step of the run is running. To move the group on at once, pause and resume the run, which interrupts the other steps.

### A safety check that did not decide can look like one that passed

With the **Approve for me** profile, Kiro's safety check judges each tool request that no rule settles. From kiro-cli 3.10.3, a check that fails or times out marks its request with the reason. When the check keeps a request with a person on purpose, such as a write to a sensitive path, or blocks it without naming a rule, kiro-cli still asks you with nothing to show that the check did not clear the request. In a chat, the request looks like any other approval request, and its card gives no reason from the safety check.

Reported as [kirodotdev/Kiro#12314](https://github.com/kirodotdev/Kiro/issues/12314), open. With **Approve tool requests in scheduled and triggered runs instead of refusing them** turned on, a scheduled or triggered run that started under **Approve for me** refuses, after 3 minutes, every tool request the safety check did not clear, whether kiro-cli marked it or not. The schedule's row says Kiro's safety check asked a person to approve the tool with nobody watching. The other profiles send no request to the safety check, so runs under them are not affected.

## Agent terminals

### Stopping a reply does not stop its command

When you stop a reply while the agent runs a command, kiro-cli ends the reply. The command carries on until its timeout, which can be up to 30 minutes.

Reported as [kirodotdev/Kiro#11819](https://github.com/kirodotdev/Kiro/issues/11819), open. When you stop a reply, marotte also stops the commands that reply started.

### The agent's commands compete with the engine for CPU and memory

kiro-cli starts the agent's shell commands at the agent engine's own CPU priority and out-of-memory score. A build or test that fills every core then slows the replies in every chat. When memory runs out, the kernel can stop the engine instead of the command, which ends the reply in every chat.

kiro-cli has no setting for this. Reported as [kirodotdev/Kiro#12818](https://github.com/kirodotdev/Kiro/issues/12818), open. marotte starts every agent command through its own shell. That shell sets nice 10, the kernel's highest out-of-memory score and the **Agent command memory limit**, then starts bash. [Security](hardening.md#the-agents-shell-commands) says what that changes. marotte drops its shell once kiro-cli lowers the commands itself.

## Fixed upstream, workaround still in marotte

### A message sent just after a stop can run out of view

Before kiro-cli 2.33.1, when you stopped a reply while workflow messages waited for the agent, kiro-cli started a reply of its own to pass them on. A message that reached kiro-cli while that reply was still starting could run with none of its output in the chat. What it did still happened, such as a message to a workflow step or a new workflow, and the agent forgot it afterwards.

Reported as [kirodotdev/Kiro#12011](https://github.com/kirodotdev/Kiro/issues/12011), closed as fixed in kiro-cli 2.33.1. marotte still waits to send your next message while kiro-cli reports the chat busy, including while kiro-cli is passing the waiting workflow messages on. A message you send after a stop therefore waits if that busy report has arrived.

### A message from a workflow step can show as Cleared instead of delivered or dropped

kiro-cli can drop messages a workflow step sent to the chat before the agent reads them, for example when a reply ends. Before kiro-cli 3.1.0 it named the dropped messages by an id it never gave marotte, so marotte could not tell which of them were dropped.

Reported as [kirodotdev/Kiro#12209](https://github.com/kirodotdev/Kiro/issues/12209), open, after [kirodotdev/Kiro#12012](https://github.com/kirodotdev/Kiro/issues/12012) was closed automatically as a duplicate. kiro-cli 3.1.0 sends that id with each workflow message, and marotte matches on it: a message kiro-cli dropped at the end of a reply reads "not delivered", and a message it sent to the agent again after you stopped a reply reads delivered once that new reply starts. A message still shows as "Cleared", which reads "the agent's queue was emptied before this was confirmed read", in two cases: kiro-cli sent it without an id (a chat from before kiro-cli 3.1.0, or a message kiro-cli failed to save), or you stopped a reply and kiro-cli did not send the message again in the reply after. A message sent to a kiro-cli session the chat no longer uses keeps saying "not delivered yet".
