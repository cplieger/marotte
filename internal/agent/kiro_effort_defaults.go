package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/cplieger/marotte/internal/kirorelease"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/settings"
)

// kiroModelDefaultsKey is kiro-cli's saved per-model reasoning defaults: model id to an entry holding the effort
// at output_config.effort or reasoning.effort, and thinking.type.
const kiroModelDefaultsKey = "chat.modelDefaults"

// The entry's effort paths in kiro-cli's read order, and the thinking block its picker keeps coherent with them.
var effortEntryPaths = []string{"output_config", "reasoning"}

const (
	thinkingAdaptive = "adaptive"
	thinkingDisabled = "disabled"
	// effortXHigh and max are the levels kiro-cli's picker refuses to leave running with thinking disabled.
	effortXHigh = "xhigh"
)

// effortWriteTimeout bounds one `kiro-cli settings` write of the map.
const effortWriteTimeout = 5 * time.Second

// modelDefaultsFields is chat.modelDefaults in the workspace file, then the global one; while untrusted answers true
// (an untrusted engine reads no workspace settings file) the global one alone.
type modelDefaultsFields struct {
	workspace, global *cachedField[json.RawMessage]
	untrusted         func() bool
}

func newModelDefaultsFields(workDir string) modelDefaultsFields {
	ws := ""
	if workDir != "" {
		ws = filepath.Join(workDir, filepath.FromSlash(workspaceKiroSettingsFile))
	}
	return modelDefaultsFields{
		workspace: newCachedField[json.RawMessage](ws, kiroModelDefaultsKey, nil),
		global:    newCachedField[json.RawMessage](kiroSettingsPath(), kiroModelDefaultsKey, nil),
	}
}

// resolve is the map in force: the workspace file's whenever it holds the key, else the global one's. kiro-cli
// layers its files per top-level key, so the two maps are never merged, and a workspace value that is not an
// object means no defaults at all.
func (f modelDefaultsFields) resolve() map[string]json.RawMessage {
	var raw json.RawMessage
	if f.untrusted == nil || !f.untrusted() {
		raw = f.workspace.get()
	}
	if raw == nil {
		raw = f.global.get()
	}
	return entriesOf(raw)
}

func entriesOf(raw json.RawMessage) map[string]json.RawMessage {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	return m
}

// effortFor is model's saved level, "" when none is saved or it is not an effort id.
func (f modelDefaultsFields) effortFor(model string) string {
	if model == "" {
		return ""
	}
	level, _ := savedEffort(f.resolve()[model])
	return level
}

// efforts is every model's saved level; an empty model id names no model.
func (f modelDefaultsFields) efforts() map[string]string {
	out := map[string]string{}
	for model, entry := range f.resolve() {
		if level, _ := savedEffort(entry); level != "" && model != "" {
			out[model] = level
		}
	}
	return out
}

// savedEffort is an entry's level and the path holding it: the first non-empty string of effortEntryPaths, kept
// only when it is an effort id.
func savedEffort(entry json.RawMessage) (level, path string) {
	var m map[string]json.RawMessage
	if json.Unmarshal(entry, &m) != nil {
		return "", ""
	}
	for _, p := range effortEntryPaths {
		var leaf struct {
			Effort string `json:"effort"`
		}
		if json.Unmarshal(m[p], &leaf) != nil || leaf.Effort == "" {
			continue
		}
		if !marotte.EffortLevel(leaf.Effort).Valid() {
			return "", ""
		}
		return leaf.Effort, p
	}
	return "", ""
}

// effortPick is one landed pick and the catalog facts its save depends on.
type effortPick struct {
	model, level, schemaPath string
	toggleable, defaultOff   bool
}

// leafPath is where pick's level is saved: the catalog's schema path, else the path entry already uses, else ""
// for none, which kiro-cli applies to the session only.
func (p *effortPick) leafPath(entry json.RawMessage) string {
	if slices.Contains(effortEntryPaths, p.schemaPath) {
		return p.schemaPath
	}
	_, path := savedEffort(entry)
	return path
}

// mergeEffortDefault is global with pick saved under path, as kiro-cli's picker edits it: the leaf set, the other
// effort leaf deleted with an emptied parent, every other key kept, and thinking.type turned adaptive when an
// xhigh or max level would otherwise run with thinking off. changed is false when the result equals global.
func mergeEffortDefault(global map[string]json.RawMessage, pick *effortPick, path string) (map[string]json.RawMessage, bool) {
	entry := decodeEffortEntry(global[pick.model])
	setEffortLeaf(entry, path, pick.level)
	if pick.toggleable && (pick.level == effortXHigh || pick.level == string(marotte.EffortMax)) {
		keepThinkingOn(entry, pick.defaultOff)
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		return global, false
	}
	if old, ok := global[pick.model]; ok && sameJSON(old, raw) {
		return global, false
	}
	out := make(map[string]json.RawMessage, len(global)+1)
	maps.Copy(out, global)
	out[pick.model] = raw
	return out, true
}

// decodeEffortEntry is a model's saved entry as a map, numbers kept exact; an absent or unreadable entry is empty.
func decodeEffortEntry(old json.RawMessage) map[string]any {
	entry := map[string]any{}
	if old == nil {
		return entry
	}
	dec := json.NewDecoder(bytes.NewReader(old))
	dec.UseNumber()
	if dec.Decode(&entry) != nil || entry == nil {
		return map[string]any{}
	}
	// A second value after the entry makes it unreadable.
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return map[string]any{}
	}
	return entry
}

// setEffortLeaf sets level at path's effort and deletes the other path's effort, dropping a parent it empties.
func setEffortLeaf(entry map[string]any, path, level string) {
	for _, p := range effortEntryPaths {
		block, _ := entry[p].(map[string]any)
		if p == path {
			if block == nil {
				block = map[string]any{}
			}
			block["effort"] = level
			entry[p] = block
			continue
		}
		if block == nil {
			continue
		}
		delete(block, "effort")
		if len(block) == 0 {
			delete(entry, p)
		}
	}
}

// keepThinkingOn turns thinking.type adaptive when it is saved disabled, or unset on a model whose default is off.
func keepThinkingOn(entry map[string]any, defaultOff bool) {
	thinking, _ := entry["thinking"].(map[string]any)
	saved, _ := thinking["type"].(string)
	if saved != thinkingDisabled && (saved != "" || !defaultOff) {
		return
	}
	if thinking == nil {
		thinking = map[string]any{}
	}
	thinking["type"] = thinkingAdaptive
	entry["thinking"] = thinking
}

// sameJSON compares two documents by value, so a key order kiro-cli wrote differently is no change.
func sameJSON(a, b json.RawMessage) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	ca, errA := json.Marshal(x)
	cb, errB := json.Marshal(y)
	return errA == nil && errB == nil && bytes.Equal(ca, cb)
}

// kiroCLIRun runs one kiro-cli command; *kirorelease.Runner satisfies it.
type kiroCLIRun interface {
	Run(ctx context.Context, args ...string) ([]byte, error)
}

// effortDefaultsWriter saves picks into the global file's chat.modelDefaults through `kiro-cli settings`.
type effortDefaultsWriter struct {
	run kiroCLIRun
	// path is the kiro-cli binary, "" while none is installed.
	path func() string
	// mu serialises read, merge and write, so two picks on different models never drop one.
	mu sync.Mutex
}

// effortSave is how a pick's default save ended.
type effortSave int

const (
	// effortSaveSkipped: no writer is wired, as in a runtime built without one.
	effortSaveSkipped effortSave = iota
	// effortSaveUnchanged: the saved map already held the level.
	effortSaveUnchanged
	// effortSaveWritten: kiro-cli wrote the changed map.
	effortSaveWritten
	// effortSaveChatOnly: the model names no effort path to save under, so only the chat took the level.
	effortSaveChatOnly
	// effortSaveFailed: kiro-cli is not installed, the saved map could not be read or kiro-cli refused the write; only
	// the chat took the level.
	effortSaveFailed
)

// remember saves pick and answers how the save ended. A failure logs, and the caller tells the user.
func (w *effortDefaultsWriter) remember(ctx context.Context, fields modelDefaultsFields, pick *effortPick) effortSave {
	if w == nil || w.run == nil || w.path == nil {
		return effortSaveSkipped
	}
	if w.path() == "" {
		slog.Warn("effort default not saved: kiro-cli is not installed", "model", pick.model, "level", pick.level)
		return effortSaveFailed
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	// A whole-key write built from an unread or unparsed map would erase every other model's saved level.
	raw, err := fields.global.read()
	var global map[string]json.RawMessage
	if err == nil && raw != nil {
		err = json.Unmarshal(raw, &global)
		// A JSON null decodes into a nil map without error, yet is no object of saved levels.
		if err == nil && global == nil {
			err = errors.New(kiroModelDefaultsKey + " is null, not an object")
		}
	}
	if err != nil {
		slog.Warn("effort default not saved: kiro-cli's saved defaults could not be read", "model", pick.model,
			"level", pick.level, "error", logsafe.Field(err.Error()))
		return effortSaveFailed
	}
	path := pick.leafPath(global[pick.model])
	if path == "" {
		slog.Debug("effort default not saved: the model names no effort path", "model", pick.model, "level", pick.level)
		return effortSaveChatOnly
	}
	merged, changed := mergeEffortDefault(global, pick, path)
	if !changed {
		return effortSaveUnchanged
	}
	value, err := json.Marshal(merged)
	if err != nil {
		return effortSaveFailed
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), effortWriteTimeout)
	defer cancel()
	if out, err := w.run.Run(ctx, "settings", "--global", kiroModelDefaultsKey, string(value)); err != nil {
		slog.Warn("effort default not saved", "model", pick.model, "level", pick.level,
			"exit", kirorelease.ExitDetail(err), "output_bytes", kirorelease.OutputBytes(err, out))
		return effortSaveFailed
	}
	return effortSaveWritten
}

// EffortDefaults is kiro-cli's saved effort level per model, as modelDefaultsFields.resolve reads the files.
func (st *Settings) EffortDefaults() map[string]string {
	return st.lifecycle.kiroModelDefaults.efforts()
}

// RememberEffort saves level as model's kiro-cli default when the catalog offers it the tier, and announces the
// change. An empty model or a level equal to the saved one writes nothing and says nothing. A save kiro-cli could not
// make (the model names no effort path, or kiro-cli refuses the write) tells chatID's user that only the chat took the
// level, as kiro-cli's picker does.
func (bc *bridgeCoordinator) RememberEffort(ctx context.Context, chatID marotte.ChatID, model string, level marotte.EffortLevel) {
	if model == "" {
		return
	}
	if tiers := bc.catalog.tiersOf(model); tiers.known == tiersListed && !slices.Contains(tiers.levels, string(level)) {
		return
	}
	pick := &effortPick{
		model: model, level: string(level), schemaPath: bc.catalog.effortSchemaPathOf(model),
		toggleable: bc.catalog.thinkingToggleable(model), defaultOff: bc.catalog.thinkingDefaultOff(model),
	}
	var message string
	switch bc.lifecycle.effortDefaults.remember(ctx, bc.lifecycle.kiroModelDefaults, pick) {
	case effortSaveWritten:
		settings.Announce(ctx, bc.lifecycle.configDir, bc.broadcast)
		return
	case effortSaveChatOnly:
		message = "This chat uses " + string(level) + ". Kiro has no saved default for " + model +
			"'s effort, so new chats keep theirs."
	case effortSaveFailed:
		message = "This chat uses " + string(level) + ", but Kiro could not save it as " + model +
			"'s default, so new chats keep the previous one."
	default:
		return
	}
	bc.broadcast(ctx, marotte.NewEvent(marotte.EventError, chatID, marotte.ErrorPayload{
		Code: marotte.ErrCodeEffortDefaultNotSaved, Message: message,
	}))
}
