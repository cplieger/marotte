package settings

import (
	"encoding/json"
	"maps"
	"slices"

	"github.com/cplieger/go/storewire/settingsapi"
	"github.com/cplieger/marotte/internal/marotte"
)

// held is what a setting reads as while a person has yet to confirm what rests on it, or its stored value does not pass:
// the value with which marotte
// deletes, trusts, shares and starts the least. newGroup demands one for each setting that an effect names.
var held = map[string]any{
	KeyChatRetentionDays: -1,
	KeyPruneStepLogs:     false,
	KeyNightlyBackup:     false, // a new one takes the place of an old one

	KeyWorkspaceTrust:        WorkspaceTrustUntrusted,
	KeyAdditionalDirectories: []string{},
	KeySecurityProfile:       "guarded", // policyfile.ProfileGuarded; a chat keeps the one it begins with
	KeyBotAutoApprove:        false,
	KeyBotsByAgents:          false,
	KeySupervisedDefault:     true, // as does this
	KeyBrowseRoots:           []string{},
	KeyBridgeEnv:             []string{},
	KeyACPArgs:               "",
	KeyToolCatalogURL:        "",

	KeyContentCollection: false,

	KeyWorkflowsEnabled:  false,
	KeyChatLocalSessions: false,
	KeyRateLimitRetry:    false,
}

// standing is what Values say about themselves.
type standing struct {
	waits map[settingsapi.Effect]bool
	// invalid are the settings whose stored value no longer passes its rule.
	invalid []string
	// unknown is true while marotte cannot read what a person chose.
	unknown bool
}

// May reports whether marotte may do by these settings what nobody can take back.
func (v *Values) May(effect settingsapi.Effect) bool {
	return !v.standing.unknown && !v.standing.waits[effect]
}

// Known is false while the settings cannot be read, so that v says nothing of what a person chose.
func (v *Values) Known() bool { return !v.standing.unknown }

// Invalid reports whether the stored value of key no longer passes its rule.
func (v *Values) Invalid(key string) bool { return slices.Contains(v.standing.invalid, key) }

// enforce makes st.inForce out of what st holds, the one place where a setting that waits is held.
func (st *state) enforce() {
	v := st.Values
	v.standing = standing{waits: st.waits, invalid: st.rejected(), unknown: st.fault != marotte.SettingsFine}
	for _, s := range sections {
		s.hold(&v)
	}
	st.inForce = &v
}

func (g group[T]) hold(v *Values) {
	in := g.in(v)
	now := fieldsOf(*in)
	was := maps.Clone(now)
	for _, e := range g.calls.Effects {
		for _, key := range e.Fields {
			// The start value that stands for one which does not pass is nobody's choice.
			if !v.May(e.Effect) || v.Invalid(key) {
				now[key] = heldJSON(key)
			}
		}
	}
	if maps.EqualFunc(was, now, func(a, b json.RawMessage) bool { return string(a) == string(b) }) {
		return
	}
	if err := become(now, in); err != nil {
		panic(err) // newGroup has tried each
	}
}

func heldJSON(key string) json.RawMessage {
	b, err := json.Marshal(held[key])
	if err != nil {
		panic(err)
	}
	return b
}

// differ are the settings that a person or marotte finds changed from was to now.
func differ(was, now *state) (changed []string) {
	for _, two := range [][2]*Values{{&was.Values, &now.Values}, {was.inForce, now.inForce}} {
		a, b := fieldsOf(two[0]), fieldsOf(two[1])
		for key := range home {
			if string(a[key]) != string(b[key]) {
				changed = append(changed, key)
			}
		}
	}
	slices.Sort(changed)
	return slices.Compact(changed)
}
