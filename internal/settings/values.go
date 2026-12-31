// Package settings holds what people set in marotte: seven sections of sqlitestore/settings and the table remembered,
// all in marotte.db. A reader asks Store.Now once for each piece of work and gets one set of values, which nobody
// changes after.
package settings

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/settings"
	"github.com/cplieger/marotte/internal/marotte"
)

// Values are all settings. A stored value that no longer passes its rule is the default here (Store.Invalid).
type Values struct {
	marotte.AgentSettings
	marotte.KnowledgeSettings
	Security
	marotte.ChatSettings
	marotte.GeneralSettings
	marotte.EngineSettings
	marotte.NotificationSettings
}

// Security is what no program may change.
type Security struct {
	// SecurityProfile is the policyfile profile new chats and observer passes open with; "" or an unknown id is no
	// choice. GET /api/settings leaves it out.
	SecurityProfile string `json:"security_profile"`
	marotte.SecuritySettings
}

// section is one group of the settings, as the store needs it.
type section interface {
	settings.Definition
	// load puts what is stored into to, reset the defaults.
	load(ctx context.Context, tx *sqlitestore.Tx, to *state) error
	reset(to *state)
	// change saves patch, whose keys are all of this section, and puts what is stored then into to.
	change(ctx context.Context, tx *sqlitestore.Tx, who string, patch map[string]json.RawMessage, to *state) (changed []string, err error)
	// defaults are its settings and their defaults.
	defaults() map[string]json.RawMessage
	// fits reports whether raw is of key's type.
	fits(key string, raw json.RawMessage) bool
}

// group is the section with the values T, which lie at in.
type group[T any] struct {
	*settings.Section[T]
	in func(*Values) *T
}

func newGroup[T any](name string, in func(*Values) *T, def T) section {
	return group[T]{in: in, Section: &settings.Section[T]{
		Name:    name,
		Default: func() T { return def },
		Check: func(f settings.Findings, v T) {
			for key, raw := range fieldsOf(v) {
				if r := rules[key]; r != nil && !isNull(raw) && r(key, raw) != nil {
					f.Refuse(key, errcode.FieldMalformed, key)
				}
			}
		},
	}}
}

// sections serve every store of the process: without a secret, sqlitestore/settings keeps nothing of a store in them.
var sections = []section{
	newGroup("general", func(v *Values) *marotte.GeneralSettings { return &v.GeneralSettings }, marotte.GeneralSettings{
		InterruptMode:     marotte.InterruptSteer,
		GuardPayloadLinks: true,
		ContentCollection: true,
	}),
	// As in kiro-cli's own client, but for WorkflowsEnabled, which is off there.
	newGroup("agent", func(v *Values) *marotte.AgentSettings { return &v.AgentSettings }, marotte.AgentSettings{
		SpecPlanning:             SpecPlanningOff,
		OutputStyle:              OutputStyleDefault,
		WorkflowLaunch:           marotte.WorkflowLaunchWhenAsked,
		CodeReviewLaunch:         marotte.CodeReviewLaunchWhenAsked,
		AgentIgnoreFiles:         []string{},
		ChatMessageDeliveryLimit: DefaultChatMessageDeliveryLimit,
		CodeIntelligence:         true,
		BackgroundJobs:           true,
		BackgroundJobsAutoMove:   true,
		WorkflowsEnabled:         true,
		ModelFallback:            true,
		RateLimitRetry:           true,
	}),
	newGroup("engine", func(v *Values) *marotte.EngineSettings { return &v.EngineSettings }, marotte.EngineSettings{
		HighThroughput: true, // 3 to 4 times the prompt load on one engine
	}),
	newGroup("knowledge", func(v *Values) *marotte.KnowledgeSettings { return &v.KnowledgeSettings }, marotte.KnowledgeSettings{
		KnowledgeIncludePatterns: []string{},
		KnowledgeExcludePatterns: []string{},
		KnowledgeMaxFiles:        DefaultKnowledgeMaxFiles,
		KnowledgeChunking:        DefaultKnowledgeChunking,
		KnowledgeEnabled:         true, // unlike in kiro-cli: only folders the user has indexed are searched
	}),
	newGroup("chats", func(v *Values) *marotte.ChatSettings { return &v.ChatSettings }, marotte.ChatSettings{
		AutoCompactionEnabled: true,
		AutoCompactPct:        autoCompactPctMax,
		ChatRetentionDays:     7,
		HistoryWindowHours:    24,
		PruneStepLogs:         true,
		NightlyBackup:         true,
	}),
	// A pull request's verdict is on the forge already, and a Bot's rules may start a turn every few minutes, whose
	// failures come under NotifyAgentFinished.
	newGroup("notifications", func(v *Values) *marotte.NotificationSettings { return &v.NotificationSettings }, marotte.NotificationSettings{
		NotifyAgentFinished: true,
		NotifyRunOutcome:    true,
		NotifySignIn:        true,
	}),
	newGroup("security", func(v *Values) *Security { return &v.Security }, Security{
		WorkspaceTrust:        workspaceTrustTrusted,
		AdditionalDirectories: []string{},
	}),
}

// home is the section of each setting, by its place in sections.
var home = func() map[string]int {
	at := map[string]int{}
	for i, s := range sections {
		for key := range s.defaults() {
			at[key] = i
		}
	}
	return at
}()

func (g group[T]) defaults() map[string]json.RawMessage { return fieldsOf(g.Default()) }

func (g group[T]) fits(key string, raw json.RawMessage) bool {
	one, err := json.Marshal(map[string]json.RawMessage{key: raw})
	return err == nil && !isNull(raw) && json.Unmarshal(one, new(T)) == nil
}

func (g group[T]) reset(to *state) { *g.in(&to.Values) = g.Default() }

func (g group[T]) load(ctx context.Context, tx *sqlitestore.Tx, to *state) error {
	st, err := g.Get(ctx, tx)
	if err != nil {
		return err
	}
	return g.land(&st, to)
}

func (g group[T]) change(ctx context.Context, tx *sqlitestore.Tx, who string, patch map[string]json.RawMessage, to *state) (changed []string, err error) {
	keys := slices.Sorted(maps.Keys(patch))
	body, err := json.Marshal(patch)
	if err != nil {
		return nil, err
	}
	if tx == nil { // InMemory
		was, next := fieldsOf(*g.in(&to.Values)), fieldsOf(*g.in(&to.Values))
		maps.Copy(next, patch)
		err = become(next, g.in(&to.Values))
		now := fieldsOf(*g.in(&to.Values))
		return slices.DeleteFunc(keys, func(key string) bool { return string(was[key]) == string(now[key]) }), err
	}
	// A key of patch counts as chosen from now on, also when it is the default that stood for a value that did not fit.
	st, err := g.Change(ctx, tx, who, func(v *T) error { return json.Unmarshal(body, v) }, keys...)
	if err != nil {
		return nil, err
	}
	for _, path := range st.Changed {
		changed = append(changed, keyOf(path))
	}
	return slices.Compact(changed), g.land(&st, to)
}

// land puts a stored section into to, with the default for each value that no longer passes.
func (g group[T]) land(st *settings.Stored[T], to *state) error {
	now, def, bad := fieldsOf(st.Value), g.defaults(), []string(nil)
	for _, f := range st.Invalid {
		key := keyOf(f.Path)
		if def[key] == nil {
			return fmt.Errorf("settings: section %q does not hold its settings", g.Name)
		}
		now[key], bad = def[key], append(bad, key)
	}
	slices.Sort(bad)
	to.invalid[g.Name] = slices.Compact(bad)
	return become(now, g.in(&to.Values))
}

// keyOf is the setting that a path of sqlitestore/settings lies in.
func keyOf(path string) string {
	if i := strings.IndexAny(path, ".["); i >= 0 {
		return path[:i]
	}
	return path
}

// become makes *v out of m, sharing nothing with what it was.
func become[T any](m map[string]json.RawMessage, v *T) error {
	b, err := json.Marshal(m)
	var next T
	if err == nil {
		err = json.Unmarshal(b, &next)
	}
	if err == nil {
		*v = next
	}
	return err
}

func fieldsOf(v any) map[string]json.RawMessage {
	b, err := json.Marshal(v)
	var m map[string]json.RawMessage
	if err == nil {
		err = json.Unmarshal(b, &m)
	}
	if err != nil {
		panic(fmt.Sprintf("settings: %T cannot be a section: %v", v, err))
	}
	return m
}
