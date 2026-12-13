package server

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/kirorelease"
	"github.com/cplieger/marotte/internal/marotte"
)

const (
	// diagnosticsMaxBytes caps the report kiro-cli may print; a longer one cannot be projected and is refused.
	diagnosticsMaxBytes = 256 * 1024

	// settingsListMaxBytes is the hostile-output bound on the `settings list` document.
	settingsListMaxBytes = 64 * 1024
)

// cliRunner abstracts subprocess execution for kiro-cli commands.
type cliRunner interface {
	// Run executes the CLI and returns combined stdout+stderr.
	Run(ctx context.Context, args ...string) ([]byte, error)
	// RunStdoutCapped executes the CLI capturing STDOUT only, stopping at limit
	// bytes and reporting whether it truncated. stderr is counted and logged by
	// size, never kept, returned or merged into the result.
	RunStdoutCapped(ctx context.Context, limit int, args ...string) (out []byte, truncated bool, err error)
}

var _ cliRunner = (*kirorelease.Runner)(nil)

type cliTimeouts struct {
	Diagnostics time.Duration
	Settings    time.Duration
}

func defaultCLITimeouts() cliTimeouts {
	return cliTimeouts{
		Diagnostics: 20 * time.Second,
		Settings:    3 * time.Second,
	}
}

// settingKind is the value vocabulary of a kiro-cli setting. settingInt has no user yet; it stays as
// the validation vocabulary for the next numeric setting. A settingModel setting is written by
// writeKiroModelSetting, where "" deletes the key.
type settingKind int

const (
	settingBool settingKind = iota
	settingInt
	settingModel
	_settingKindCount // must remain last — compile-time exhaustiveness guard
)

// Fails to compile if a settingKind is added without updating safeKiroSettingValueFor.
var _ = [1]struct{}{}[_settingKindCount-3]

const (
	kiroTrue  = "true"
	kiroFalse = "false"
)

type settingMeta struct {
	// Seed is written where kiro-cli holds no value; empty seeds nothing, so kiro-cli's own default applies.
	Seed string
	Kind settingKind
}

// allowedKiroSettings bounds what /api/kiro-settings can read and write. Only keys with a
// kiro-cli-SIDE role belong: KAS's ACP path reads no kiro-cli setting, so a chat change
// goes through internal/kascap's table instead.
var allowedKiroSettings = map[string]settingMeta{
	"chat.enableKnowledge":    {Kind: settingBool, Seed: kiroTrue},
	"chat.enableSubagent":     {Kind: settingBool, Seed: kiroTrue},
	"chat.enablePromptHints":  {Kind: settingBool, Seed: kiroTrue},
	marotte.KiroHookStatusKey: {Kind: settingBool, Seed: kiroTrue},
	"telemetry.enabled":       {Kind: settingBool},
	// cleanup.periodDays is NOT here: marotte owns chat retention and pins kiro-cli's purge off.
	"chat.disableInheritingDefaultResources": {Kind: settingBool, Seed: kiroFalse},
	// No Seed: unset is KAS's own default, which a new chat then opens on.
	marotte.KiroDefaultModelKey: {Kind: settingModel},
}

func safeKiroSetting(k string) string {
	if _, ok := allowedKiroSettings[k]; ok {
		return k
	}
	return ""
}

func safeKiroSettingValueFor(v string, kind settingKind) string {
	switch kind {
	case settingBool:
		if v == kiroTrue || v == kiroFalse {
			return v
		}
		return ""
	case settingInt:
		return safeKiroIntValue(v)
	case settingModel:
		if v != "" && ids.ValidIdent(v) {
			return v
		}
		return ""
	case _settingKindCount:
	}
	return ""
}

// safeKiroIntValue is v when it is 1 to 4 decimal digits, else "".
func safeKiroIntValue(v string) string {
	if v == "" || len(v) > 4 {
		return ""
	}
	for _, c := range v {
		if c < '0' || c > '9' {
			return ""
		}
	}
	return v
}

// kiroSettingsCommand is kiro-cli's subcommand that lists, writes and deletes its settings.
const kiroSettingsCommand = "settings"

// settingsListArgs reads every kiro-cli setting in ONE invocation (one flat JSON object).
var settingsListArgs = []string{kiroSettingsCommand, "list", "--format", "json"}

// errSettingsListNotObject is a settings list that decoded to JSON null: no document, where `{}` is one with no keys.
var errSettingsListNotObject = errors.New("settings list is not a JSON object")

// parseKiroSettingsList maps the settings-list document to string values, keeping only
// allowlisted keys.
func parseKiroSettingsList(raw []byte) (map[string]string, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, err
	}
	if obj == nil {
		return nil, errSettingsListNotObject
	}
	out := make(map[string]string, len(allowedKiroSettings))
	for k, v := range obj {
		if safeKiroSetting(k) == "" {
			continue
		}
		out[k] = kiroSettingValueText(v)
	}
	return out, nil
}

// kiroSettingValueText renders one JSON setting value as the string the wire
// carries: a JSON string is unquoted, a bool or number is its own literal.
func kiroSettingValueText(v json.RawMessage) string {
	var s string
	if err := json.Unmarshal(v, &s); err == nil {
		return s
	}
	return strings.TrimSpace(string(v))
}

// kiroSettingsKeysParam is the ONE query parameter GET /api/kiro-settings reads.
// Named so unknownKiroSettingsQuery and the reader cannot disagree about it.
const kiroSettingsKeysParam = "keys"

// unknownKiroSettingsQuery reports whether q carries a parameter this endpoint does not
// read: ignoring one would fail OPEN to "the whole allowlist".
func unknownKiroSettingsQuery(q url.Values) bool {
	for name := range q {
		if name != kiroSettingsKeysParam {
			return true
		}
	}
	return false
}

// Absent means every key, and unknown names are dropped.
func requestedKiroSettings(spec string) []string {
	if strings.TrimSpace(spec) == "" {
		return slices.Sorted(maps.Keys(allowedKiroSettings))
	}
	var out []string
	for name := range strings.SplitSeq(spec, ",") {
		key := safeKiroSetting(strings.TrimSpace(name))
		if key == "" || slices.Contains(out, key) {
			continue
		}
		out = append(out, key)
	}
	slices.Sort(out)
	return out
}
