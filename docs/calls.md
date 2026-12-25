# Calls for agents and programs

An agent or a script can use marotte without its page. It runs `marotte` inside the container:

```sh
marotte calls                                    # every call, its permission and what it does
marotte calls chats.send                         # what one takes, answers and refuses
marotte call chats.make '{"name": "Release notes"}'
marotte call chats.send '{"id": "c-...", "text": "Write the notes for 1.4", "from": "my script"}'
marotte call chats.wait '{"id": "c-..."}'        # waits up to 50 seconds for the reply
```

From the host, put `docker exec marotte` in front. Every answer is JSON, except the Markdown of `chats.export`. The exit code is 0 when it worked, 1 when marotte refused, 2 for a wrong command line, 3 when marotte does not run, and 4 when it is not sure: look before you repeat.

- **Wait for a reply** by asking `chats.wait` again while `working` is true. When `asking` is true, the agent waits for an answer.
- **Repeat a message safely** by sending it with a `message_id` of your own, best a UUID. The same message with the same id never goes out twice, even when marotte restarted in between. The answer `known` means the chat has it already: read the chat to see what became of it.
- **What is refused:** what only a person may do, such as allowing an agent's work or changing its rules. See [hardening](hardening.md).

This is an early version. It covers chats, more follows, and names can still change.
