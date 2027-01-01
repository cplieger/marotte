package steering

import (
	"context"
	"fmt"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/settings"
)

// BotGuide is what an agent of the chat chatID reads before it sets up or changes a Bot: how, or while the person has
// not allowed it where they can.
func (g *Generator) BotGuide(ctx context.Context, chatID marotte.ChatID) string {
	if !settings.BotsByAgents(ctx, g.configDir) {
		return botGuideOff
	}
	return fmt.Sprintf(botGuideOn, g.serverAddr, chatID, botGuideRule, botGuideEvent)
}

const botGuideOff = `You cannot set up or change a Bot yet. Tell the user that they can allow it in Settings, Permissions, "Agents may set up Bots", or set one up themselves with New Bot in the sidebar.
`

const botGuideRule = `{"name":"Mornings","enabled":true,"prompt":"Read the plan and say what is due today.","triggers":[{"id":"t1","kind":"at","at":{"days":"daily","time":"09:00"}}]}`

const botGuideEvent = `{"name":"New issues","enabled":true,"prompt":"Say in two lines what the new issue asks for.","triggers":[{"id":"t2","kind":"issue_opened","limits":{"hold":"fifo","max_per_hour":12,"hold_cap":10},"git":{"connection":"github:github.com","repo":"octocat/hello","authors":["octocat"],"minutes":5}}]}`

const botGuideOn = `The user allows you to set up, change and start Bots. A Bot works on by itself, on the user's credits, also after this chat is closed: when the user did not ask for one, ask them first.

1. Make a draft. The answer has its id at chat.id. To change a Bot that is there, take its id from http://%[1]s/api/chats instead: a Bot has "bot".

curl -s http://%[1]s/api/command -H 'Content-Type: application/json' -d '{"type":"create_chat","payload":{"bot":true}}'

2. Read its setup, each time before you save.

curl -s http://%[1]s/api/bots/BOT_ID/setup

3. Try a rule. This answers what it would do now, and sends nothing. http://%[1]s/api/bots/rule-catalog has every trigger, each with a sample, and every condition.

curl -s http://%[1]s/api/bots/BOT_ID/rules/test -H 'Content-Type: application/json' -d @- <<'JSON'
{"rule_id":"r1","trigger_id":"t1","sample":{"trigger":"at"},"spec":%[3]s}
JSON

A trigger of any other kind than every and at waits for an event, such as an issue that opens:

%[4]s

- It goes into rules in step 4, beside the other one or alone, with a rule_id of its own. Try it as above, with the sample that the catalog has for its kind.
- It needs limits: how often it may send in an hour, and how many events may wait.
- connection, repo and authors are examples. connection is the id of a connected account in http://%[1]s/api/forges, and minutes how often marotte looks there.
- issue_opened and pr_opened need authors: only what these accounts open wakes the Bot, so that no stranger can. Ask the user whom they mean.
- A trigger's id is its own in the whole Bot, not only in its rule.

4. Save it. "start":true also starts a draft.

curl -s http://%[1]s/api/command -H 'Content-Type: application/json' -d @- <<'JSON'
{"type":"bot_save","chat_id":"BOT_ID","payload":{"chat":"%[2]s","base_version":0,"name":"Morning plan","goal":"Keep the plan of the week up to date.","steering":"Answer in two lines.","memory":true,"rules":[{"rule_id":"r1","spec":%[3]s}],"start":true}}
JSON

- chat is your own chat, as it stands here.
- base_version is bot.spec_version of the setup you just read, 0 in a new draft. On 409 bot_changed read the setup again.
- name, goal, steering and memory are replaced: send back what stays as it is. model and effort may be left out, and then stay.
- Without rules the old ones stay, [] removes them, and a list replaces them all: a rule's id in the setup is its rule_id here. A new draft has one rule that wakes the Bot every two hours.
- A Bot you make gets no more rights than this chat and a new one have. You cannot change a Bot that may do more than this chat, nor turn Supervised off. A Bot cannot set up Bots.

5. Pause it, let it go on, or delete it, with the same address as in step 4. record stands in the setup.

{"type":"bot_set_paused","chat_id":"BOT_ID","payload":{"paused":true}}
{"type":"delete_chat","chat_id":"BOT_ID","payload":{"bot":true,"record":"RECORD"}}

A deleted Bot is gone for good, with its chat and its memory file: ask the user before you delete one you did not make just now.

A refusal says why, and names each field that is wrong. When it is done, tell the user the Bot's name, what it does and when.
`
