package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/storetest"
	"github.com/cplieger/marotte/internal/marotte"
)

// openFile is a marotte.db that is open.
type openFile struct{ db *sqlitestore.DB }

func (f openFile) Read(ctx context.Context, fn func(context.Context, *sqlitestore.Tx) error) error {
	return f.db.Read(ctx, fn)
}

func (f openFile) Save(ctx context.Context, fn func(context.Context, *sqlitestore.Tx) error) error {
	return f.db.Save(ctx, fn)
}

func (openFile) Err() error { return nil }

func (f openFile) DB() (*sqlitestore.DB, error) { return f.db, nil }

func (f openFile) run(t *testing.T, sql string, args ...any) {
	t.Helper()
	if err := f.Save(t.Context(), func(ctx context.Context, tx *sqlitestore.Tx) error {
		_, err := tx.ExecContext(ctx, sql, args...)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

var errShut = errors.New("the file is not open")

type shutFile struct{}

func (shutFile) Read(context.Context, func(context.Context, *sqlitestore.Tx) error) error {
	return errShut
}

func (shutFile) Save(context.Context, func(context.Context, *sqlitestore.Tx) error) error {
	return errShut
}
func (shutFile) Err() error { return errShut }

func (shutFile) DB() (*sqlitestore.DB, error) { return nil, errShut }

func newFile(t *testing.T) openFile {
	t.Helper()
	return openFile{storetest.DB(t, Parts...)}
}

func patchOf(t *testing.T, text string) map[string]json.RawMessage {
	t.Helper()
	var p map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func mustPatch(t *testing.T, s *Store, text string) []string {
	t.Helper()
	changed, err := s.Patch(t.Context(), ByPage, patchOf(t, text))
	if err != nil {
		t.Fatalf("Patch(%s): %v", text, err)
	}
	return changed
}

// plant puts a section into the table as a stricter version finds one.
func plant(t *testing.T, f openFile, section, body string) {
	t.Helper()
	f.run(t, `insert or replace into settings_sections values(?, ?, 'tag', '', '', 'x', 1, null)`, section, body)
}

// valuesJSON is every value a start gives, to compare two of them.
func valuesJSON(t *testing.T, s *Store) string {
	t.Helper()
	e := s.Effective()
	e.SettingsEpoch, e.SettingsRevision, e.Confirmed, e.SettingsFault = 0, 0, false, ""
	b, err := json.Marshal([]any{s.Chosen(), e})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const noSuchValue = " has a value the setting does not accept"

// Every setting is in it, with values that pass, values that do not, and the sentence the page shows for those.
var ruleCases = map[string]struct {
	good, bad []string
	sentence  string
}{
	"interrupt_mode":             {good: []string{`"queue"`, `"steer"`}, bad: []string{`"now"`, `""`, `1`}, sentence: noSuchValue},
	"guard_payload_links":        {good: []string{`false`}, bad: []string{`"no"`, `0`}, sentence: noSuchValue},
	"content_collection_enabled": {good: []string{`false`}, bad: []string{`"no"`}, sentence: noSuchValue},
	"debug_logs":                 {good: []string{`true`}, bad: []string{`"yes"`}, sentence: noSuchValue},

	"spec_planning":               {good: []string{`"quick"`, `"full"`, `"off"`}, bad: []string{`"deep"`, `""`}, sentence: noSuchValue},
	"work_validation":             {good: []string{`"on"`, `"off"`, `""`}, bad: []string{`"enforce"`, `true`}, sentence: noSuchValue},
	"default_v2":                  {good: []string{`"on"`, `"off"`, `""`}, bad: []string{`"enforce"`}, sentence: noSuchValue},
	"cloudformation_safety_check": {good: []string{`"enforce"`, `"on"`, `"off"`, `""`}, bad: []string{`"monitor"`}, sentence: noSuchValue},
	"auto_routing":                {good: []string{`"on"`, `"off"`, `""`}, bad: []string{`"auto"`}, sentence: noSuchValue},
	"auto_delegation":             {good: []string{`"on"`, `"off"`, `""`}, bad: []string{`"auto"`}, sentence: noSuchValue},
	"output_style": {
		good: []string{`"concise"`, `"terse_v2-beta"`, `"` + strings.Repeat("a", 64) + `"`},
		bad:  []string{`""`, `"Concise"`, `"not a style"`, `"` + strings.Repeat("a", 65) + `"`, `3`}, sentence: noSuchValue,
	},
	"workflow_launch":             {good: []string{`"when-asked"`, `"large-tasks"`, `"delegate-all"`}, bad: []string{`"sometimes"`, `""`}, sentence: noSuchValue},
	"workflow_creator_effort":     {good: []string{`""`, `"low"`, `"medium"`, `"high"`, `"xhigh"`, `"max"`}, bad: []string{`"extreme"`}, sentence: noSuchValue},
	"code_review_launch":          {good: []string{`"when-asked"`, `"before-pr"`, `"autofix"`}, bad: []string{`"always"`, `""`}, sentence: noSuchValue},
	"terminal_command_timeout_ms": {good: []string{`0`, `1000`, `1800000`}, bad: []string{`999`, `1800001`, `-1`}, sentence: noSuchValue},
	"chat_message_delivery_limit": {good: []string{`1`, `500`}, bad: []string{`0`, `501`, `2.5`}, sentence: noSuchValue},
	"agent_ignore_files":          {good: []string{`[".gitignore"]`, `[]`}, bad: []string{`".gitignore"`}, sentence: " must be a list of ignore file names"},
	"spec_planning_ask_first":     {good: []string{`true`}, bad: []string{`"on"`}, sentence: noSuchValue},
	"steering_reminders_enabled":  {good: []string{`true`}, bad: []string{`"on"`}, sentence: noSuchValue},
	"code_analysis_enabled":       {good: []string{`true`}, bad: []string{`"on"`}, sentence: noSuchValue},
	"code_intelligence_enabled":   {good: []string{`false`}, bad: []string{`"on"`}, sentence: noSuchValue},
	"code_review_enabled":         {good: []string{`true`}, bad: []string{`"on"`}, sentence: noSuchValue},
	"background_jobs":             {good: []string{`false`}, bad: []string{`"on"`}, sentence: noSuchValue},
	"background_jobs_auto_move":   {good: []string{`false`}, bad: []string{`"on"`}, sentence: noSuchValue},
	"workflows_enabled":           {good: []string{`false`}, bad: []string{`"off"`}, sentence: noSuchValue},
	"chat_messaging_enabled":      {good: []string{`true`}, bad: []string{`"on"`}, sentence: noSuchValue},
	"chat_awareness_enabled":      {good: []string{`true`}, bad: []string{`"on"`}, sentence: noSuchValue},
	"chat_local_sessions_enabled": {good: []string{`true`}, bad: []string{`"on"`}, sentence: noSuchValue},
	"model_fallback_enabled":      {good: []string{`false`}, bad: []string{`"on"`}, sentence: noSuchValue},
	"rate_limit_retry_enabled":    {good: []string{`false`}, bad: []string{`"on"`}, sentence: noSuchValue},
	"mcp_wait_for_ready":          {good: []string{`true`}, bad: []string{`"on"`}, sentence: noSuchValue},

	// The highest heap depends on this machine: TestPatch_TheHeapHasToFitThisMachine.
	"engine_heap_mib":               {good: []string{`0`, `1024`}, bad: []string{`"4096"`, `1.5`}, sentence: " must be a whole number of MiB"},
	"agent_command_memory_mib":      {good: []string{`0`, `1024`, `4194304`}, bad: []string{`1023`, `4194305`, `-1`, `"x"`}, sentence: " must be 0 (off) or from 1024 to 4194304 MiB"},
	"high_throughput_optimizations": {good: []string{`false`}, bad: []string{`"on"`}, sentence: noSuchValue},

	"knowledge_enabled":          {good: []string{`false`}, bad: []string{`"on"`}, sentence: noSuchValue},
	"knowledge_index_type":       {good: []string{`"fast"`, `"best"`, `""`}, bad: []string{`"accurate"`, `1`}, sentence: ` must be "", "fast" or "best"`},
	"knowledge_include_patterns": {good: []string{`["*.md", "docs/**"]`, `[]`}, bad: []string{`"*.md"`}, sentence: " must be a list of patterns"},
	"knowledge_exclude_patterns": {good: []string{`["*.md"]`, `[]`}, bad: []string{`["*.md", " x"]`, `["a", ""]`}, sentence: " entry 2 is empty or has surrounding spaces"},
	"knowledge_max_files":        {good: []string{`1`, `200000`}, bad: []string{`0`, `-1`, `1.5`}, sentence: " must be a whole number of at least 1"},
	"knowledge_chunking": {
		good: []string{`{"size":64,"overlap":0}`, `{"size":64,"overlap":63}`}, bad: []string{`{"size":63,"overlap":0}`, `{"size":64,"overlap":64}`, `{"size":64,"overlap":-1}`},
		sentence: " must have a size of at least 64 words and an overlap from 0 to below the size",
	},

	"auto_compaction_enabled": {good: []string{`false`}, bad: []string{`"no"`}, sentence: noSuchValue},
	"auto_compact_pct":        {good: []string{`50`, `55`, `80`}, bad: []string{`45`, `85`, `52`, `"80"`}, sentence: " must be a whole number from 50 to 80 in steps of 5"},
	"compaction_instructions": {good: []string{`"keep the plan"`, `""`}, bad: []string{`"` + strings.Repeat("a", 4001) + `"`, `1`}, sentence: " must be text of at most 4000 characters"},
	"chat_retention_days":     {good: []string{`-1`, `0`, `1`, `36500`}, bad: []string{`-2`, `36501`, `1.5`, `"7"`}, sentence: " must be a whole number of days from -1 to 36500"},
	"history_window_hours":    {good: []string{`1`, `6`, `12`, `24`, `48`, `72`, `168`}, bad: []string{`0`, `2`, `169`}, sentence: " must be one of 1, 6, 12, 24, 48, 72 or 168"},
	"prune_step_logs":         {good: []string{`false`}, bad: []string{`"no"`}, sentence: noSuchValue},
	"nightly_backup":          {good: []string{`false`}, bad: []string{`"no"`}, sentence: noSuchValue},

	"notifications_enabled": {good: []string{`true`}, bad: []string{`"yes"`}, sentence: noSuchValue},
	"notify_agent_finished": {good: []string{`false`}, bad: []string{`"no"`}, sentence: noSuchValue},
	"notify_pr_status":      {good: []string{`true`}, bad: []string{`"yes"`}, sentence: noSuchValue},
	"notify_run_outcome":    {good: []string{`false`}, bad: []string{`"no"`}, sentence: noSuchValue},
	"notify_sign_in":        {good: []string{`false`}, bad: []string{`"no"`}, sentence: noSuchValue},
	"notify_bot_rule":       {good: []string{`true`}, bad: []string{`"yes"`}, sentence: noSuchValue},
	"notify_bot_setup":      {good: []string{`false`}, bad: []string{`"no"`}, sentence: noSuchValue},

	"workspace_trust":        {good: []string{`"untrusted"`, `"trusted"`}, bad: []string{`"maybe"`, `""`, `true`}, sentence: noSuchValue},
	"additional_directories": {good: []string{`[]`}, bad: []string{`"/data"`}, sentence: " must be a list of directory paths"},
	"supervised_default":     {good: []string{`true`}, bad: []string{`"yes"`}, sentence: noSuchValue},
	"bot_auto_approve":       {good: []string{`true`}, bad: []string{`"yes"`}, sentence: noSuchValue},
	"bots_by_agents_enabled": {good: []string{`true`}, bad: []string{`"yes"`}, sentence: noSuchValue},
	"browse_roots":           {good: []string{`["/tmp"]`, `[]`}, bad: []string{`"/tmp"`}, sentence: " must be a list of folder paths"},
	"bridge_env":             {good: []string{`["A_TOKEN", "b"]`, `[]`}, bad: []string{`"A_TOKEN"`}, sentence: " must be a list of names of variables"},
	"acp_args":               {good: []string{`"-v --future x"`, `""`}, bad: []string{`"-v\n-x"`, `["-v"]`}, sentence: " must be flags on one line"},
	"tool_catalog_url":       {good: []string{`"https://example.com/c.json"`, `""`}, bad: []string{`"http://example.com/c.json"`, `"https:///x"`, `"https://me:secret@example.com/"`, `"https://example.com:8443/c.json"`, `"https://192.0.2.1/c.json"`, `"https://127.0.0.1/c.json"`, `1`}, sentence: " must be an https address on the internet, without a port, a name or a password in it"},
	"vapid_subject":          {good: []string{`"mailto:me@example.com"`, `"https://example.com"`, `""`}, bad: []string{`"me@example.com"`, `"mailto:me"`, `"http://example.com"`}, sentence: " must be an email address after mailto:, or an address that begins with https://"},
	"security_profile":       {good: []string{`"custom"`}, bad: []string{`1`}, sentence: noSuchValue},
}

func TestRules_HoldForAPatchAndForWhatIsStored(t *testing.T) {
	if got, want := slices.Sorted(maps.Keys(ruleCases)), slices.Sorted(maps.Keys(home)); !slices.Equal(got, want) {
		t.Fatalf("the table has %v, the sections have %v", got, want)
	}
	limit := containerLimit
	containerLimit = func() (int64, string) { return 0, "" }
	defer func() { containerLimit = limit }()
	f, rows := newFile(t), all.Names()
	for key, tc := range ruleCases {
		t.Run(key, func(t *testing.T) {
			s := Open(t.Context(), newFile(t), AgentDirs{}, Past{})
			for _, raw := range tc.good {
				mustPatch(t, s, fmt.Sprintf(`{%q: %s}`, key, raw))
				if got := string(fieldsOf(s.Now())[key]); got != strings.ReplaceAll(raw, ", ", ",") {
					t.Errorf("after %s it is %s", raw, got)
				}
			}
			before := valuesJSON(t, s)
			for _, raw := range append([]string{`null`}, tc.bad...) {
				_, err := s.Patch(t.Context(), ByPage, patchOf(t, fmt.Sprintf(`{%q: %s}`, key, raw)))
				if _, refused := errors.AsType[RefusedError](err); !refused || raw != `null` && err.Error() != key+tc.sentence {
					t.Errorf("Patch(%s) = %v, want %q", raw, err, key+tc.sentence)
				}
			}
			if after := valuesJSON(t, s); after != before {
				t.Errorf("a refused patch changed the settings:\n%s\n%s", before, after)
			}
			def := string(fieldsOf(&newState().Values)[key])
			for _, raw := range tc.bad {
				plant(t, f, rows[home[key]], fmt.Sprintf(`{%q: %s}`, key, raw))
				got := Open(t.Context(), f, AgentDirs{}, Past{})
				if v := string(fieldsOf(got.Chosen())[key]); v != def || !got.Now().Invalid(key) || !got.Known() {
					t.Errorf("stored as %s it is %s, invalid %v; want the default %s and invalid", raw, v, got.Now().Invalid(key), def)
				}
			}
		})
	}
}

// The sentence names the entry, never what stands in it.
func TestPatch_SaysWhatIsWrongWithAnEntry(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "gone")
	for _, tc := range []struct{ key, value, want string }{
		{KeyBrowseRoots, `["/tmp", "srv"]`, "entry 2: give an absolute path"},
		{KeyBrowseRoots, `["/tmp/"]`, "entry 1: give an absolute path without a trailing slash"},
		{KeyBrowseRoots, `["/"]`, "entry 1: the filesystem root would show everything"},
		{KeyBrowseRoots, `["/proc/self"]`, "entry 1: the kernel's own folders cannot be shown"},
		{KeyBrowseRoots, `["/tmp", "/tmp"]`, "entry 2: it repeats entry 1"},
		{KeyBrowseRoots, `["` + gone + `"]`, "entry 1: marotte finds no folder there"},
		{KeyBridgeEnv, `["MY_TOKEN=hush"]`, "entry 1: it is no name of a variable"},
		{KeyBridgeEnv, `["A_TOKEN", "KIRO_API_KEY"]`, "entry 2: enter Kiro's API key with the Kiro account"},
		{KeyACPArgs, `"-v --model x"`, "--model cannot be set here"},
	} {
		s := Open(t.Context(), newFile(t), AgentDirs{}, Past{})
		_, err := s.Patch(t.Context(), ByPage, patchOf(t, fmt.Sprintf(`{%q: %s}`, tc.key, tc.value)))
		if _, refused := errors.AsType[RefusedError](err); !refused || !strings.Contains(err.Error(), tc.key) || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "hush") {
			t.Errorf("%s = %s is refused with %v, want %q and no value", tc.key, tc.value, err, tc.want)
		}
	}
}

func TestPatch_AFolderTheFileBrowserDoesNotShowIsRefused(t *testing.T) {
	s := Open(t.Context(), newFile(t), AgentDirs{}, Past{})
	s.CheckRootsWith(func(label, dir string) error {
		if dir == "/var" {
			return errors.New(label + ": hidden")
		}
		return nil
	})
	_, err := s.Patch(t.Context(), ByPage, patchOf(t, `{"browse_roots": ["/tmp", "/var"]}`))
	if _, refused := errors.AsType[RefusedError](err); !refused || err.Error() != "browse_roots entry 2: hidden" {
		t.Errorf("Patch = %v, want the browser's reason with the place", err)
	}
	mustPatch(t, s, `{"browse_roots": ["/tmp"]}`)
}

func TestPatch_AFolderThatWentDoesNotHoldTheListUp(t *testing.T) {
	f, gone := newFile(t), filepath.Join(t.TempDir(), "gone")
	plant(t, f, all.Names()[home[KeyBrowseRoots]], fmt.Sprintf(`{"browse_roots": [%q]}`, gone))
	s := Open(t.Context(), f, AgentDirs{}, Past{})
	mustPatch(t, s, fmt.Sprintf(`{"browse_roots": [%q, "/tmp"]}`, gone))
	if got := s.Chosen().BrowseRoots; len(got) != 2 {
		t.Errorf("browse_roots = %v, want both", got)
	}
}

func TestPatch_TheHeapHasToFitThisMachine(t *testing.T) {
	limit, options := containerLimit, nodeOptionsEnv
	defer func() { containerLimit, nodeOptionsEnv = limit, options }()
	for name, tc := range map[string]struct {
		container int64
		options   string
		mib       int
		want      string
	}{
		"the highest without a limit":       {mib: 65536},
		"more than that":                    {mib: 65537, want: "engine_heap_mib must be 0 (kiro-cli's default) or from 1024 to 65536 MiB"},
		"less than the lowest":              {mib: 1023, want: "engine_heap_mib must be 0 (kiro-cli's default) or from 1024 to 65536 MiB"},
		"512 MiB stay for the rest":         {container: 8 << 30, mib: 7680},
		"more than the container leaves":    {container: 8 << 30, mib: 7681, want: "engine_heap_mib must be 0 (kiro-cli's default) or from 1024 to 7680 MiB"},
		"NODE_OPTIONS is broken":            {options: `--title="x`, mib: 4096, want: "Fix the variable"},
		"NODE_OPTIONS is broken and unused": {options: `--title="x`},
	} {
		t.Run(name, func(t *testing.T) {
			containerLimit = func() (int64, string) { return tc.container, "" }
			nodeOptionsEnv = func() string { return tc.options }
			_, err := Open(t.Context(), newFile(t), AgentDirs{}, Past{}).Patch(t.Context(), ByPage, patchOf(t, fmt.Sprintf(`{"engine_heap_mib": %d}`, tc.mib)))
			if (tc.want == "") != (err == nil) || err != nil && !strings.HasSuffix(err.Error(), tc.want) {
				t.Errorf("Patch(%d) = %v, want %q", tc.mib, err, tc.want)
			}
		})
	}
}

func TestStore_TheNextStartHasWhatThisOneSaved(t *testing.T) {
	f := newFile(t)
	s := Open(t.Context(), f, AgentDirs{}, Past{})
	changed := mustPatch(t, s, `{"debug_logs": true, "chat_retention_days": 30, "knowledge_chunking": {"size": 600, "overlap": 100},
		"agent_command_memory_mib": 2048, "security_profile": "custom", "theme": "dark", "last_merge_method": "squash", "nightly_backup": true}`)
	if want := []string{"agent_command_memory_mib", "chat_retention_days", "debug_logs", "knowledge_chunking", "security_profile"}; !slices.Equal(slices.Sorted(slices.Values(changed)), want) {
		t.Errorf("changed = %v, want %v: the backup was on before", changed, want)
	}
	if err := s.Remember(t.Context(), KeyModelFallbackSeeded, []string{"a", "b"}); err != nil {
		t.Fatal(err)
	}
	next := Open(t.Context(), f, AgentDirs{}, Past{})
	if a, b := valuesJSON(t, s), valuesJSON(t, next); a != b {
		t.Errorf("the settings of the next start differ:\n%s\n%s", a, b)
	}
	e := next.Effective()
	if e.Theme != "dark" || e.LastMergeMethod != "squash" || e.AgentCommandMemoryMiB != 2048 || e.KnowledgeChunking != (marotte.KnowledgeChunking{Size: 600, Overlap: 100}) {
		t.Errorf("Effective = %+v", e)
	}
	var seeded []string
	if !next.Recall(KeyModelFallbackSeeded, &seeded) || !slices.Equal(seeded, []string{"a", "b"}) {
		t.Errorf("Recall = %v", seeded)
	}
	if next.Recall(KeyHeldKiroSettings, &seeded) {
		t.Error("Recall found what nobody remembered")
	}
}

// The limit of a command follows the machine until a person chooses one, also when another setting of its section was
// saved on a smaller machine.
func TestStore_TheCommandLimitFollowsTheMachineUntilChosen(t *testing.T) {
	f := newFile(t)
	mustPatch(t, Open(t.Context(), f, AgentDirs{}, Past{}), `{"high_throughput_optimizations": false}`)
	was := defaultCommandMemoryMiB
	defaultCommandMemoryMiB = func() int { return 4242 }
	defer func() { defaultCommandMemoryMiB = was }()
	s := Open(t.Context(), f, AgentDirs{}, Past{})
	if e := s.Effective(); e.AgentCommandMemoryMiB != 4242 || e.AgentCommandMemoryDefaultMiB != 4242 {
		t.Errorf("limit = %d, default %d, want 4242 for both", e.AgentCommandMemoryMiB, e.AgentCommandMemoryDefaultMiB)
	}
	for memory, want := range map[uint64]int{0: 16384, 1 << 30: 1024, 8 << 30: 4096, 32 << 30: 16384, 128 << 30: 16384} {
		if got := commandMemoryFor(memory); got != want {
			t.Errorf("commandMemoryFor(%d GiB) = %d, want %d", memory>>30, got, want)
		}
	}
}

func TestPatch_IsAllOrNothing(t *testing.T) {
	f := newFile(t)
	s := Open(t.Context(), f, AgentDirs{}, Past{})
	var events int
	s.OnSave(func(context.Context, marotte.ServerEvent) { events++ })
	before := valuesJSON(t, s)
	two := patchOf(t, `{"debug_logs": true, "nightly_backup": false, "theme": "dark"}`)

	undo := storetest.RefuseSaves(t, f.db, errors.New("the disk is full"))
	if _, err := s.Patch(t.Context(), ByPage, two); err == nil {
		t.Error("Patch = nil on a full disk")
	}
	undo()
	bad := maps.Clone(two)
	bad[KeyWorkspaceTrust] = json.RawMessage(`"maybe"`)
	if _, err := s.Patch(t.Context(), ByPage, bad); err == nil {
		t.Error("Patch = nil with one bad value")
	}
	if got := valuesJSON(t, s); got != before || events != 0 || s.Effective().SettingsRevision != 0 {
		t.Errorf("after two failed patches: %d events, revision %d, settings\n%s\nwant\n%s", events, s.Effective().SettingsRevision, got, before)
	}
	if got := valuesJSON(t, Open(t.Context(), f, AgentDirs{}, Past{})); got != before {
		t.Errorf("a failed patch is in the file:\n%s\nwant\n%s", got, before)
	}
}

func TestPatch_AtOnceLosesNothingAndVersionsLeaveInOrder(t *testing.T) {
	f := newFile(t)
	s := Open(t.Context(), f, AgentDirs{}, Past{})
	var versions []uint64
	s.OnSave(func(_ context.Context, e marotte.ServerEvent) {
		p, ok := e.Payload.(marotte.SettingsUpdatedPayload)
		if !ok {
			t.Errorf("payload %T", e.Payload)
		}
		if at := s.Effective(); at.SettingsEpoch != p.SettingsEpoch || at.SettingsRevision < p.SettingsRevision {
			t.Errorf("an answer at the event has version %d, the event %d", at.SettingsRevision, p.SettingsRevision)
		}
		versions = append(versions, p.SettingsRevision)
	})
	all := []string{`{"notify_pr_status": true}`, `{"notify_bot_rule": true}`, `{"notifications_enabled": true}`, `{"debug_logs": true}`, `{"theme": "dark"}`, `{"last_merge_method": "rebase"}`}
	var wg sync.WaitGroup
	for _, text := range all {
		p := patchOf(t, text)
		wg.Go(func() {
			if _, err := s.Patch(t.Context(), ByPage, p); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	s.Announce(t.Context())
	if want := []uint64{1, 2, 3, 4, 5, 6, 6}; !slices.Equal(versions, want) {
		t.Errorf("versions = %v, want %v", versions, want)
	}
	for name, got := range map[string]*Store{"in memory": s, "in the file": Open(t.Context(), f, AgentDirs{}, Past{})} {
		e := got.Effective()
		if !e.NotifyPRStatus || !e.NotifyBotRule || !e.NotificationsEnabled || !e.DebugLogs || e.Theme != "dark" || e.LastMergeMethod != "rebase" {
			t.Errorf("%s a patch is lost: %+v", name, e)
		}
	}
}

// Tests of other packages run on InMemory, so it has to answer as a file does.
func TestInMemory_ChangesWhatAFileDoes(t *testing.T) {
	onFile, inMemory := Open(t.Context(), newFile(t), AgentDirs{}, Past{}), InMemory(AgentDirs{})
	for _, key := range slices.Sorted(maps.Keys(ruleCases)) {
		for _, raw := range append(ruleCases[key].good, ruleCases[key].good...) {
			text := fmt.Sprintf(`{%q: %s, "theme": %q}`, key, raw, key)
			if a, b := mustPatch(t, onFile, text), mustPatch(t, inMemory, text); !slices.Equal(a, b) {
				t.Errorf("%s changes %v on a file and %v in memory", text, a, b)
			}
			if a, b := valuesJSON(t, onFile), valuesJSON(t, inMemory); a != b {
				t.Fatalf("%s gives on a file\n%s\nand in memory\n%s", text, a, b)
			}
		}
	}
}

// A value from Now never changes under its reader.
func TestNow_StaysWhatItWas(t *testing.T) {
	for name, s := range map[string]*Store{"file": Open(t.Context(), newFile(t), AgentDirs{}, Past{}), "memory": InMemory(AgentDirs{})} {
		mustPatch(t, s, `{"agent_ignore_files": [".a", ".b"], "agent_command_memory_mib": 2048}`)
		v := s.Now()
		mustPatch(t, s, `{"agent_ignore_files": [".c", ".d"], "agent_command_memory_mib": 4096}`)
		if !slices.Equal(v.AgentIgnoreFiles, []string{".a", ".b"}) || v.CommandMemoryMiB() != 2048 {
			t.Errorf("%s: %v, %d", name, v.AgentIgnoreFiles, v.CommandMemoryMiB())
		}
	}
}

func TestStore_ThatCouldNotBeReadHasTheDefaultsAndSavesNothing(t *testing.T) {
	broken := newFile(t)
	plant(t, broken, "chats", `not json`)
	for name, f := range map[string]file{"not open": shutFile{}, "not readable": broken} {
		t.Run(name, func(t *testing.T) {
			s := Open(t.Context(), f, AgentDirs{}, Past{})
			if s.Known() || valuesJSON(t, s) != valuesJSON(t, Open(t.Context(), newFile(t), AgentDirs{}, Past{})) {
				t.Errorf("Known = %v, %s", s.Known(), valuesJSON(t, s))
			}
			if days, ok := s.DaysKept(t.Context()); ok || !s.KeepsClosed() {
				t.Errorf("DaysKept = %d, %v, KeepsClosed = %v; want nothing deleted", days, ok, s.KeepsClosed())
			}
			if _, err := s.Patch(t.Context(), ByPage, patchOf(t, `{"debug_logs": true}`)); err == nil || name == "not open" && !errors.Is(err, errShut) {
				t.Errorf("Patch = %v, want the file's error", err)
			}
			if s.Now().DebugLogs {
				t.Error("a patch that failed is in force")
			}
			if isClosed(s.WhenStarted()) {
				t.Error("what waits for the confirmation begins")
			}
		})
	}
}

func TestDaysKept(t *testing.T) {
	for body, want := range map[string]struct {
		days      int
		ok, keeps bool
	}{
		`{}`:                             {days: 7, ok: true, keeps: true},
		`{"chat_retention_days": 30}`:    {days: 30, ok: true, keeps: true},
		`{"chat_retention_days": -1}`:    {days: -1, ok: true, keeps: true},
		`{"chat_retention_days": 0}`:     {days: 0, ok: true},
		`{"chat_retention_days": 40000}`: {days: -1, keeps: true},
		`{"chat_retention_days": -5}`:    {days: -1, keeps: true},
		`{"chat_retention_days": "0"}`:   {days: -1, keeps: true},
		`[]`:                             {days: -1, keeps: true},
	} {
		f := newFile(t)
		plant(t, f, "chats", body)
		s := Open(t.Context(), f, AgentDirs{}, Past{})
		if days, ok := s.DaysKept(t.Context()); days != want.days || ok != want.ok || s.KeepsClosed() != want.keeps {
			t.Errorf("%s: DaysKept = %d, %v, KeepsClosed = %v; want %+v", body, days, ok, s.KeepsClosed(), want)
		}
	}
	s := Open(t.Context(), newFile(t), AgentDirs{}, Past{})
	mustPatch(t, s, `{"chat_retention_days": 0}`)
	s.file = shutFile{}
	if _, ok := s.DaysKept(t.Context()); ok || !s.KeepsClosed() {
		t.Error("a file that went away still lets marotte delete")
	}
}

func TestPrunesStepLogs_NotOnAValueThatDoesNotPass(t *testing.T) {
	for body, want := range map[string]bool{`{}`: true, `{"prune_step_logs": false}`: false, `{"prune_step_logs": "yes"}`: false, `{"prune_step_logs": 1}`: false} {
		f := newFile(t)
		plant(t, f, "chats", body)
		if got := Open(t.Context(), f, AgentDirs{}, Past{}).PrunesStepLogs(t.Context()); got != want {
			t.Errorf("%s: PrunesStepLogs = %v, want %v", body, got, want)
		}
	}
}

func TestInvalid_EndsWhenThePersonChoosesAgain(t *testing.T) {
	f := newFile(t)
	plant(t, f, "security", `{"workspace_trust": "maybe", "supervised_default": true}`)
	s := Open(t.Context(), f, AgentDirs{}, Past{})
	mustPatch(t, s, `{"bot_auto_approve": true}`)
	e := s.Effective()
	if !s.Now().Invalid(KeyWorkspaceTrust) || !s.Now().SupervisedDefault || !s.Now().BotAutoApprove ||
		!slices.Equal(e.RejectedKeys, []string{KeyWorkspaceTrust}) || e.RejectedValues[KeyWorkspaceTrust] == "" {
		t.Errorf("another choice in the section: invalid %v, values %+v, rejected %v", s.Now().Invalid(KeyWorkspaceTrust), s.Now().Security, e.RejectedValues)
	}
	mustPatch(t, s, `{"workspace_trust": "trusted"}`)
	for name, got := range map[string]*Store{"now": s, "at the next start": Open(t.Context(), f, AgentDirs{}, Past{})} {
		if got.Now().Invalid(KeyWorkspaceTrust) || len(got.Effective().RejectedKeys) != 0 || got.Now().WorkspaceTrust != "trusted" {
			t.Errorf("%s: still invalid after the choice", name)
		}
	}
}

func TestKeys_WhoMayWriteWhat(t *testing.T) {
	keys := []string{"additional_directories", "bot_auto_approve", "bots_by_agents_enabled", "debug_logs", "held_kiro_settings", "last_merge_method", "model_fallback_seeded", "nope", "security_profile", "settings_epoch", "supervised_default", "theme", "workspace_trust"}
	if got, want := UnknownKeys(keys), []string{"held_kiro_settings", "model_fallback_seeded", "nope", "settings_epoch"}; !slices.Equal(got, want) {
		t.Errorf("UnknownKeys = %v, want %v", got, want)
	}
	if got, want := OwnerKeys(keys), []string{"additional_directories", "bot_auto_approve", "bots_by_agents_enabled", "security_profile", "supervised_default", "workspace_trust"}; !slices.Equal(got, want) {
		t.Errorf("OwnerKeys = %v, want %v", got, want)
	}
	for _, text := range []string{`{"theme": 1}`, `{"theme": null}`, `{"last_merge_method": true}`} {
		if _, err := Open(t.Context(), newFile(t), AgentDirs{}, Past{}).Patch(t.Context(), ByPage, patchOf(t, text)); err == nil {
			t.Errorf("Patch(%s) = nil", text)
		}
	}
}

func TestHistoryWindow_IsAtMostDaysKept(t *testing.T) {
	for _, tc := range []struct {
		hours, days int
		want        time.Duration
	}{{24, 7, 24 * time.Hour}, {168, 1, 24 * time.Hour}, {168, 7, 168 * time.Hour}, {48, -1, 48 * time.Hour}, {48, 0, 48 * time.Hour}} {
		v := newState().Values
		v.HistoryWindowHours, v.ChatRetentionDays = tc.hours, tc.days
		if got := v.HistoryWindow(); got != tc.want {
			t.Errorf("%d hours with %d days kept = %v, want %v", tc.hours, tc.days, got, tc.want)
		}
	}
}
