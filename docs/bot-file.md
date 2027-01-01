# The Bot file

A Bot file holds one Bot's setup: its name, goal, steering, memory switch, model, effort, **Supervised** switch and rules. It holds nothing the Bot or marotte did since. You get one from **Export Bot file**, and **Import a Bot file…** turns one into a new Bot on any marotte. marotte also keeps each Bot's file beside its chat, so a backup of `/config` holds every Bot as a file you can read and import.

## Export and import

**Export Bot file** is the last row of **This Bot** on a started Bot's Advanced page, and in the menu of the Bot's tab in the sidebar, after **Export as JSON**. It downloads `<name>-<chat id>.marotte-bot.json`. It exports the saved Bot, so press **Save changes** first to include changes you are still making. A draft has no export, since it holds nothing you set up until **Create Bot**.

**Import a Bot file…** sits under **Advanced setup** on a new Bot's draft. It reads the file into that draft and opens the Advanced page so you can check everything before you press **Create Bot**. Nothing is saved, and nothing runs, until you press it. A started Bot never takes an import: press **New Bot** and import there. When the draft already holds changes, marotte asks first, since the file replaces them.

The file's goal, steering and rule prompts become the new Bot's instructions, so import files only from people you trust, and read them on the Advanced page before you press **Create Bot**. marotte changes a few things as it reads a file, and says so beside each field:

- A model your plan does not offer here is replaced by the draft's own model.
- An effort the model does not offer is replaced by the one marotte picks for that model, or by none when the model has no effort setting.
- A file that turns **Supervised** off leaves it on. Turn it off yourself if you want it off.
- A rule that watches a Git account this marotte does not have keeps it. It works once you connect that account, or pick another one.

A file that marotte cannot import shows the first problem with where it is, such as "rule 3, trigger 1", and how many others there are, and leaves the draft as it was. A file over 4 MB is refused before it is read. A setup larger than one save holds (1 MB) is refused too: remove some rules from the file.

## Bringing a Bot back from a backup

Restoring the whole of `/config` restores every Bot as it was, its memory file with it. To bring back one Bot, or move it to another marotte, import its `chats/<chat id>/bot.json` from the backup into a new Bot's draft. The new Bot starts with a fresh memory file: a Bot file never holds the Bot's notes. The old notes stay in the backup as `chats/<chat id>/memory/memory.md`, a Markdown file you can read and copy.

`bot.json` is a copy: marotte writes it each time the Bot's setup changes, and at start, and never reads it. The Bot's record in marotte's database is what marotte runs. Editing `bot.json` changes nothing until you import the edited file.

## The format

The file is JSON, written with two-space indents, members in the order below, and `&`, `<` and `>` as themselves. Every file marotte writes is under 4 MB.

```json
{
  "format": "marotte-bot",
  "version": "1.3",
  "name": "CI watcher",
  "goal": "Keep CI green on cplieger/marotte and tell me what breaks.",
  "steering": "Answer in English.",
  "memory": true,
  "model": "claude-sonnet-4.5",
  "effort": "high",
  "supervised": false,
  "rules": [
    {
      "id": "r7k2mq4xwz3a5b6c7d8e9f0g1h",
      "spec": {
        "name": "Check in on the goal",
        "enabled": true,
        "prompt": "Re-read your goal and your memory file, check the workflows you launched, then take the next step toward the goal. If nothing is due, answer in one line and stop.",
        "triggers": [
          {
            "id": "t3n5p7r9s2u4w",
            "kind": "every",
            "every": {
              "anchor": "idle",
              "minutes": 120
            }
          }
        ]
      }
    }
  ]
}
```

| Member | Required | What it holds |
| --- | --- | --- |
| `format` | yes | Always `marotte-bot`. A file without it, such as a chat's **Export as JSON**, is not a Bot file |
| `version` | yes | The format's version, two numbers joined by a dot, `1.3` today (see [Versions](#versions)) |
| `name` | yes | The Bot's name |
| `goal` | yes | What the Bot works toward, up to 8 KB. An empty goal imports, and **Create Bot** then asks for one |
| `steering` | no | The Bot's custom steering, up to 64 KB. Left out when empty |
| `memory` | yes | `true` when the Bot keeps a memory file |
| `model` | yes | The model id the Bot's next turn runs on, or `""` for the default model |
| `effort` | no | The effort level, such as `high`, or `off`. Left out when the Bot has none |
| `supervised` | yes | The **Supervised** switch |
| `rules` | yes | Up to 20 rules, in order. Each is `{"id", "spec"}`: the rule's id and its setup |

The goal and steering take any text but control characters other than line breaks and tabs.

A rule's `spec` has `name` (up to 80 characters), `enabled`, `prompt` (the message the rule sends, up to 8 KB), `triggers` (up to 8) and an optional `condition`. A trigger has an `id`, a `kind` and the member named by its kind:

- `every`: `{"minutes", "anchor"}`, every 5 minutes to 7 days. `anchor` is `idle` to count from the Bot's last reply, or `last` to count from the last check.
- `at`: `{"days", "time"}` with `time` as `HH:MM` on the server's clock. `days` is `daily`, `weekdays` with `weekdays` listing days from 0 (Sunday) to 6, or `monthly` with `month_day` from 1 to 31, or -1 for the month's last day.
- `run_concluded`: a workflow run or pipeline ends. Its member is `git`: `{"connection", "repo", "results", "minutes"}`, with `workflow`, `branch` and `outsiders` where you want them. `connection` names the account by its kind of site and its host, such as `github:github.com`. `repo` is the repository's path, such as `octocat/hello`. `results` lists one or more of `failure`, `success`, `cancelled` and `skipped`. `minutes` is the time between two looks, 2 to 60. `workflow` is a workflow file's name, which GitLab does not have. `"outsiders": true` counts the runs too that a pull request, a merge queue or a comment started.
- `pr_opened` and `issue_opened`: a pull request or an issue opens. Their member is `git`: `{"connection", "authors", "minutes"}` with either `repo` or `owner`, which watches every repository of that owner. `authors` lists 1 to 50 logins whose own count.
- `pr_labeled` and `issue_labeled`: an open pull request or issue gets a label. Their member is `git`: `{"connection", "label", "minutes"}` with either `repo` or `owner`. `label` is the label's name.
- `release_published`: a release comes out. Its member is `git`: `{"connection", "repo", "minutes"}`. `"prereleases": true` counts early versions too. GitLab marks none, so every release there counts.
- `forge_reconnect`: a Git account has to sign in again. Its member is `git`: `{"connection"}` names one account, and `{}` watches any account.

A trigger of any kind but `every` and `at` needs `limits`: `{"hold", "max_per_hour", "max_per_day", "hold_cap"}`. `max_per_hour` is 1 to 60 prompts. `max_per_day` is up to 1440 prompts, left out for no daily limit. `hold_cap` is how many waiting events the trigger keeps, 1 to 25. `hold` is `fifo` to keep them all up to that number, or `newest` to keep only the newest.

A `condition` is a group, `{"op": "all" | "any", "children": [...]}`, nested up to 4 deep with up to 12 items in each, or one item, `{"leaf": {"kind", "not", ...}}`, up to 24 in a rule. `not: true` turns an item into its negative.

Rule and trigger ids are 1 to 32 letters, digits, `-` or `_`, each used once in the file. A condition names a rule's triggers by these ids. Import replaces every id with a new one, so a file imported twice, or beside the Bot it came from, shares no id with it.

### What a Bot file never holds

- What the Bot did: no session, timestamps, rule status, waiting events, next run or pause, no transcript, and not which agent made or changed it.
- Settings that belong to this marotte, such as **Unattended Bot turns**, notifications or the Permission profile.
- The Bot's memory notes. A file with a `memory_notes` member, or any member not listed here, is refused.
- A secret. A trigger whose kind holds one has its secret left out and `"secret": "not_exported"` in its place, so you can see a secret existed. The Bot an import creates gets a new one. A file with any other `secret` value is refused.

### Versions

The minor number goes up when the format gains something an older marotte can refuse by name: a trigger kind, a condition item, an operator or other value, an optional member, or a higher limit. The major number goes up when a member is renamed, removed or retyped, when a member or value changes meaning, or when a limit is lowered.

marotte imports a file whose major number it knows. A file with a higher minor number imports when it uses nothing this marotte lacks, and otherwise names the setting this marotte does not know. A file with a higher major number is refused with a request to update marotte.
