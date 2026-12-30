package marotte

// Whether this account can use a model id: kiro-cli accepts any id locally and the SERVICE rejects
// it mid-prompt on every later turn, so the id is checked against the session's advertised set
// first, by ONE predicate (KiroCrew #1596, #1549, #1550). A chat no session has served yet, opening on
// kiro-cli's saved default, is judged against the workspace's list at the session door.

import "slices"

// ModelServed reports whether id is one the session can run. It fails open on an EMPTY served set
// (no catalog advertised) and an EMPTY id, the only inherit value: `auto` is an id KAS pins and lists
// like any other. served must be the UNFILTERED set (Chat.ServedModelIDs, written by ApplyServedModels),
// or a deprecated model the account can still use is refused.
func ModelServed(id string, served []string) bool {
	if id == "" || len(served) == 0 {
		return true
	}
	return slices.Contains(served, id)
}

// ServedInstead is the model a chat moves to when served, which is not empty, does not list its own: `auto` where it is
// listed, else the first.
func ServedInstead(served []string) string {
	if slices.Contains(served, ModelAuto) {
		return ModelAuto
	}
	return served[0]
}
