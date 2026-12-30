package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/cplieger/go/core/filesafe"
	"github.com/cplieger/go/core/pathinside"
	"github.com/cplieger/go/core/textsafe"
	"github.com/cplieger/marotte/internal/filebrowse"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/spec"
	"github.com/cplieger/marotte/internal/workspace"
)

// kasSpecNameRe is KAS 3.9.0's extractSafeSpecFeatureName pattern (unanchored, either separator, first match).
// KAS looks the captured name up as <folder>/.kiro/specs/<name> for each workspace folder, so only a
// forward-slash match at offset 0 names the spec the path is in.
var kasSpecNameRe = regexp.MustCompile(`\.kiro[/\\]specs[/\\]([^/\\]+)[/\\]`)

// workspaceKiro is the workspace's own .kiro, the one spec root KAS reads.
const workspaceKiro = ".kiro"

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
	in.lifetime.inflight.spawn(func() {
		ctx, cancel := in.lifetime.derivedContext()
		defer cancel()
		defer func() {
			if r := recover(); r != nil {
				// The type only: a panic value can carry a path, and no log line names one.
				slog.Error("workspace pull handler panic",
					"chat_id", chatID, "method", msg.Method, "panic_type", fmt.Sprintf("%T", r))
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

// openFilePaths is the editor tabs' files and each spec tab's documents, in the tab store's order (the sidebar
// draws pinned and bot tabs in sections of their own; KAS reads no order), each named once and only when
// workspaceTabPath admits it against one deny-list snapshot. Never nil, so an empty answer encodes as [].
func (in *inbound) openFilePaths(ctx context.Context) []string {
	paths := []string{}
	if in.openTabs == nil || in.lifetime.workRoot == nil {
		return paths
	}
	deny := in.lifetime.sensitive.Now()
	seen := map[string]struct{}{}
	tabs := in.openTabs()
	for i := range tabs {
		if ctx.Err() != nil {
			break
		}
		for _, candidate := range in.tabCandidates(&tabs[i]) {
			rel, ok := in.workspaceTabPath(candidate, deny)
			if _, dup := seen[rel]; ok && !dup {
				seen[rel] = struct{}{}
				paths = append(paths, rel)
			}
		}
	}
	return paths
}

// tabCandidates is the clean absolute files a tab holds, before workspaceTabPath judges them. An editor ref
// reads as the editor reads it, rooted at / (filebrowse resolvePath), so a slashless ref a reload stored names
// the file the editor shows.
func (in *inbound) tabCandidates(tab *marotte.TabSubject) []string {
	switch tab.Kind {
	case marotte.TabKindEditor:
		return []string{filepath.Clean("/" + tab.Ref)}
	case marotte.TabKindSpec:
		return in.specDocuments(tab.Ref)
	default:
		return nil
	}
}

// specDocuments lists a root spec tab's .md entries as absolute paths, in the spec page's order. Only the
// workspace's own .kiro/specs/<name> is listed, since a nested repository's spec name is one KAS would
// misresolve (workspaceTabPath), and it is listed through the workspace root, so a .kiro or spec folder linked
// outside lists nothing. A linked entry is listed, and workspaceTabPath keeps it when it is an in-tree regular
// file, as the spec page does.
func (in *inbound) specDocuments(dir string) []string {
	workKiro := filepath.Join(in.lifetime.workDir, workspaceKiro)
	_, name, ok := spec.Address([]spec.Root{{Dir: workKiro, Rel: workspaceKiro}}, dir)
	if !ok {
		return nil
	}
	entries, err := fs.ReadDir(in.lifetime.workRoot.FS(), ".kiro/specs/"+name)
	if err != nil {
		slog.Debug("open files: spec directory unreadable", "error_type", fmt.Sprintf("%T", err))
		return nil
	}
	var docs []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
			docs = append(docs, e.Name())
		}
	}
	slices.SortFunc(docs, func(a, b string) int {
		return cmp.Or(cmp.Compare(spec.Rank(a), spec.Rank(b)), strings.Compare(a, b))
	})
	out := make([]string, len(docs))
	for i, d := range docs {
		out[i] = filepath.Join(workKiro, "specs", name, d)
	}
	return out
}

// workspaceTabPath is the workspace-relative, slash-separated name the clean absolute file p leaves the client
// under, or false when it must not be named. At the pull it must lie in the workspace by either spelling and by
// symlink resolution, open through the workspace root as a regular file (a failed lookup drops it), and pass
// sendableName and deny. It is also dropped inside kiro-cli's state directory and in the .kiro/settings mcp.json
// family, judged on the whole path, so a workspace rooted inside .kiro still drops it. Boot refuses a workspace
// holding marotte's config directory, so confinement excludes that one.
func (in *inbound) workspaceTabPath(p string, deny filebrowse.Sensitive) (string, bool) {
	work := pathSpellings(in.lifetime.workDir)
	rel, ok := workspaceRel(work, p)
	if !ok || !sendableName(rel) {
		return "", false
	}
	resolved, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", false
	}
	if _, ok := workspaceRel(work, resolved); !ok {
		return "", false
	}
	if info, err := in.lifetime.workRoot.Stat(filepath.FromSlash(rel)); err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	if deny.RefusesInRoot(in.lifetime.workRoot, in.lifetime.workDir, filepath.FromSlash(rel)) {
		return "", false
	}
	if in.inStateDir(p) || in.inStateDir(resolved) || mcpSettingsFamily(p) || mcpSettingsFamily(resolved) {
		return "", false
	}
	return rel, true
}

// sendableName reports whether rel may go on the wire: a file below the workspace, valid UTF-8 (JSON would
// rewrite it to a sibling's spelling), with no control, bidi or line-separator rune (a context provider writes
// one prompt line per name), and naming no spec but a root one KAS would resolve.
func sendableName(rel string) bool {
	if rel == "." || !utf8.ValidString(rel) || strings.ContainsFunc(rel, textsafe.IsUnsafeSingleLine) {
		return false
	}
	m := kasSpecNameRe.FindStringIndex(rel)
	return len(m) != 2 || (m[0] == 0 && !strings.Contains(rel[m[0]:m[1]], `\`))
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
		if slices.ContainsFunc(work, func(w string) bool { return filepath.Join(w, workspaceKiro) == dir }) &&
			pathinside.Root(filepath.Join(dir, "specs")).Contains(p) {
			continue
		}
		if pathinside.Root(dir).Contains(p) {
			return true
		}
	}
	return false
}

// workspaceRel is p's slash-separated name under the first spelling of the workspace holding it.
func workspaceRel(work []string, p string) (string, bool) {
	for _, w := range work {
		if !pathinside.Root(w).Contains(p) {
			continue
		}
		if rel, err := workspace.RelPath(w, p); err == nil {
			return rel, true
		}
	}
	return "", false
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

// mcpSettingsFamily reports whether the absolute path p's first component under any .kiro/settings segment is
// that folder's mcp.json, a dotted extension of it (an aside copy, file or directory) or a filesafe write temp,
// which can hold the same bytes; filebrowse's familyMember draws the same line. A child of a directory named
// exactly mcp.json is not one.
func mcpSettingsFamily(p string) bool {
	parts := strings.Split(filepath.ToSlash(p), "/")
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
