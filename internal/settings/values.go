// Package settings holds what people set in marotte: ten sections of sqlitestore/settings and the table remembered,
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
	"github.com/cplieger/go/storewire/backupapi"
	"github.com/cplieger/go/storewire/settingsapi"
	"github.com/cplieger/marotte/internal/marotte"
)

// Values are all settings, as they are in force (Store.Now) or as they were chosen (Store.Chosen). A stored value that no
// longer passes its rule is the default here (Invalid).
type Values struct {
	marotte.AgentSettings
	marotte.KnowledgeSettings
	Security
	marotte.ChatSettings
	marotte.GeneralSettings
	marotte.EngineSettings
	marotte.NotificationSettings
	standing standing
	// General and Backups are what every app has. They are no part of the flat settings.
	General settingsapi.GeneralSettings `json:"-"`
	Backups backupapi.Settings          `json:"-"`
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
	// hold gives each of its settings in v that waits for a person its value of held.
	hold(v *Values)
	// row is the section's calls for st.
	row(st *Store) settingsapi.Row
	// isApart says that a PATCH does not take its settings and that the flat settings do not have them.
	isApart() bool
}

// group is the section with the values T, which lie at in.
type group[T any] struct {
	*settings.Section[T]
	in func(*Values) *T
	// calls are how settingsapi serves it, without what depends on a Store.
	calls settingsapi.Section[T, settingsapi.NoSecrets]
	apart bool
}

func newGroup[T any](name, title string, in func(*Values) *T, def T, effects ...settingsapi.SectionEffect) group[T] {
	g := group[T]{in: in, Section: &settings.Section[T]{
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
	g.calls = settingsapi.Section[T, settingsapi.NoSecrets]{Section: g.Section, Title: title, Effects: effects, Rule: patchRule[T]}
	for _, e := range effects {
		for _, key := range e.Fields {
			if held[key] == nil || !g.fits(key, heldJSON(key)) {
				panic("settings: no value of held for " + key)
			}
		}
	}
	return g
}

// patchRule holds a save and a file to patchRules. It looks at no disk: a folder that does not answer would hold every
// save to marotte.db, and AgentDirs.Assess judges each folder again at each use.
func patchRule[T any](_ context.Context, _ sqlitestore.Queryer, f *settingsapi.Findings, _ *T, now T) error {
	for key, raw := range fieldsOf(now) {
		if r := patchRules[key]; r != nil && r(key, raw) != nil {
			f.Refuse(key, errcode.FieldMalformed, key)
		}
	}
	return nil
}

func (g group[T]) row(*Store) settingsapi.Row { return new(g.calls) }

func (g group[T]) isApart() bool { return g.apart }

// chatGroup is the section by which marotte deletes.
type chatGroup struct{ group[marotte.ChatSettings] }

func (g chatGroup) row(st *Store) settingsapi.Row {
	calls := g.calls
	calls.Losses = st.lost
	return &calls
}

func (g chatGroup) change(ctx context.Context, tx *sqlitestore.Tx, who string, patch map[string]json.RawMessage, to *state) ([]string, error) {
	if tx == nil { // InMemory
		return g.group.change(ctx, nil, who, patch, to)
	}
	was, err := g.Stored(ctx, tx)
	if err != nil {
		return nil, err
	}
	changed, err := g.group.change(ctx, tx, who, patch, to)
	if err != nil {
		return nil, err
	}
	if err := g.calls.Shorter(ctx, tx, &was, to.ChatSettings); err != nil {
		return nil, err
	}
	return changed, to.loadShortened(ctx, tx)
}

// sections serve every store of the process: without a secret, sqlitestore/settings keeps nothing of a store in them.
var sections = []section{
	generalGroup(),
	newGroup("app", "marotte", func(v *Values) *marotte.GeneralSettings { return &v.GeneralSettings }, marotte.GeneralSettings{
		InterruptMode:     marotte.InterruptSteer,
		GuardPayloadLinks: true,
		ContentCollection: true,
	}, settingsapi.SectionEffect{Effect: settingsapi.Shares, Fields: []string{KeyContentCollection}}),
	// As in kiro-cli's own client, but for WorkflowsEnabled, which is off there.
	newGroup("agent", "Agent", func(v *Values) *marotte.AgentSettings { return &v.AgentSettings }, marotte.AgentSettings{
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
	}, settingsapi.SectionEffect{Effect: settingsapi.Starts, Fields: []string{KeyWorkflowsEnabled, KeyChatLocalSessions, KeyRateLimitRetry}}),
	newGroup("engine", "Agent engine", func(v *Values) *marotte.EngineSettings { return &v.EngineSettings }, marotte.EngineSettings{
		HighThroughput: true, // 3 to 4 times the prompt load on one engine
	}),
	newGroup("knowledge", "Knowledge base", func(v *Values) *marotte.KnowledgeSettings { return &v.KnowledgeSettings }, marotte.KnowledgeSettings{
		KnowledgeIncludePatterns: []string{},
		KnowledgeExcludePatterns: []string{},
		KnowledgeMaxFiles:        DefaultKnowledgeMaxFiles,
		KnowledgeChunking:        DefaultKnowledgeChunking,
		KnowledgeEnabled:         true, // unlike in kiro-cli: only folders the user has indexed are searched
	}),
	chatsGroup(),
	// A pull request's verdict is on the forge already, and a Bot's rules may start a turn every few minutes, whose
	// failures come under NotifyAgentFinished.
	newGroup("notifications", "Notifications", func(v *Values) *marotte.NotificationSettings { return &v.NotificationSettings }, marotte.NotificationSettings{
		NotifyAgentFinished: true,
		NotifyRunOutcome:    true,
		NotifySignIn:        true,
		NotifyBotSetup:      true,
	}),
	securityGroup(),
	newBackupGroup(),
}

func chatsGroup() section {
	g := chatGroup{newGroup(sectionChats, "Chats", func(v *Values) *marotte.ChatSettings { return &v.ChatSettings }, marotte.ChatSettings{
		AutoCompactionEnabled: true,
		AutoCompactPct:        autoCompactPctMax,
		ChatRetentionDays:     7,
		HistoryWindowHours:    24,
		PruneStepLogs:         true,
		NightlyBackup:         true,
	}, settingsapi.SectionEffect{Effect: settingsapi.Deletes, Fields: []string{KeyChatRetentionDays, KeyPruneStepLogs, KeyNightlyBackup}})}
	g.calls.Removes, g.calls.RemoveRight = shortens, rightSettings
	return g
}

func securityGroup() section {
	g := newGroup("security", "Security", func(v *Values) *Security { return &v.Security }, Security{
		WorkspaceTrust:        workspaceTrustTrusted,
		AdditionalDirectories: []string{},
		BrowseRoots:           []string{},
		BridgeEnv:             []string{},
	}, settingsapi.SectionEffect{Effect: settingsapi.Trusts, Fields: []string{
		KeyWorkspaceTrust, KeyAdditionalDirectories, KeySecurityProfile, KeyBotAutoApprove, KeyBotsByAgents, KeySupervisedDefault,
		KeyBrowseRoots, KeyBridgeEnv, KeyACPArgs, KeyToolCatalogURL,
	}})
	g.calls.SaveRight = rightPerson
	return g
}

// generalGroup is the section every app has, with the time zone.
func generalGroup() section {
	def := settingsapi.General()
	return group[settingsapi.GeneralSettings]{
		Section: def, apart: true, in: func(v *Values) *settingsapi.GeneralSettings { return &v.General },
		calls: settingsapi.Section[settingsapi.GeneralSettings, settingsapi.NoSecrets]{Section: def, Title: "General"},
	}
}

// home is the section of each setting, by its place in sections.
var home = func() map[string]int {
	at := map[string]int{}
	for i, s := range sections {
		if s.isApart() {
			continue
		}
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
	st, err := g.Stored(ctx, tx)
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
