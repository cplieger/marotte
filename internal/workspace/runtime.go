package workspace

import (
	"os"
	"path/filepath"
	"regexp"

	"github.com/cplieger/go/kirocli"
	"github.com/cplieger/marotte/internal/kasnode"
)

// KASLookup is the environment kiro-cli resolves its unpacked KAS runtime (node and the agent
// server) from.
type KASLookup struct {
	NodeOverride string      // KIRO_KAS_NODE_PATH
	Env          kirocli.Env // picks the runtime root
}

// KASLookupFromEnv reads the lookup from the process environment.
func KASLookupFromEnv() KASLookup {
	return KASLookup{NodeOverride: os.Getenv("KIRO_KAS_NODE_PATH"), Env: kirocli.EnvFromOS()}
}

// KASRuntime is one kiro-cli version's unpacked KAS runtime. A path is "" when it does not exist.
type KASRuntime struct {
	Node string
	//deadset:ignore DS1301 -- read by the kascap census tests, which must resolve the bundle as kiro-cli does
	Server string
}

// KiroCLI is one kiro-cli: its absolute binary path and the version it runs.
type KiroCLI struct {
	Binary  string
	Version string
}

// runtimeEntryRe is a runtime entry's name, <version>-<16 hex>.
var runtimeEntryRe = regexp.MustCompile(`^(.+)-[0-9a-f]{16}$`)

// Find returns where cli runs KAS from: KIRO_KAS_NODE_PATH as given for the node, and cli.Version's first complete
// entry, by name, under the runtime root kiro-cli picks for cli.Binary (kirocli.Env.RuntimeRoot). An empty
// cli.Version accepts only a sole entry. Call it per use: kiro-cli unpacks the entry
// at its first start, and each start deletes every other version's entry that no running kiro-cli holds.
func (l KASLookup) Find(cli KiroCLI) KASRuntime {
	var rt KASRuntime
	if root, err := l.Env.RuntimeRoot(cli.Binary); err == nil {
		if rts := runtimeEntries(root, cli.Version); len(rts) > 0 && (cli.Version != "" || len(rts) == 1) {
			rt = rts[0]
		}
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
			Server: existing(filepath.Join(dir, kasnode.ServerRel)),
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
