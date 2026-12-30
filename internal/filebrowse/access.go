package filebrowse

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/cplieger/go/core/filesafe"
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
	// The database of the chats and of what was set up, its backups, the key that seals the secrets in it, and the socket
	// git's helper asks at.
	{Path: "sqlite-live", IsDir: true},
	{Path: "backups", IsDir: true},
	{Path: "keys", IsDir: true},
	{Path: "admin", IsDir: true},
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
// disagree about what is off limits. A consumer checks a request against Now.
// The zero value is the list rooted at defaultConfigDir.
type Sensitive struct {
	list    []sensitivePath
	objects []dirID
	// protected holds the clean paths WithProtectedDirs and WithProtectedFiles were given, which Now resolves again.
	protected []sensitivePath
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
	return s.withProtected(dirs, true)
}

// WithProtectedFiles returns s with each file blocked by exact match under its clean and its
// symlink-resolved spelling. s is unchanged.
func (s Sensitive) WithProtectedFiles(files ...string) Sensitive {
	return s.withProtected(files, false)
}

func (s Sensitive) withProtected(paths []string, isDir bool) Sensitive {
	added := make([]sensitivePath, 0, len(paths))
	list := slices.Clone(s.entries())
	for _, p := range paths {
		sp := sensitivePath{Path: filepath.Clean(p), IsDir: isDir}
		added = append(added, sp)
		list = append(list, sp.at(sp.Path))
	}
	list, objects := resolveProtected(list, slices.Clone(s.objects), added)
	return Sensitive{list: list, objects: objects, protected: append(slices.Clone(s.protected), added...)}
}

// Now returns s with each protected directory and file also blocked where its path resolves at this
// moment, and each protected directory by the object it names now: a link retargeted, or a directory
// created, since s was built is blocked at its current target. A consumer calls it once per request.
func (s Sensitive) Now() Sensitive {
	if len(s.protected) == 0 {
		return s
	}
	list, objects := resolveProtected(slices.Clone(s.entries()), slices.Clone(s.objects), s.protected)
	return Sensitive{list: list, objects: objects}
}

// resolveProtected appends each path's resolved spelling, when it differs from the clean one, and each
// existing directory's object. A missing path resolves through its nearest existing ancestor, as a
// request's path does.
func resolveProtected(list []sensitivePath, objects []dirID, paths []sensitivePath) ([]sensitivePath, []dirID) {
	for _, p := range paths {
		if resolved, err := resolveRealPath(p.Path); err == nil && resolved != p.Path {
			list = append(list, p.at(resolved))
		}
		if p.IsDir {
			objects = withObject(objects, p.Path)
		}
	}
	return list, objects
}

// at is p's deny entry for the clean path spelling: a directory matches as a prefix.
func (p sensitivePath) at(spelling string) sensitivePath {
	if p.IsDir {
		spelling += "/"
	}
	return sensitivePath{Path: spelling, IsDir: p.IsDir}
}

// defaultEntries is the zero Sensitive's list, which nobody writes to.
var defaultEntries = rootedAt(defaultConfigDir)

func (s Sensitive) entries() []sensitivePath {
	if s.list == nil {
		return defaultEntries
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
