// Package filewatch reports changes to named files. Each file is watched through its directory
// and every directory between it and a root, so the file stays watched when it is saved by a
// rename over it, and when its directory, or any directory on the way down from the root, is
// made, removed or renamed after the watch started (fsnotify README, "Watching a file doesn't
// work well": watch the parent and filter by Event.Name).
package filewatch

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

// Target is one watched file.
type Target struct {
	// File is the watched file's absolute path.
	File string
	// Root is an absolute ancestor of File: directories from Root down to File's directory are
	// watched. While Root is missing, its nearest existing parent is watched instead.
	Root string
}

// Watch is a running watch; Close ends it.
type Watch struct {
	fs      *fsnotify.Watcher
	changed func(file string)
	live    func(bool)
	done    chan struct{}
	// watched is every directory with a watch, keyed by path, holding the directory it was
	// when added: a directory moved away keeps its watch under the old path, and only a stat
	// that no longer matches tells it apart from the one now at that path.
	watched  map[string]os.FileInfo
	targets  []Target
	once     sync.Once
	wasLive  bool
	reported bool
}

// settle is how long reports wait for the events of one save to stop: a write is a truncate
// and a write, a save by rename is a create and a rename, and each would otherwise report.
const settle = 25 * time.Millisecond

var errRelative = errors.New("filewatch: a target path is not absolute")

// addWatch is the add a test refuses to drive the blind path.
var addWatch = func(w *fsnotify.Watcher, dir string) error { return w.Add(dir) }

// Start watches targets until Close. changed receives a target's File after the file, or a
// directory on its path, may have changed; a burst of events reports once. live receives
// false while some directory on a target's path could not be watched, so a change there can
// go unreported, and true once every one is; its first call happens before Start returns.
// Both run on the watch's own goroutine, one call at a time.
func Start(targets []Target, changed func(file string), live func(bool)) (*Watch, error) {
	targets = slices.Clone(targets)
	for i, t := range targets {
		if !filepath.IsAbs(t.File) || !filepath.IsAbs(t.Root) {
			return nil, fmt.Errorf("%w: %+v", errRelative, t)
		}
		targets[i] = Target{File: filepath.Clean(t.File), Root: filepath.Clean(t.Root)}
	}
	fsw, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, fmt.Errorf("filewatch: %w", err)
	}
	w := &Watch{
		fs:      fsw,
		changed: changed,
		live:    live,
		done:    make(chan struct{}),
		watched: map[string]os.FileInfo{},
		targets: targets,
	}
	w.sync()
	go w.run()
	return w, nil
}

// Close ends the watch and waits for a report in flight; no report follows it. Idempotent.
func (w *Watch) Close() {
	w.once.Do(func() {
		_ = w.fs.Close()
		<-w.done
	})
}

func (w *Watch) run() {
	defer close(w.done)
	b := newBatch()
	defer b.timer.Stop()
	for {
		select {
		case ev, ok := <-w.fs.Events:
			if !ok {
				return
			}
			b.add(w.handle(ev)...)
		case _, ok := <-w.fs.Errors:
			if !ok {
				return
			}
			// An overflow, or a read the watcher could not finish, may have dropped events.
			w.sync()
			b.add(w.files()...)
		case <-b.flush:
			for _, f := range b.take() {
				w.changed(f)
			}
		}
	}
}

// batch holds the files a burst of events changed until settle passes with no new event.
type batch struct {
	timer   *time.Timer
	flush   <-chan time.Time
	pending []string
}

func newBatch() *batch {
	t := time.NewTimer(settle)
	t.Stop()
	return &batch{timer: t}
}

func (b *batch) add(files ...string) {
	if len(files) == 0 {
		return
	}
	for _, f := range files {
		if !slices.Contains(b.pending, f) {
			b.pending = append(b.pending, f)
		}
	}
	b.timer.Reset(settle)
	b.flush = b.timer.C
}

func (b *batch) take() []string {
	files := b.pending
	b.pending, b.flush = nil, nil
	return files
}

// handle answers the target files ev may have changed, re-syncing the watched directories
// when ev names a directory on a target's path.
func (w *Watch) handle(ev fsnotify.Event) []string {
	if ev.Op == fsnotify.Chmod {
		return nil
	}
	var files []string
	onPath := false
	for _, t := range w.targets {
		switch {
		case ev.Name == t.File:
			files = append(files, t.File)
		case isAncestorOrSelf(ev.Name, filepath.Dir(t.File)):
			files = append(files, t.File)
			onPath = true
		}
	}
	if onPath {
		w.sync()
	}
	return files
}

// sync watches every directory the targets' paths hold now and drops every other watch,
// then reports liveness when it moved.
func (w *Watch) sync() {
	w.dropMoved()
	want := map[string]bool{}
	live := true
	for _, t := range w.targets {
		if !w.addPath(t, want) {
			live = false
		}
	}
	for dir := range w.watched {
		if !want[dir] {
			_ = w.fs.Remove(dir)
			delete(w.watched, dir)
		}
	}
	if !w.reported || live != w.wasLive {
		w.reported, w.wasLive = true, live
		w.live(live)
	}
}

// dropMoved drops the watch of every directory no longer the one at its path.
func (w *Watch) dropMoved() {
	for dir, old := range w.watched {
		if fi, err := os.Stat(dir); err == nil && os.SameFile(old, fi) {
			continue
		}
		// A directory moved away by an ancestor's rename keeps its watch and reports its events
		// under this path; one deleted, or moved by name, lost it already (an error here).
		_ = w.fs.Remove(dir)
		delete(w.watched, dir)
	}
}

// addPath watches t's existing directories from the top down, recording each in want, and
// answers false when an add failed.
func (w *Watch) addPath(t Target, want map[string]bool) bool {
	for _, dir := range pathDirs(t) {
		want[dir] = true
		if _, ok := w.watched[dir]; ok {
			continue
		}
		fi, err := os.Stat(dir)
		if err != nil || !fi.IsDir() {
			return true
		}
		if err := addWatch(w.fs, dir); err != nil {
			return false
		}
		w.watched[dir] = fi
	}
	return true
}

func (w *Watch) files() []string {
	files := make([]string, len(w.targets))
	for i, t := range w.targets {
		files[i] = t.File
	}
	return files
}

// pathDirs is t's directories from the top down: Root's nearest existing ancestor when Root
// is missing, then Root, then each directory down to File's. The caller stops at the first
// that does not exist.
func pathDirs(t Target) []string {
	root := t.Root
	var dirs []string
	for d := filepath.Dir(t.File); ; d = filepath.Dir(d) {
		dirs = append(dirs, d)
		if d == root || d == filepath.Dir(d) {
			break
		}
	}
	for d := root; ; {
		if _, err := os.Stat(d); err == nil || d == filepath.Dir(d) {
			if d != root {
				dirs = append(dirs, d)
			}
			break
		}
		d = filepath.Dir(d)
	}
	slices.Reverse(dirs)
	return dirs
}

func isAncestorOrSelf(dir, path string) bool {
	return path == dir || strings.HasPrefix(path, dir+string(filepath.Separator))
}
