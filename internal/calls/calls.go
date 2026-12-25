// Package calls is marotte's API: one list of calls for agents and programs, each with its permission, its types and
// its refusals (github.com/cplieger/go/api). A call translates: it reads its input, asks the core and gives the core's
// answer a name. It decides nothing; what needs a decision belongs into the core, where marotte's page finds it too.
package calls

import (
	"context"
	_ "embed"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/cplieger/go/api"
)

// version is the version of the calls (api.Compare): the first number changes when something was removed or changed its
// meaning, the second when something was added.
const version = "0.1"

// description is the file cmd/api-codegen writes: the types' comments, which a running program cannot read.
//
//go:embed openapi.json
var description []byte

// Core is what the calls ask.
type Core struct {
	Chats    Chats
	Commands Commands
}

// New builds the calls over core. guard says who asks.
func New(core Core, guard api.Guard, log *slog.Logger) (*api.API, error) {
	a, err := api.New(api.Config{
		Title: "marotte", Version: version, Description: description, Log: log, Guard: guard,
		Permissions: permissions, Calls: chatCalls(core), Translate: []func(error) *api.Error{refusal},
	})
	if err != nil {
		return nil, fmt.Errorf("the list of calls: %w", err)
	}
	return a, nil
}

const (
	readChats  = "chats.read"
	writeChats = "chats.write"
)

var permissions = []api.Permission{
	{Name: readChats, About: "Read chats, workflows and Bots."},
	{Name: writeChats, About: "Talk to an agent; start, steer and stop its work.", Grave: true},
}

// programID is the caller every program on this server is until marotte has a sign-in.
const programID = "program"

// ProgramGuard admits the programs that reach marotte's socket. The agents run as marotte's own user, so whoever is
// there may be one of them: a call that approves an agent's work or changes its rules must not be admitted here
// (apicaller.ReasonOwnerOnly refuses the same on the page's addresses). life ends what a caller holds open.
func ProgramGuard(life context.Context) api.Guard {
	open := map[string]bool{readChats: true, writeChats: true}
	return func(_ *http.Request, need string) (*api.Who, error) {
		if need != api.SignedIn && !open[need] {
			return nil, api.Refuse(api.PermissionNeeded, "Only a person can do this, on marotte's page.")
		}
		return &api.Who{Context: life, ID: programID, Name: "a program on this server", Holds: []string{readChats, writeChats}}, nil
	}
}
