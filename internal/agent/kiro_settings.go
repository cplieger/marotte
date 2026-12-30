package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/cplieger/go/core/filesafe"
	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/userjson"
	"github.com/cplieger/marotte/internal/workspace"
)

// kiroSettingsPath returns kiro-cli's settings file (cli.json, where `kiro-cli settings` persists
// every key), via workspace.KiroHome() so both agree on the location.
func kiroSettingsPath() string {
	if workspace.KiroHome() == ".kiro" {
		// Neither KIRO_HOME nor HOME is set: a relative path would read from CWD. Empty means defaults.
		return ""
	}
	return workspace.KiroSettingsPath("cli.json")
}

// workspaceKiroSettingsFile is the workspace's own kiro-cli settings file, relative to the workspace, whose keys
// kiro-cli resolves over the global file's.
const workspaceKiroSettingsFile = ".kiro/settings/cli.json"

// kiroSettingsMaxBytes bounds a read of a kiro-cli settings file; a larger one reads as unreadable.
const kiroSettingsMaxBytes = 4 << 20

// cachedField reads one JSON value, costing one os.Stat once warm. Staleness checks mtime, inode
// and size: kiro-cli publishes cli.json by rename, so no single signal catches every rewrite.
type cachedField[T any] struct {
	id         filesafe.FileIdentity
	defaultVal T
	value      T
	path       string
	key        string
	size       int64
	mu         sync.Mutex
}

func newCachedField[T any](path, key string, defaultVal T) *cachedField[T] {
	return &cachedField[T]{path: path, key: key, defaultVal: defaultVal, value: defaultVal}
}

// get answers the key's value, or the default when the file, the key or a value of type T is absent.
func (c *cachedField[T]) get() T {
	v, _ := c.read()
	return v
}

// read is get with the cause when the default stands in for a file that exists but could not be read or parsed, or a
// key holding no value of type T; an absent file or key is the default with a nil error.
func (c *cachedField[T]) read() (T, error) {
	if c.path == "" {
		return c.defaultVal, nil
	}

	// No lock across the read: this runs per tool call. Two concurrent misses both reading is benign.
	info, err := os.Stat(c.path)
	if errors.Is(err, os.ErrNotExist) {
		return c.defaultVal, nil
	}
	if err != nil {
		return c.defaultVal, err
	}

	c.mu.Lock()
	id, size, cached := c.id, c.size, c.value
	c.mu.Unlock()
	if id.Matches(info) && info.Size() == size {
		return cached, nil
	}

	// Bounded, regular files only and a non-blocking open: a FIFO or device at the path cannot stall the reader,
	// which can hold the effort writer's lock.
	abs, err := filepath.Abs(c.path)
	if err != nil {
		return c.defaultVal, err
	}
	data, err := filesafe.ReadBounded(context.Background(), abs, kiroSettingsMaxBytes)
	if err != nil {
		return c.defaultVal, err
	}
	body, err := userjson.Body(data)
	if err != nil {
		return c.defaultVal, err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return c.defaultVal, err
	}
	parsed := c.defaultVal
	if v, ok := raw[c.key]; ok {
		var typed T
		if err := json.Unmarshal(v, &typed); err != nil {
			return c.defaultVal, err
		}
		parsed = typed
	}

	// A file that changed again is stale in the safe direction: the next call re-reads.
	c.mu.Lock()
	c.value, c.id, c.size = parsed, filesafe.Identify(info), info.Size()
	c.mu.Unlock()
	return parsed, nil
}

// defaultModelFields is chat.defaultModel in the workspace file, then the global one: kiro-cli's precedence. An
// untrusted engine reads no workspace settings file, so while untrusted answers true only the global one counts.
type defaultModelFields struct {
	workspace, global *cachedField[string]
	untrusted         func() bool
}

func newDefaultModelFields(workDir string) defaultModelFields {
	ws := ""
	if workDir != "" {
		ws = filepath.Join(workDir, filepath.FromSlash(workspaceKiroSettingsFile))
	}
	return defaultModelFields{
		workspace: newCachedField(ws, marotte.KiroDefaultModelKey, ""),
		global:    newCachedField(kiroSettingsPath(), marotte.KiroDefaultModelKey, ""),
	}
}

// resolve is the model a new chat opens on, "" for KAS's own default, and whether the workspace file decided it. A
// value that is not a model id is skipped, as kiro-cli skips it; auto, in any case, is KAS's own default.
func (f defaultModelFields) resolve() (model string, workspacePinned bool) {
	for i, field := range []*cachedField[string]{f.workspace, f.global} {
		if i == 0 && f.untrusted != nil && f.untrusted() {
			continue
		}
		v := field.get()
		if v == "" || !ids.ValidIdent(v) {
			continue
		}
		if strings.EqualFold(v, marotte.ModelAuto) {
			v = ""
		}
		return v, i == 0
	}
	return "", false
}

// HookStatusShown reads kiro-cli's hooks.showStatus from its settings file, true when unset or unreadable.
func (st *Settings) HookStatusShown() bool {
	return st.lifecycle.kiroHookStatus.get()
}

// defaultModel is kiro-cli's chat.defaultModel as defaultModelFields.resolve reads it, that a new chat opens on; "" is
// KAS's own default.
func (st *Settings) defaultModel() string {
	model, _ := st.lifecycle.kiroDefaultModel.resolve()
	return model
}

// DefaultModel is the model a new chat opens on as its session door reads it ("" for Kiro's own default, a value that
// is no model id included) and the workspace file pinning it, relative to the workspace; file is "" when the global
// key decides.
func (rt *Runtime) DefaultModel() (model, file string) {
	model, pinned := rt.lifecycle.kiroDefaultModel.resolve()
	if !pinned {
		return model, ""
	}
	return model, workspaceKiroSettingsFile
}
