package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/cplieger/go/filesafe"
	"github.com/cplieger/go/pathinside"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/spec"
	"github.com/cplieger/marotte/internal/workspace"
)

// kasSpecNameRe is KAS 3.9.0's extractSafeSpecFeatureName pattern (unanchored, either separator, first match).
// KAS looks the captured name up as <folder>/.kiro/specs/<name> for each workspace folder, so only a
// forward-slash match at offset 0 names the spec the path is in.
var kasSpecNameRe = regexp.MustCompile(`\.kiro[/\\]specs[/\\]([^/\\]+)[/\\]`)

// handleKiroWorkspaceRequest answers KAS's editor-context pulls from the open tabs, workspace-wide; params
// are not read. Every arm answers a success, since KAS treats an error as the field unavailable.
func (in *inbound) handleKiroWorkspaceRequest(_ context.Context, chatID marotte.ChatID, origin acpResponder, msg *marotte.RPCResponse) bool {
	var result func(context.Context) map[string]any
	switch msg.Method {
	case methodKiroWorkspaceActiveFile:
		result = activeFileResult
	case methodKiroWorkspaceOpenFiles:
		result = in.openFilesResult
	default:
		return false
	}
	in.lifetime.inflight.Go(func() {
		ctx, cancel := in.lifetime.derivedContext()
		defer cancel()
		defer func() {
			if r := recover(); r != nil {
				slog.Error("workspace pull handler panic",
					"chat_id", chatID, "method", msg.Method, "panic", r)
				in.respondBridge(ctx, chatID, origin, msg, nil, errors.New("internal error"))
			}
		}()
		in.respondBridge(ctx, chatID, origin, msg, result(ctx), nil)
	})
	return true
}

// activeFileResult names no file: a window shows one tab at a time and a spec turn starts from its chat tab,
// so no editor tab has focus. KAS then reads the open files.
func activeFileResult(context.Context) map[string]any { return map[string]any{} }

func (in *inbound) openFilesResult(ctx context.Context) map[string]any {
	return map[string]any{"paths": in.openFilePaths(ctx)}
}

// openFilePaths is the editor tabs' files and each spec tab's documents, in tab-strip order, each named
// once and only when workspaceTabPath admits it. Never nil, so an empty answer encodes as [].
func (in *inbound) openFilePaths(ctx context.Context) []string {
	paths := []string{}
	if in.openTabs == nil {
		return paths
	}
	seen := map[string]struct{}{}
	roots := sync.OnceValue(func() []spec.Root {
		roots, err := spec.Roots(in.lifetime.workDir)
		if err != nil {
			// A tree Roots could not inspect just contributes no spec.
			slog.Debug("open files: some spec trees unread", "error_type", fmt.Sprintf("%T", err))
		}
		return roots
	})
	tabs := in.openTabs()
	for i := range tabs {
		if ctx.Err() != nil {
			break
		}
		for _, candidate := range tabCandidates(&tabs[i], roots) {
			rel, ok := in.workspaceTabPath(candidate)
			if _, dup := seen[rel]; ok && !dup {
				seen[rel] = struct{}{}
				paths = append(paths, rel)
			}
		}
	}
	return paths
}

// tabCandidates is the absolute or workspace-relative files a tab holds, before workspaceTabPath judges them.
func tabCandidates(tab *marotte.TabSubject, roots func() []spec.Root) []string {
	switch tab.Kind {
	case marotte.TabKindEditor:
		return []string{tab.Ref}
	case marotte.TabKindSpec:
		return specDocuments(roots(), tab.Ref)
	default:
		return nil
	}
}

// specDocuments lists a spec tab's .md documents as absolute paths, in the spec page's order. The ref is the
// workspace-relative spec directory; a ref spec.Address does not resolve contributes nothing.
func specDocuments(roots []spec.Root, dir string) []string {
	root, name, ok := spec.Address(roots, dir)
	if !ok {
		return nil
	}
	r, err := os.OpenRoot(root.Dir)
	if err != nil {
		slog.Debug("open files: spec tree unreadable", "error_type", fmt.Sprintf("%T", err))
		return nil
	}
	defer func() { _ = r.Close() }()
	entries, err := fs.ReadDir(r.FS(), "specs/"+name)
	if err != nil {
		slog.Debug("open files: spec directory unreadable", "error_type", fmt.Sprintf("%T", err))
		return nil
	}
	var docs []string
	for _, e := range entries {
		// An lstat type: a symlinked entry is skipped.
		if e.Type().IsRegular() && strings.HasSuffix(e.Name(), ".md") {
			docs = append(docs, e.Name())
		}
	}
	slices.SortFunc(docs, func(a, b string) int {
		return cmp.Or(cmp.Compare(spec.Rank(a), spec.Rank(b)), strings.Compare(a, b))
	})
	out := make([]string, len(docs))
	for i, d := range docs {
		out[i] = filepath.Join(root.Dir, "specs", name, d)
	}
	return out
}

// workspaceTabPath is the workspace-relative, slash-separated name a tab's file leaves the client under, or
// false when it must not be named: outside the workspace by spelling or symlink, inside kiro-cli's state
// directory or marotte's config directory, a .kiro/settings mcp.json family file, the workspace itself, not
// valid UTF-8 (JSON would rewrite it to a sibling's spelling), or a spec path KAS would misresolve.
func (in *inbound) workspaceTabPath(p string) (string, bool) {
	workDir := in.lifetime.workDir
	resolved, err := in.lifetime.resolveInsideWorkDir(p)
	if err != nil {
		return "", false
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(workDir, p)
	}
	clean := filepath.Clean(p)
	if in.inStateDir(clean) || in.inStateDir(resolved) {
		return "", false
	}
	rel, err := workspace.RelPath(workDir, clean)
	if err != nil || rel == "." || !utf8.ValidString(rel) {
		return "", false
	}
	resolvedRel, err := workspace.RelPath(workDir, resolved)
	if err != nil || mcpSettingsFamily(rel) || mcpSettingsFamily(resolvedRel) {
		return "", false
	}
	if m := kasSpecNameRe.FindStringIndex(rel); len(m) == 2 && (m[0] != 0 || strings.Contains(rel[m[0]:m[1]], `\`)) {
		return "", false
	}
	return rel, true
}

// inStateDir reports whether p lies in kiro-cli's state directory or marotte's config directory, each taken
// as written and as resolved. KIRO_WORK_DIR has no disjointness check against either, so confinement to the
// workspace alone does not exclude them.
func (in *inbound) inStateDir(p string) bool {
	for _, dir := range []string{workspace.KiroHome(), in.lifetime.configDir} {
		if !filepath.IsAbs(dir) {
			continue
		}
		clean := filepath.Clean(dir)
		if pathinside.Root(clean).Contains(p) {
			return true
		}
		if resolved, err := filepath.EvalSymlinks(clean); err == nil && pathinside.Root(resolved).Contains(p) {
			return true
		}
	}
	return false
}

// mcpSettingsFamily reports whether rel is a .kiro/settings mcp.json, a dotted extension of it (an aside copy)
// or a filesafe write temp beside it, which can hold the same bytes.
func mcpSettingsFamily(rel string) bool {
	dir, base := path.Split(rel)
	dir = strings.TrimSuffix(dir, "/")
	if dir != ".kiro/settings" && !strings.HasSuffix(dir, "/.kiro/settings") {
		return false
	}
	return base == "mcp.json" || strings.HasPrefix(base, "mcp.json.") || filesafe.IsPackageTemp(base)
}
