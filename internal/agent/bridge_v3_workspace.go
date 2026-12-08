package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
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
// are not read. Each method answers a success, since KAS treats an error as the field unavailable; only a
// panic answers the generic internal error.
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
// directory, a .kiro/settings mcp.json family file, the workspace itself, not valid UTF-8 (JSON would rewrite
// it to a sibling's spelling), or a spec path KAS would misresolve. Boot refuses a workspace holding marotte's
// config directory, so confinement excludes that one.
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

// inStateDir reports whether p lies in kiro-cli's state directory (KIRO_HOME), taken as written and as
// resolved. HOME may lie inside KIRO_WORK_DIR, so confinement alone does not exclude it. A state directory
// holding the workspace drops nothing, and when it is the workspace's own .kiro its specs folder stays named:
// that is the spec tree KAS reads.
func (in *inbound) inStateDir(p string) bool {
	home := workspace.KiroHome()
	if !filepath.IsAbs(home) {
		return false
	}
	work := pathSpellings(in.lifetime.workDir)
	for _, dir := range pathSpellings(home) {
		if slices.ContainsFunc(work, pathinside.Root(dir).Contains) {
			continue
		}
		if slices.ContainsFunc(work, func(w string) bool { return filepath.Join(w, ".kiro") == dir }) &&
			pathinside.Root(filepath.Join(dir, "specs")).Contains(p) {
			continue
		}
		if pathinside.Root(dir).Contains(p) {
			return true
		}
	}
	return false
}

// pathSpellings is the clean absolute dir and, when it resolves elsewhere, its symlink-resolved form.
func pathSpellings(dir string) []string {
	clean := filepath.Clean(dir)
	out := []string{clean}
	if resolved, err := filepath.EvalSymlinks(clean); err == nil && resolved != clean {
		out = append(out, resolved)
	}
	return out
}

// mcpSettingsFamily reports whether rel's first component under any .kiro/settings segment is that folder's
// mcp.json, a dotted extension of it (an aside copy, file or directory) or a filesafe write temp, which can hold
// the same bytes; filebrowse's familyMember draws the same line. A child of a directory named exactly mcp.json
// is not one.
func mcpSettingsFamily(rel string) bool {
	parts := strings.Split(rel, "/")
	for i := 0; i+2 < len(parts); i++ {
		if parts[i] != ".kiro" || parts[i+1] != "settings" {
			continue
		}
		first, last := parts[i+2], i+3 == len(parts)
		if (last && (first == "mcp.json" || filesafe.IsPackageTemp(first))) || strings.HasPrefix(first, "mcp.json.") {
			return true
		}
	}
	return false
}
