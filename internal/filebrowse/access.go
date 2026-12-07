package filebrowse

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/cplieger/go/filesafe"
)

// The deny list is the second layer under paths.go's mount allow-list: these
// entries live inside the granted config mount, and an os.Root cannot refuse a
// sub-path. Its prefix tests are not pathinside calls, because Blocks excludes a
// listed directory itself and protectedDir asks in both directions.

// defaultConfigDir is the config root a zero Sensitive is built over.
const defaultConfigDir = "/config"

// sensitivePath describes a single blocked path entry with explicit
// match semantics: IsDir=true means "directory prefix" (blocks all
// contents), IsDir=false means "exact file match". Family also matches
// the file's copies (familyMember): a name extending it with a dot, where
// its store renames an unparseable copy aside, and a write temp beside it.
type sensitivePath struct {
	Path   string
	IsDir  bool
	Family bool
}

// sensitiveEntries are the blocked paths relative to the config root: agent
// config, generated docs, state files and the credential stores. kiro/ is the
// legacy KIRO_HOME the entrypoint migrates; it stays blocked for stragglers.
var sensitiveEntries = []sensitivePath{
	{Path: "kiro", IsDir: true},
	// Container HOME: AWS SSO token + OAuth secret, git SSH keys, the CLIs'
	// stored logins, ~/.gitconfig, kiro-cli's ~/.kiro state and its ~/.local
	// install tree.
	{Path: "home", IsDir: true},
	{Path: "chats", IsDir: true},
	{Path: "push-subs.json"},
	{Path: "vapid-keys.json"},
	// MCP server config — env / header / OAuth secrets stored cleartext.
	{Path: "mcp.json", Family: true},
	// The OAuth credentials KAS asks marotte to hold for it.
	{Path: "mcp-secrets.json", Family: true},
	// The forge credential store and the connection records beside it (a
	// client private key and a proxy URL with credentials can live there).
	{Path: "forge-store", IsDir: true},
	{Path: "forge-connections.json", Family: true},
	// The agent engine's sign-in: refresh and access tokens and the client secret.
	{Path: "signin.json", Family: true},
}

// Sensitive is the deny list rooted at one config directory. The file
// browser and the `.kiro` docs scanner share one value, so the two cannot
// disagree about what is off limits. The zero value is the list rooted at
// defaultConfigDir.
type Sensitive struct {
	list    []sensitivePath
	objects []dirID
}

// NewSensitive builds the deny list under configDir. When configDir is a
// symlink the list carries both its spelling and its resolved target, since
// the docs scanner compares resolved paths only. An empty configDir is
// defaultConfigDir.
func NewSensitive(configDir string) Sensitive {
	if configDir == "" {
		configDir = defaultConfigDir
	}
	root, err := filepath.Abs(configDir)
	if err != nil {
		root = filepath.Clean(configDir)
	}
	list := rootedAt(root)
	if resolved, rErr := filepath.EvalSymlinks(root); rErr == nil && resolved != root {
		list = append(list, rootedAt(resolved)...)
	}
	return Sensitive{list: list}
}

func rootedAt(root string) []sensitivePath {
	out := make([]sensitivePath, 0, len(sensitiveEntries))
	for _, e := range sensitiveEntries {
		p := filepath.Join(root, e.Path)
		if e.IsDir {
			p += "/"
		}
		out = append(out, sensitivePath{Path: p, IsDir: e.IsDir, Family: e.Family})
	}
	return out
}

// WithProtectedDirs returns s with each dir blocked as a directory under its clean and its
// symlink-resolved spelling, and by the object it names now, so the directory stays blocked after a
// move. s is unchanged.
func (s Sensitive) WithProtectedDirs(dirs ...string) Sensitive {
	list := slices.Clone(s.entries())
	objects := slices.Clone(s.objects)
	for _, d := range dirs {
		clean := filepath.Clean(d)
		list = append(list, sensitivePath{Path: clean + "/", IsDir: true})
		if resolved, err := filepath.EvalSymlinks(clean); err == nil && resolved != clean {
			list = append(list, sensitivePath{Path: resolved + "/", IsDir: true})
		}
		objects = withObject(objects, clean)
	}
	return Sensitive{list: list, objects: objects}
}

// WithProtectedFiles returns s with each file blocked by exact match under its clean and its
// symlink-resolved spelling. s is unchanged.
func (s Sensitive) WithProtectedFiles(files ...string) Sensitive {
	list := slices.Clone(s.entries())
	for _, f := range files {
		clean := filepath.Clean(f)
		list = append(list, sensitivePath{Path: clean})
		if resolved, err := filepath.EvalSymlinks(clean); err == nil && resolved != clean {
			list = append(list, sensitivePath{Path: resolved})
		}
	}
	return Sensitive{list: list, objects: slices.Clone(s.objects)}
}

func (s Sensitive) entries() []sensitivePath {
	if s.list == nil {
		return rootedAt(defaultConfigDir)
	}
	return s.list
}

// Blocks reports whether the resolved absolute path is user-blocked.
// Directory entries match their contents but not the directory itself;
// protectedDir answers for an operation that would affect the container.
// The caller passes an already-resolved absolute path (symlinks followed).
func (s Sensitive) Blocks(resolved string) bool {
	for _, sp := range s.entries() {
		if sp.IsDir {
			if strings.HasPrefix(resolved, sp.Path) {
				return true
			}
		} else if resolved == sp.Path || (sp.Family && familyMember(sp.Path, resolved)) {
			return true
		}
	}
	return false
}

// familyMember reports whether resolved is a copy of the denied file at path: a dotted extension of its name (the
// ".corrupt.*" copy a store moves aside), or a filesafe write temp in its folder, which a crash between the write and
// the rename leaves holding the same bytes. The temp's name does not say which file it was writing, so every one
// beside a denied file is denied.
func familyMember(path, resolved string) bool {
	if strings.HasPrefix(resolved, path+".") {
		return true
	}
	return filepath.Dir(resolved) == filepath.Dir(path) && filesafe.IsPackageTemp(filepath.Base(resolved))
}

// ExposedBy reports whether a grant over the whole tree rooted at dir would reach a blocked path:
// dir is blocked itself, lies inside a listed directory, or encloses a listed entry. A false answer
// covers every path beneath dir. The caller passes a clean absolute path; it checks each spelling
// (lexical and symlink-resolved) it can reach dir by.
func (s Sensitive) ExposedBy(dir string) bool {
	return s.Blocks(dir) || s.protectedDir(dir)
}

// protectedDir reports whether deleting `resolved` would wipe a directory listed in, or enclosing a
// path listed in, the deny list: the container check Blocks omits (Blocks passes `<root>/chats`
// itself). Callers pass a canonicalised path.
func (s Sensitive) protectedDir(resolved string) bool {
	res := strings.TrimRight(resolved, "/") + "/"
	for _, sp := range s.entries() {
		if sp.IsDir {
			if strings.HasPrefix(sp.Path, res) || strings.HasPrefix(res, sp.Path) {
				return true
			}
			continue
		}
		// Sensitive file entry: block any directory that encloses it.
		if strings.HasPrefix(sp.Path, res) {
			return true
		}
	}
	return false
}
