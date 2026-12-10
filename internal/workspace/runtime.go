package workspace

import (
	"os"
	"path/filepath"
	"regexp"
)

// KASLookup is the environment kiro-cli resolves its unpacked KAS runtime (node and the agent
// server) from.
type KASLookup struct {
	NodeOverride string // KIRO_KAS_NODE_PATH
	RuntimeDir   string // KIRO_RUNTIME_DIR
	DataHome     string // XDG_DATA_HOME
	Home         string // HOME
}

// KASLookupFromEnv reads the lookup from the process environment.
func KASLookupFromEnv() KASLookup {
	return KASLookup{
		NodeOverride: os.Getenv("KIRO_KAS_NODE_PATH"),
		RuntimeDir:   os.Getenv("KIRO_RUNTIME_DIR"),
		DataHome:     os.Getenv("XDG_DATA_HOME"),
		Home:         os.Getenv("HOME"),
	}
}

// KASRuntime is one kiro-cli version's unpacked KAS runtime. A path is "" when it does not exist.
type KASRuntime struct {
	Node string
	//deadset:ignore DS1301 -- read by the kascap census tests, which must resolve the bundle as kiro-cli does
	Server string
}

// kasServerRel is the agent server's path inside a runtime's kas/ tree.
var kasServerRel = filepath.Join("node_modules", "@kiro", "agent", "dist", "server", "acp-server.js")

// runtimeEntryRe is a runtime entry's name, <version>-<16 hex>.
var runtimeEntryRe = regexp.MustCompile(`^(.+)-[0-9a-f]{16}$`)

// Roots are the folders kiro-cli can unpack its runtime into, in the order it tries them
// (crates/chat-cli/src/embedded_tui/runtime_dir.rs): KIRO_RUNTIME_DIR when absolute, then the
// data dir's runtime/ ($XDG_DATA_HOME, else $HOME/.local/share, then kiro-cli/runtime). kiro-cli
// uses the data dir only when it cannot write KIRO_RUNTIME_DIR; Entries reads the first root that
// holds an entry. None when neither resolves.
func (l KASLookup) Roots() []string {
	var roots []string
	if filepath.IsAbs(l.RuntimeDir) {
		roots = append(roots, l.RuntimeDir)
	}
	data := l.DataHome
	if data == "" && l.Home != "" {
		data = filepath.Join(l.Home, ".local", "share")
	}
	if data != "" {
		roots = append(roots, filepath.Join(data, "kiro-cli", "runtime"))
	}
	return roots
}

// Entries are the complete <version>-<16 hex> entries of version ("" for any version), by name,
// under the first root that holds one, whether or not kiro-cli could write an earlier root. Each kiro-cli start deletes every other version's entry
// that no running kiro-cli holds, so a stopped version's entry can vanish between calls.
func (l KASLookup) Entries(version string) []KASRuntime {
	for _, root := range l.Roots() {
		if rts := runtimeEntries(root, version); len(rts) > 0 {
			return rts
		}
	}
	return nil
}

// Find returns where kiro-cli runs KAS from for version: KIRO_KAS_NODE_PATH as given for the
// node, and version's first entry (Entries). An empty version accepts only a sole entry. Call it
// per use: kiro-cli unpacks the entry at its first start.
func (l KASLookup) Find(version string) KASRuntime {
	var rt KASRuntime
	if rts := l.Entries(version); len(rts) > 0 && (version != "" || len(rts) == 1) {
		rt = rts[0]
	}
	if l.NodeOverride != "" {
		rt.Node = l.NodeOverride
	}
	return rt
}

// runtimeEntries are root's complete entries of version, by name.
func runtimeEntries(root, version string) []KASRuntime {
	ents, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var rts []KASRuntime
	for _, e := range ents {
		m := runtimeEntryRe.FindStringSubmatch(e.Name())
		dir := filepath.Join(root, e.Name())
		if !e.IsDir() || m == nil || (version != "" && m[1] != version) || !isFile(filepath.Join(dir, ".complete")) {
			continue
		}
		rts = append(rts, KASRuntime{
			Node:   existing(filepath.Join(dir, "node")),
			Server: existing(filepath.Join(dir, "kas", kasServerRel)),
		})
	}
	return rts
}

func isFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}

func existing(p string) string {
	if isFile(p) {
		return p
	}
	return ""
}
