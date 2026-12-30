package composition

import (
	"context"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cplieger/go/core/pathinside"
	"github.com/cplieger/marotte/internal/filebrowse"
	"github.com/cplieger/marotte/internal/marotte"
)

type changeBroadcaster interface {
	Broadcast(ctx context.Context, evt marotte.ServerEvent)
}

type renameFollower interface {
	FollowRename(ctx context.Context, from, to string)
}

type slashRefresher interface {
	RefreshSlashCommands()
}

type standingRefresher interface {
	RefreshConfigStanding()
}

// fileChanges is the one reaction to a file the browser, the editor or the docs page changed: the tabs follow a
// rename, a shown browser re-lists, the docs page refetches, and the slash menu and the configuration standing are
// re-read. It runs before the change's answer, so the tab moves and both frames reach the client first; the re-reads
// are only started.
type fileChanges struct {
	hub      changeBroadcaster
	tabs     renameFollower
	slash    slashRefresher
	standing standingRefresher
	workDir  string
	kiroHome string
	home     string
}

func (fc *fileChanges) changed(ctx context.Context, ch filebrowse.Change) {
	if ch.From != "" {
		fc.tabs.FollowRename(ctx, ch.From, ch.To)
	}
	dirs := make([]string, 0, len(ch.Paths))
	for _, p := range ch.Paths {
		if d := filepath.Dir(p); !slices.Contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	fc.hub.Broadcast(ctx, marotte.NewEvent(marotte.EventFilesChanged, "", marotte.FilesChangedPayload{Dirs: dirs}))
	if slices.ContainsFunc(ch.Paths, fc.inDocsRoot) {
		fc.hub.Broadcast(ctx, marotte.NewEvent(marotte.EventKiroDocsChanged, "", marotte.KiroDocsChangedPayload{}))
	}
	if slices.ContainsFunc(ch.Paths, fc.touchesSlashMenu) {
		fc.slash.RefreshSlashCommands()
	}
	if slices.ContainsFunc(ch.Paths, fc.touchesLoadedSet) {
		fc.standing.RefreshConfigStanding()
	}
}

// kiroDirName is the agent's config folder name, in the workspace and in HOME.
const kiroDirName = ".kiro"

// inDocsRoot reports whether p lies in a .kiro the docs page lists (the workspace's or a non-dot first-level
// folder's, spec.Roots's shape) or the workspace's .agents/skills, or is a non-dot first-level entry, which may
// be a folder holding one. It judges
// by name so a deleted entry still counts; a first-level file over-matches, costing one docs refetch.
func (fc *fileChanges) inDocsRoot(p string) bool {
	rel, err := filepath.Rel(fc.workDir, p)
	if err != nil || pathinside.RelEscapes(rel) {
		return false
	}
	seg := strings.Split(filepath.ToSlash(rel), "/")
	if seg[0] == kiroDirName || seg[0] == ".agents" && (len(seg) == 1 || seg[1] == "skills") {
		return true
	}
	return !strings.HasPrefix(seg[0], ".") && (len(seg) == 1 || seg[1] == kiroDirName)
}

// touchesSlashMenu reports whether p is at, under or above a folder KAS reads slash commands from: the prompts and
// skills of the workspace's own .kiro and of the user's kiro home, and the workspace's and the user's .agents/skills.
func (fc *fileChanges) touchesSlashMenu(p string) bool {
	bases := []string{filepath.Join(fc.workDir, kiroDirName), fc.kiroHome}
	if touchesAny(p, filepath.Join(fc.workDir, ".agents"), "skills") || fc.home != "" && touchesAny(p, filepath.Join(fc.home, ".agents"), "skills") {
		return true
	}
	for _, base := range bases {
		if touchesAny(p, base, "prompts", "skills") {
			return true
		}
	}
	return false
}

// touchesLoadedSet reports whether p is at, under or above the workspace .kiro's skills or agents, the files the
// standing's loaded set judges.
func (fc *fileChanges) touchesLoadedSet(p string) bool {
	return touchesAny(p, filepath.Join(fc.workDir, kiroDirName), "skills", "agents")
}

// touchesAny reports whether p is at, under or above base/<kind> for any of kinds.
func touchesAny(p, base string, kinds ...string) bool {
	at := pathinside.Root(p)
	for _, kind := range kinds {
		dir := filepath.Join(base, kind)
		if pathinside.Root(dir).Contains(p) || at.Contains(dir) {
			return true
		}
	}
	return false
}
