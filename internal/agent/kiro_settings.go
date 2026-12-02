package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/cplieger/go/filesafe"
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

// kiroDefaultModelKey is kiro-cli's saved default model for a new chat.
const kiroDefaultModelKey = "chat.defaultModel"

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
	if c.path == "" {
		return c.defaultVal
	}

	// No lock across the read: this runs per tool call. Two concurrent misses both reading is benign.
	info, err := os.Stat(c.path)
	if err != nil {
		return c.defaultVal
	}

	c.mu.Lock()
	id, size, cached := c.id, c.size, c.value
	c.mu.Unlock()
	if id.Matches(info) && info.Size() == size {
		return cached
	}

	data, err := os.ReadFile(c.path) // #nosec G304 -- fixed path
	if err != nil {
		return c.defaultVal
	}
	body, err := userjson.Body(data)
	if err != nil {
		return c.defaultVal
	}
	var raw map[string]json.RawMessage
	if json.Unmarshal(body, &raw) != nil {
		return c.defaultVal
	}
	parsed := c.defaultVal
	if v, ok := raw[c.key]; ok {
		var typed T
		if json.Unmarshal(v, &typed) == nil {
			parsed = typed
		}
	}

	// A file that changed again is stale in the safe direction: the next call re-reads.
	c.mu.Lock()
	c.value, c.id, c.size = parsed, filesafe.Identify(info), info.Size()
	c.mu.Unlock()
	return parsed
}

// defaultModelFields is chat.defaultModel in the workspace file, then the global one: kiro-cli's precedence.
type defaultModelFields struct {
	workspace, global *cachedField[string]
}

func newDefaultModelFields(workDir string) defaultModelFields {
	ws := ""
	if workDir != "" {
		ws = filepath.Join(workDir, filepath.FromSlash(workspaceKiroSettingsFile))
	}
	return defaultModelFields{
		workspace: newCachedField(ws, kiroDefaultModelKey, ""),
		global:    newCachedField(kiroSettingsPath(), kiroDefaultModelKey, ""),
	}
}

// resolve is the model a new chat opens on, "" for KAS's own default, and whether the workspace file decided it. A
// value that is not a model id is skipped, as kiro-cli skips it; auto, in any case, is KAS's own default.
func (f defaultModelFields) resolve() (model string, workspacePinned bool) {
	for i, field := range []*cachedField[string]{f.workspace, f.global} {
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

// defaultModel is kiro-cli's chat.defaultModel, workspace over global, that a new chat opens on; "" is KAS's own
// default.
func (st *Settings) defaultModel() string {
	model, _ := st.lifecycle.kiroDefaultModel.resolve()
	return model
}

// DefaultModelPin is the workspace's own chat.defaultModel and the file holding it, relative to the workspace; file
// is "" when the workspace pins none, so the global key decides.
func (rt *Runtime) DefaultModelPin() (model, file string) {
	model, pinned := rt.lifecycle.kiroDefaultModel.resolve()
	if !pinned {
		return "", ""
	}
	return model, workspaceKiroSettingsFile
}
