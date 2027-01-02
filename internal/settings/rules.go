package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/cplieger/go/core/pathinside"
	"github.com/cplieger/marotte/internal/acpargs"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/memlimit"
	"github.com/cplieger/marotte/internal/nodeopts"
	"github.com/cplieger/toolbelt/v3"
)

// The values of KeySpecPlanning: KAS's own specPlan workflow vocabulary, plus off.
const (
	SpecPlanningOff   = "off"
	SpecPlanningQuick = "quick"
	specPlanningFull  = "full"
)

// The values of a setting that follows kiro-cli until the user chooses. FeatureEnforce is KeyCloudFormationSafety's
// alone.
const (
	FeatureFollowKiro = ""
	FeatureOn         = "on"
	FeatureOff        = "off"
	FeatureEnforce    = "enforce"
)

// OutputStyleDefault is KAS's default output style id, the one prompts never send.
const OutputStyleDefault = "default"

// The values of KeyWorkspaceTrust. Trusted is kiro-cli's own default and sends no flag.
const (
	workspaceTrustTrusted   = "trusted"
	WorkspaceTrustUntrusted = "untrusted"
)

// KeyKnowledgeIndexType's chosen values, KAS's index types: keyword (BM25) and semantic embeddings. KAS's third,
// "accurate", is a legacy alias for best (normalizeIndexType in 3.2.0), so no setting stores it.
const (
	KnowledgeIndexFast = "fast"
	KnowledgeIndexBest = "best"
)

// kiro-cli's own values in 3.2.0: sendMessageDeliveryLimit (Koi), resolveMaxFiles' 1e4 and knowledgeChunking's row.
// Each is withheld when it is the value.
const (
	DefaultChatMessageDeliveryLimit = 50
	DefaultKnowledgeMaxFiles        = 10000
)

// DefaultKnowledgeChunking is the third of them.
var DefaultKnowledgeChunking = marotte.KnowledgeChunking{Size: 512, Overlap: 128}

const (
	// The top is KAS's own: it refuses an autoCompactionThreshold over 80 at the session door.
	autoCompactPctMin  = 50
	autoCompactPctMax  = 80
	autoCompactPctStep = 5
	// A century. A time.Duration holds at most 106,751 days, so a larger count would wrap to a negative window, which
	// every age cutoff reads as already expired.
	retentionDaysMax = 36500
	// The headroom is what a container's limit keeps beyond the heap for the engine's native memory.
	engineHeapMin      = 1024
	engineHeapMax      = 65536
	engineHeapHeadroom = 512
	// 4 TiB is past any machine, so the top only refuses a typo.
	commandMemoryMin = 1024
	commandMemoryMax = 4 << 20
	// Twice the peak of the largest everyday process measured, a WebKit page of 7 GiB.
	commandMemoryDefaultMax = 16 << 10
)

// The longest must not pass tabs.RecentHold, or a widening would reach closes the tab store has dropped already.
var historyWindowChoices = []int{1, 6, 12, 24, 48, 72, 168}

var (
	workflowCreatorEfforts = []string{"low", "medium", "high", "xhigh", "max"} // KAS's gce in 3.2.0
	codeReviewLaunches     = []string{marotte.CodeReviewLaunchWhenAsked, marotte.CodeReviewLaunchBeforePR, marotte.CodeReviewLaunchAutofix}
)

// CodeReviewLaunches returns a copy of the values code_review_launch accepts.
//
//deadset:ignore DS1102 -- the kascap census checks every value against kiro-cli's bundle through it
func CodeReviewLaunches() []string { return slices.Clone(codeReviewLaunches) }

// WorkflowCreatorEfforts returns a copy of the levels workflow_creator_effort accepts besides unset.
//
//deadset:ignore DS1102 -- the kascap census checks every value against kiro-cli's bundle through it
func WorkflowCreatorEfforts() []string { return slices.Clone(workflowCreatorEfforts) }

// rule says what is wrong with a value of key, as the page shows it: with the bounds, never with the value, which can be
// a secret pasted into the wrong field.
type rule func(key string, raw json.RawMessage) error

const notAccepted = "has a value the setting does not accept"

// rules are the settings that take less than their type. Each holds for a stored value and for a patch alike.
var rules = map[string]rule{
	KeyInterruptMode: takes(notAccepted, marotte.InterruptMode.Valid),

	KeySpecPlanning:             oneOf(SpecPlanningOff, SpecPlanningQuick, specPlanningFull),
	KeyWorkValidation:           oneOf(FeatureFollowKiro, FeatureOn, FeatureOff),
	KeyDefaultV2:                oneOf(FeatureFollowKiro, FeatureOn, FeatureOff),
	KeyCloudFormationSafety:     oneOf(FeatureFollowKiro, FeatureOn, FeatureOff, FeatureEnforce),
	KeyAutoRouting:              oneOf(FeatureFollowKiro, FeatureOn, FeatureOff),
	KeyAutoDelegation:           oneOf(FeatureFollowKiro, FeatureOn, FeatureOff),
	KeyWorkflowLaunch:           oneOf(marotte.WorkflowLaunchWhenAsked, marotte.WorkflowLaunchLargeTasks, marotte.WorkflowLaunchDelegateAll),
	KeyWorkflowCreatorEffort:    oneOf(append([]string{""}, workflowCreatorEfforts...)...),
	KeyCodeReviewLaunch:         oneOf(codeReviewLaunches...),
	KeyOutputStyle:              takes(notAccepted, isOutputStyle),
	KeyTerminalCommandTimeoutMs: takes(notAccepted, offOr(1000, 1_800_000)), // KAS ignores its whole terminal object otherwise
	KeyChatMessageDeliveryLimit: takes(notAccepted, func(n int) bool { return n >= 1 && n <= 500 }),

	KeyEngineHeapMiB: func(key string, raw json.RawMessage) error { return checkHeap(key, raw, engineHeapMax) },
	KeyAgentCommandMemoryMiB: takes(fmt.Sprintf("must be 0 (off) or from %d to %d MiB", commandMemoryMin, commandMemoryMax),
		offOr(commandMemoryMin, commandMemoryMax)),

	KeyKnowledgeIndexType: takes(fmt.Sprintf(`must be "", %q or %q`, KnowledgeIndexFast, KnowledgeIndexBest),
		func(v string) bool { return v == "" || v == KnowledgeIndexFast || v == KnowledgeIndexBest }),
	KeyKnowledgeIncludePatterns: checkPatterns,
	KeyKnowledgeExcludePatterns: checkPatterns,
	KeyKnowledgeMaxFiles:        takes("must be a whole number of at least 1", func(n int) bool { return n >= 1 }),
	// Both have to be there, so that a value written by half is not an overlap of 0.
	KeyKnowledgeChunking: takes("must have a size of at least 64 words and an overlap from 0 to below the size",
		func(c struct{ Size, Overlap *int }) bool {
			return c.Size != nil && c.Overlap != nil && *c.Size >= 64 && *c.Overlap >= 0 && *c.Overlap < *c.Size
		}),

	KeyAutoCompactPct: takes(fmt.Sprintf("must be a whole number from %d to %d in steps of %d", autoCompactPctMin, autoCompactPctMax, autoCompactPctStep),
		func(n int) bool {
			return n >= autoCompactPctMin && n <= autoCompactPctMax && n%autoCompactPctStep == 0
		}),
	KeyCompactionInstructions: takes(fmt.Sprintf("must be text of at most %d characters", marotte.MaxCompactInstructionUnits), marotte.CompactInstructionsValid),
	KeyChatRetentionDays: takes(fmt.Sprintf("must be a whole number of days from -1 to %d", retentionDaysMax),
		func(n int) bool { return n >= -1 && n <= retentionDaysMax }),
	KeyHistoryWindowHours: takes("must be one of 1, 6, 12, 24, 48, 72 or 168", func(n int) bool { return slices.Contains(historyWindowChoices, n) }),

	KeyWorkspaceTrust: oneOf(workspaceTrustTrusted, WorkspaceTrustUntrusted),
	KeyBrowseRoots:    checkBrowseRoots,
	KeyBridgeEnv:      checkEnvNames,
	KeyACPArgs:        checkACPArgs,
	KeyToolCatalogURL: takes("must be an https address on the internet, without a port, a name or a password in it", isCatalogAddress),
	keyVapidSubject:   takes("must be an email address after mailto:, or an address that begins with https://", isContact),
}

// patchRules take the place of rules for a patch, where a stored value has another answer: the heap depends on this
// machine, and of the two lists a reader leaves out the entries that do not pass (AgentIgnoreList, AgentDirs.Assess).
var patchRules = map[string]rule{
	KeyEngineHeapMiB:         checkHeapHere,
	KeyAgentIgnoreFiles:      checkIgnoreFiles,
	KeyAdditionalDirectories: checkFolders,
}

// refuse is what is wrong with raw as a new value of key.
func refuse(key string, raw json.RawMessage) error {
	if r := patchRules[key]; r != nil {
		return r(key, raw)
	}
	if r := rules[key]; r != nil {
		return r(key, raw)
	}
	i, isSetting := home[key]
	if _, isText := decode[string](raw); isSetting && !sections[i].fits(key, raw) || !isSetting && !isText {
		return fmt.Errorf("%s %s", key, notAccepted)
	}
	return nil
}

// decode refuses null, which encoding/json would leave as it was and report as success.
func decode[T any](raw json.RawMessage) (v T, ok bool) {
	return v, !isNull(raw) && json.Unmarshal(raw, &v) == nil
}

func isNull(raw json.RawMessage) bool { return string(raw) == "null" }

func takes[T any](sentence string, ok func(T) bool) rule {
	return func(key string, raw json.RawMessage) error {
		if v, fits := decode[T](raw); !fits || !ok(v) {
			return errors.New(key + " " + sentence)
		}
		return nil
	}
}

func oneOf(all ...string) rule {
	return takes(notAccepted, func(v string) bool { return slices.Contains(all, v) })
}

func offOr(low, high int) func(int) bool {
	return func(n int) bool { return n == 0 || n >= low && n <= high }
}

// isOutputStyle asks for the shape of an id alone: which there are is KAS's to say, and it reads one it does not serve as
// the default.
func isOutputStyle(v string) bool {
	return v != "" && len(v) <= 64 && strings.Trim(v, "abcdefghijklmnopqrstuvwxyz0123456789_-") == ""
}

func checkPatterns(key string, raw json.RawMessage) error {
	all, ok := decode[[]string](raw)
	if !ok {
		return fmt.Errorf("%s must be a list of patterns", key)
	}
	for i, p := range all {
		if p == "" || strings.TrimSpace(p) != p {
			return fmt.Errorf("%s entry %d is empty or has surrounding spaces", key, i+1)
		}
	}
	return nil
}

// isCatalogAddress takes "" too, which is the project on GitHub. A password in an address is refused, since each program
// with a key may read the settings.
func isCatalogAddress(v string) bool {
	u, err := url.Parse(v)
	return v == "" || err == nil && u.User == nil && toolbelt.CheckCatalogURL(v) == nil
}

// isContact takes "" too, which is marotte's own.
func isContact(v string) bool {
	if v == "" {
		return true
	}
	u, err := url.Parse(v)
	return err == nil && u.User == nil &&
		(u.Scheme == "https" && u.Host != "" || u.Scheme == "mailto" && strings.Contains(u.Opaque, "@"))
}

// checkBrowseRoots judges what the disk has no say in; the file browser judges each folder again when it opens it.
func checkBrowseRoots(key string, raw json.RawMessage) error {
	all, ok := decode[[]string](raw)
	if !ok {
		return fmt.Errorf("%s must be a list of folder paths", key)
	}
	for i, dir := range all {
		switch {
		case !filepath.IsAbs(dir) || filepath.Clean(dir) != dir:
			return entryError(key, i, "give an absolute path without a trailing slash, doubled slashes or . and .. parts")
		case dir == "/":
			return entryError(key, i, "the filesystem root would show everything")
		case slices.ContainsFunc([]string{"/proc", "/sys", "/dev"}, func(tree string) bool { return pathinside.Root(tree).Contains(dir) }):
			return entryError(key, i, "the kernel's own folders cannot be shown")
		}
	}
	return repeats(key, all)
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func checkEnvNames(key string, raw json.RawMessage) error {
	all, ok := decode[[]string](raw)
	if !ok {
		return fmt.Errorf("%s must be a list of names of variables", key)
	}
	for i, name := range all {
		switch {
		case !envName.MatchString(name):
			return entryError(key, i, "it is no name of a variable: give the name alone, without its value")
		case name == "KIRO_API_KEY":
			return entryError(key, i, "enter Kiro's API key with the Kiro account, and marotte hands it over")
		}
	}
	return repeats(key, all)
}

func checkACPArgs(key string, raw json.RawMessage) error {
	flags, ok := decode[string](raw)
	if !ok || strings.ContainsFunc(flags, unicode.IsControl) {
		return fmt.Errorf("%s must be flags on one line", key)
	}
	if err := acpargs.Refused(flags); err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	return nil
}

func checkHeap(key string, raw json.RawMessage, high int) error {
	n, ok := decode[int](raw)
	switch {
	case !ok:
		return fmt.Errorf("%s must be a whole number of MiB", key)
	case !offOr(engineHeapMin, high)(n):
		return fmt.Errorf("%s must be 0 (kiro-cli's default) or from %d to %d MiB", key, engineHeapMin, high)
	}
	return nil
}

// nodeOptionsEnv and containerLimit are vars for tests.
var (
	nodeOptionsEnv = func() string { return os.Getenv("NODE_OPTIONS") }
	containerLimit = memlimit.Limit
)

// checkHeapHere also holds the heap against the container's memory and marotte's own NODE_OPTIONS.
func checkHeapHere(key string, raw json.RawMessage) error {
	high := engineHeapMax
	if bytes, _ := containerLimit(); bytes > 0 {
		high = min(high, int(bytes>>20)-engineHeapHeadroom)
	}
	if err := checkHeap(key, raw, high); err != nil {
		return err
	}
	if n, _ := decode[int](raw); n != 0 {
		if _, err := nodeopts.WithHeapLimit(nodeOptionsEnv(), n); err != nil {
			return fmt.Errorf("marotte's NODE_OPTIONS environment variable is malformed (%w), so the memory limit cannot be applied "+
				"and kiro-cli cannot start. Fix the variable", err)
		}
	}
	return nil
}

// defaultCommandMemoryMiB is commandMemoryDefaultMax, or half of this machine's memory when that is less, so on a small
// machine one runaway command leaves the other half to the engine, marotte and the host.
var defaultCommandMemoryMiB = sync.OnceValue(func() int { return commandMemoryFor(machineMemory()) })

func commandMemoryFor(memory uint64) int {
	half := int(memory >> 21)
	if half <= 0 {
		return commandMemoryDefaultMax
	}
	return max(commandMemoryMin, min(commandMemoryDefaultMax, half))
}

// machineMemory is the memory marotte may use, in bytes: the container's limit, else the host's RAM, else 0.
func machineMemory() uint64 {
	if limit, _ := memlimit.Limit(); limit > 0 {
		return uint64(limit)
	}
	var si syscall.Sysinfo_t
	if syscall.Sysinfo(&si) != nil {
		return 0
	}
	return si.Totalram * uint64(si.Unit)
}

// CommandMemoryMiB is the limit in force on each process of an agent command, 0 for none.
func (v *Values) CommandMemoryMiB() int {
	if n := v.AgentCommandMemoryMiB; n != nil && n.Valid {
		return n.V
	}
	return defaultCommandMemoryMiB()
}

// Zone is the time zone of the nightly backup and of the Bots' rules, the server's own clock while nobody chose one.
func (v *Values) Zone() *time.Location {
	loc, err := v.General.TimeZone.Location()
	if err != nil { // the check of the section lets none pass
		return time.Local
	}
	return loc
}

// HistoryWindow is how long a closed chat stays in the sidebar's History, at most Days kept when that is above 0. At 0
// the page hides the section.
func (v *Values) HistoryWindow() time.Duration {
	hours := v.HistoryWindowHours
	if v.ChatRetentionDays > 0 {
		hours = min(hours, v.ChatRetentionDays*24)
	}
	return time.Duration(hours) * time.Hour
}

// rejectedReason is why a stored value is not in force, never the value itself.
func rejectedReason(key string) string {
	if key == KeyChatRetentionDays {
		return "not a valid days count"
	}
	return "the stored value does not fit its type"
}
