package calls

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/cplieger/go/api"
	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/marotte"
)

// Chats reads the stored chats (chat.Store).
type Chats interface {
	List(ctx context.Context) ([]marotte.ChatHeader, error)
	Page(ctx context.Context, id marotte.ChatID, turns int, before string) (*chat.Page, bool, error)
	SearchAll(ctx context.Context, query string) chat.SearchAllResult
	Lookup(ctx context.Context, id marotte.ChatID) (c *marotte.Chat, found bool, err error)
	Markdown(ctx context.Context, id marotte.ChatID) (name, text string, found bool, err error)
}

// Commands runs what changes a chat (agent.Runtime).
type Commands interface {
	// Command runs one command the way POST /api/command does, for a program.
	Command(ctx context.Context, cmd *marotte.ClientCommand) (any, error)
	// AwaitRest waits until the chat runs nothing and nothing in it starts by itself, or until its agent asks
	// something, or until ctx ends.
	AwaitRest(ctx context.Context, id marotte.ChatID) (working, asking bool)
}

// waitFor is how long chats.wait holds the line.
const waitFor = 50 * time.Second

func chatCalls(core Core) []api.Call {
	c := &chats{core}
	return []api.Call{
		{
			Name: "chats.list", Method: http.MethodGet, Path: "/api/chats", Needs: readChats,
			About: "Lists all chats, those that changed last first.", Handle: api.Do(c.list),
		},
		{
			Name: "chats.search", Method: http.MethodGet, Path: "/api/chats/search", Needs: readChats,
			About: "Finds chats by words in their names and messages, the best first.", Handle: api.Do(c.search),
		},
		{
			Name: "chats.read", Method: http.MethodGet, Path: "/api/chats/{id}", Needs: readChats,
			About: "Reads a chat and its newest turns, or with before the turns before that one.",
			Codes: []api.Code{noSuchChat, noSuchTurn}, Handle: api.Do(c.read),
		},
		{
			Name: "chats.export", Method: http.MethodGet, Path: "/api/chats/{id}/export", Needs: readChats,
			About: "Gives the whole chat as one Markdown text, with what its sub-agents did.",
			Codes: []api.Code{noSuchChat}, Types: []string{"text/markdown"}, Handle: api.Do(c.export),
		},
		{
			Name: "chats.make", Method: http.MethodPost, Path: "/api/chats", Needs: writeChats,
			About: "Makes a new chat and opens it on the page.", Codes: changing, Handle: api.Do(c.make),
		},
		{
			Name: "chats.send", Method: http.MethodPost, Path: "/api/chats/{id}/messages", Needs: writeChats,
			About:   "Sends the agent of a chat a message. It answers at once; chats.wait waits for the reply.",
			MaxBody: 1 << 20, Codes: changing, Handle: api.Do(c.send),
		},
		{
			Name: "chats.wait", Method: http.MethodGet, Path: "/api/chats/{id}/rest", Needs: readChats,
			About: "Waits until the agent of a chat is done or asks something, at most 50 seconds, and gives its last turn. " +
				"While working is true, ask again.",
			Hold: waitFor + 10*time.Second, Codes: []api.Code{noSuchChat}, Handle: api.Do(c.wait),
		},
		{
			Name: "chats.stop", Method: http.MethodPost, Path: "/api/chats/{id}/stop", Needs: writeChats,
			About: "Stops the reply that runs in a chat. Messages that wait stay and wait on.", Codes: changing, Handle: api.Do(c.stop),
		},
		{
			Name: "chats.rename", Method: http.MethodPut, Path: "/api/chats/{id}/name", Needs: writeChats,
			About: "Gives a chat another name.", Codes: changing, Handle: api.Do(c.rename),
		},
	}
}

type chats struct{ Core }

// ChatID is the id of a chat. Reading one checks its form, since it names the chat's folder.
type ChatID string

// MarshalText writes the id.
func (id ChatID) MarshalText() ([]byte, error) { return []byte(id), nil }

// UnmarshalText takes an id of the right form.
func (id *ChatID) UnmarshalText(b []byte) error {
	if !ids.ValidChatID(string(b)) {
		return errors.New(ids.ErrMsgInvalidChatID)
	}
	*id = ChatID(b)
	return nil
}

func (id ChatID) core() marotte.ChatID { return marotte.ChatID(id) }

// Chat is one chat, without its talk.
type Chat struct {
	ID    ChatID `json:"id"`
	Name  string `json:"name"`
	Model string `json:"model,omitempty"`
	// Mode is the agent the chat talks to.
	Mode    string    `json:"mode,omitempty"`
	Made    time.Time `json:"made"`
	Changed time.Time `json:"changed"`
	Turns   int       `json:"turns"`
	// Last is how the last finished turn ended.
	Last string `json:"last,omitempty"`
	// Waiting are the messages that were sent and not read yet, the next one first.
	Waiting []WaitingMessage `json:"waiting"`
	Credits float64          `json:"credits"`
	// Bot is set on a chat that starts itself.
	Bot bool `json:"bot"`
}

// WaitingMessage is a message the agent has not read yet.
type WaitingMessage struct {
	MessageID string `json:"message_id"`
	Text      string `json:"text"`
	// Held is set when it does not go out by itself, such as after a stop or a restart.
	Held bool `json:"held"`
}

// ChatList are all chats.
type ChatList struct {
	Chats []Chat `json:"chats"`
}

// ChatTurn is one message with everything the agent did for it.
type ChatTurn struct {
	ID      string    `json:"id"`
	Number  int       `json:"number"`
	Started time.Time `json:"started"`
	// Message is what was sent; empty when the agent began by itself.
	Message string `json:"message,omitempty"`
	// From is the program that sent it; empty for a person.
	From string `json:"from,omitempty"`
	// Ended is how it ended, such as completed, failed or cancelled; empty while it runs.
	Ended string `json:"ended,omitempty"`
	// Failure says why it failed.
	Failure string `json:"failure,omitempty"`
	// Reply is all the text the agent wrote to the person, without its thoughts and tools.
	Reply string `json:"reply"`
	// Entries is everything in order. Only chats.read gives it, and only with entries=true.
	Entries []ChatEntry `json:"entries,omitempty"`
}

// ChatEntry is one thing that happened in a turn.
type ChatEntry struct {
	// Kind says what it is, such as text, thinking, tool_call, tool_result or plan.
	Kind string    `json:"kind"`
	At   time.Time `json:"at"`
	// By is the sub-agent it belongs to; empty for the chat's own agent.
	By string `json:"by,omitempty"`
	// Text is the content of text and thinking.
	Text string `json:"text,omitempty"`
	// Detail is the content of every other kind. Long results are cut.
	Detail json.RawMessage `json:"detail,omitempty"`
}

// ChatPage is a chat with some of its turns, the oldest first.
type ChatPage struct {
	Chat  Chat       `json:"chat"`
	Turns []ChatTurn `json:"turns"`
	// Older is set when there are turns before these.
	Older bool `json:"older"`
	// Working is set while the agent works.
	Working bool `json:"working"`
}

type (
	noInput  struct{}
	chatRead struct {
		ID      ChatID `path:"id"`
		Turns   int    `query:"turns,optional" min:"1" max:"200"` // How many turns; 5 when left out.
		Before  string `query:"before,optional" max:"64"`         // The id of a turn: only turns before it.
		Entries bool   `query:"entries,optional"`                 // Also give everything that happened, not the text alone.
	}
	chatRef struct {
		ID ChatID `path:"id"`
	}
	chatSearch struct {
		Words string `query:"words" min:"1" max:"1000"` // file:, tool: and turn: narrow it down.
	}
)

const usualTurns = 5

func (c *chats) list(ctx context.Context, _ noInput) (ChatList, error) {
	headers, err := c.Chats.List(ctx)
	if err != nil {
		return ChatList{}, err
	}
	out := ChatList{Chats: make([]Chat, 0, len(headers))}
	for i := range headers {
		out.Chats = append(out.Chats, chatOf(&headers[i]))
	}
	return out, nil
}

func (c *chats) read(ctx context.Context, in chatRead) (ChatPage, error) {
	if in.Before != "" && !ids.ValidMessageID(in.Before) {
		return ChatPage{}, api.Refuse(noSuchTurn, "")
	}
	turns := in.Turns
	if turns == 0 {
		turns = usualTurns
	}
	return c.page(ctx, in.ID, turns, in.Before, in.Entries)
}

func (c *chats) page(ctx context.Context, id ChatID, turns int, before string, entries bool) (ChatPage, error) {
	page, found, err := c.Chats.Page(ctx, id.core(), turns, before)
	switch {
	case errors.Is(err, chat.ErrTurnNotInLog):
		return ChatPage{}, api.Refuse(noSuchTurn, "")
	case err != nil:
		return ChatPage{}, err
	case !found:
		return ChatPage{}, api.Refuse(noSuchChat, "")
	}
	list, err := turnsOf(page, entries)
	if err != nil {
		return ChatPage{}, fmt.Errorf("chat %s: %w", id, err)
	}
	return ChatPage{Chat: chatOf(&page.Chat), Turns: list, Older: page.HasMore, Working: page.Live}, nil
}

func (c *chats) export(ctx context.Context, in chatRef) (api.File, error) {
	name, text, found, err := c.Chats.Markdown(ctx, in.ID.core())
	if err != nil {
		return api.File{}, err
	}
	if !found {
		return api.File{}, api.Refuse(noSuchChat, "")
	}
	return api.File{Content: strings.NewReader(text), Name: name}, nil
}

// ChatFound is a chat that holds the words.
type ChatFound struct {
	ID   ChatID `json:"id"`
	Name string `json:"name"`
	// Places is how often the words were found in it.
	Places  int       `json:"places"`
	Changed time.Time `json:"changed"`
}

// ChatsFound are the chats that hold the words, at most 50.
type ChatsFound struct {
	Chats []ChatFound `json:"chats"`
	// All is how many there are.
	All int `json:"all"`
	// Incomplete is set when not everything could be read.
	Incomplete bool `json:"incomplete"`
}

func (c *chats) search(ctx context.Context, in chatSearch) (ChatsFound, error) {
	res := c.Chats.SearchAll(ctx, in.Words)
	out := ChatsFound{Chats: make([]ChatFound, 0, len(res.Matches)), All: res.Matched, Incomplete: res.Truncated}
	for _, m := range res.Matches {
		out.Chats = append(out.Chats, ChatFound{ID: ChatID(m.ID), Name: m.Name, Places: m.Hits, Changed: time.UnixMilli(m.UpdatedAt)})
	}
	return out, nil
}

// ChatNew is a chat to be made.
type ChatNew struct {
	Name string `json:"name,omitempty" max:"128"`
	// Model is one of Kiro's models; left out, the one from the settings.
	Model string `json:"model,omitempty" max:"128"`
}

type chatMake struct {
	Once api.Once
	Body ChatNew
}

func (c *chats) make(ctx context.Context, in chatMake) (Chat, error) {
	var made struct {
		Chat marotte.ChatHeader `json:"chat"`
	}
	err := c.run(ctx, marotte.CmdCreateChat, "", "", marotte.CreateChatCommand{Name: in.Body.Name, Model: in.Body.Model}, &made)
	if err != nil {
		return Chat{}, err
	}
	return chatOf(&made.Chat), nil
}

// When says when the agent reads a message that comes while it works.
type When string

// Values lists the words.
func (When) Values() []string { return []string{"now", "after"} }

// Message is a message to the agent of a chat.
type Message struct {
	Text string `json:"text" min:"1" max:"524288"`
	// When the agent works already: now lets it read the message at its next step, after when it is done. Left out,
	// the settings decide.
	When When `json:"when,omitempty"`
	// MessageID is an id of your own, best a UUID. Whoever got no answer sends the same message with the same id
	// again, also after a restart of marotte: it never goes out twice.
	MessageID string `json:"message_id,omitempty" max:"64"`
	// From says who sends it, for the person who reads the chat.
	From string `json:"from,omitempty" max:"64"`
	// Files are paths in the workspace the agent shall look at. One outside it is named to the agent as invalid.
	Files []string `json:"files,omitempty" max:"20"`
}

// MessageSent says what became of a message.
type MessageSent struct {
	MessageID string `json:"message_id"`
	// As is started when it began a turn, steered when it joined the running one, queued when it waits. It is known
	// when the chat has this message from before: nothing was sent now, and chats.read shows what became of it. To send
	// it again on purpose, use a new message_id.
	As string `json:"as"`
	// Held is set when it waits and does not go out by itself, such as after a restart. A person lets it go on the page.
	Held bool `json:"held"`
}

type chatSend struct {
	ID   ChatID `path:"id"`
	Body Message
}

func (c *chats) send(ctx context.Context, in chatSend) (MessageSent, error) {
	id := in.Body.MessageID
	if id == "" {
		id = ids.NewMessageID()
	}
	files := make([]marotte.Attachment, 0, len(in.Body.Files))
	for _, path := range in.Body.Files {
		files = append(files, marotte.Attachment{Path: path, Name: path[strings.LastIndexByte(path, '/')+1:]})
	}
	mode := map[When]marotte.InterruptMode{"now": marotte.InterruptSteer, "after": marotte.InterruptQueue}[in.Body.When]
	var sent struct {
		MessageSent
		Run marotte.RunView `json:"run"`
	}
	err := c.run(ctx, marotte.CmdPrompt, in.ID, in.Body.From,
		marotte.PromptCommand{Text: in.Body.Text, MessageID: id, InterruptMode: mode, Attachments: files}, &sent)
	for _, m := range waitingIn(&sent.Run) {
		sent.Held = sent.Held || m.MessageID == id && m.Held
	}
	return sent.MessageSent, err
}

// ChatRest is how a chat stands after a wait.
type ChatRest struct {
	// Working is set when the agent still works.
	Working bool `json:"working"`
	// Asking is set when it waits for an answer, which a person gives on the page.
	Asking bool `json:"asking"`
	// Turn is the last turn, with what the agent has written so far.
	Turn *ChatTurn `json:"turn,omitempty"`
}

func (c *chats) wait(ctx context.Context, in chatRef) (ChatRest, error) {
	page, err := c.page(ctx, in.ID, 1, "", false)
	if err != nil {
		return ChatRest{}, err
	}
	held, cancel := context.WithTimeout(ctx, waitFor)
	defer cancel()
	working, asking := c.Commands.AwaitRest(held, in.ID.core())
	if page, err = c.page(ctx, in.ID, 1, "", false); err != nil {
		return ChatRest{}, err
	}
	// Live too: a message can have begun a turn since the wait ended.
	out := ChatRest{Working: working || page.Working, Asking: asking}
	if n := len(page.Turns); n > 0 {
		out.Turn = &page.Turns[n-1]
	}
	return out, nil
}

// ChatStopped says what a stop did.
type ChatStopped struct {
	// Stopped is set when a reply was stopped or taken back before it began. To be sure, marotte also tells Kiro to stop
	// when it knows of no reply, and says so here too.
	Stopped bool `json:"stopped"`
}

func (c *chats) stop(ctx context.Context, in chatRef) (ChatStopped, error) {
	var out ChatStopped
	err := c.run(ctx, marotte.CmdCancel, in.ID, "", marotte.CancelCommand{}, &out)
	return out, err
}

// ChatName is the name of a chat.
type ChatName struct {
	Name string `json:"name" min:"1" max:"128"`
}

type chatRename struct {
	ID   ChatID `path:"id"`
	Body ChatName
}

func (c *chats) rename(ctx context.Context, in chatRename) (ChatName, error) {
	var out ChatName
	err := c.run(ctx, marotte.CmdRenameChat, in.ID, "", marotte.RenameChatCommand{Name: in.Body.Name}, &out)
	return out, err
}

// run sends one command to the core and reads out of its answer what out names. It refuses an unknown chat itself: the
// core makes one for the page, whose new chats begin with their first message.
func (c *chats) run(ctx context.Context, kind marotte.CommandType, id ChatID, from string, payload, out any) error {
	if id != "" {
		_, found, err := c.Chats.Lookup(ctx, id.core())
		if err != nil {
			return err
		}
		if !found {
			return api.Refuse(noSuchChat, "")
		}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	answer, err := c.Commands.Command(ctx, &marotte.ClientCommand{Type: kind, ChatID: id.core(), Caller: from, Payload: raw})
	if err != nil {
		return err
	}
	if raw, err = json.Marshal(answer); err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}
