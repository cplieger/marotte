package filewatch

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
)

// recorder collects a watch's reports in order.
type recorder struct {
	changed chan string
	live    chan bool
}

func newRecorder() *recorder {
	return &recorder{changed: make(chan string, 64), live: make(chan bool, 64)}
}

func (r *recorder) start(t *testing.T, targets ...Target) *Watch {
	t.Helper()
	w, err := Start(targets, func(file string) { r.changed <- file }, func(ok bool) { r.live <- ok })
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(w.Close)
	return w
}

// next is the next report of a changed file, failing after 5 s.
func (r *recorder) next(t *testing.T) string {
	t.Helper()
	select {
	case f := <-r.changed:
		return f
	case <-time.After(5 * time.Second):
		t.Fatal("no change reported within 5 s")
		return ""
	}
}

// nextLive is the next liveness report, failing after 5 s.
func (r *recorder) nextLive(t *testing.T) bool {
	t.Helper()
	select {
	case ok := <-r.live:
		return ok
	case <-time.After(5 * time.Second):
		t.Fatal("no liveness reported within 5 s")
		return false
	}
}

// until drains reports up to and including the first for file, and returns those before it.
func (r *recorder) until(t *testing.T, file string) []string {
	t.Helper()
	var before []string
	for {
		got := r.next(t)
		if got == file {
			return before
		}
		before = append(before, got)
	}
}

func mkdirAll(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func rename(t *testing.T, from, to string) {
	t.Helper()
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
}

func remove(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

func saveAtomically(t *testing.T, path, content string) {
	t.Helper()
	tmp := path + ".save-tmp"
	write(t, tmp, content)
	rename(t, tmp, path)
}

// pair is two targets under one temporary tree, each with its directory made, so one can be
// the sentinel that orders the other's reports: a watch reports in the order it sees events.
func pair(t *testing.T) (a, b Target) {
	t.Helper()
	root := t.TempDir()
	a = Target{File: filepath.Join(root, "a", "settings", "cli.json"), Root: filepath.Join(root, "a")}
	b = Target{File: filepath.Join(root, "b", "settings", "cli.json"), Root: filepath.Join(root, "b")}
	mkdirAll(t, filepath.Dir(a.File))
	mkdirAll(t, filepath.Dir(b.File))
	return a, b
}

func TestWatch_StartsLive(t *testing.T) {
	a, b := pair(t)
	r := newRecorder()
	r.start(t, a, b)

	if !r.nextLive(t) {
		t.Error("a watch whose every directory was added reported blind")
	}
}

func TestWatch_ReportsEveryKindOfChangeToTheFile(t *testing.T) {
	a, b := pair(t)
	r := newRecorder()
	r.start(t, a, b)
	steps := []struct {
		do   func()
		name string
	}{
		{name: "create", do: func() { write(t, a.File, "{}") }},
		{name: "write", do: func() { write(t, a.File, `{"x":1}`) }},
		{name: "atomic save", do: func() { saveAtomically(t, a.File, `{"x":2}`) }},
		{name: "second atomic save", do: func() { saveAtomically(t, a.File, `{"x":3}`) }},
		{name: "rename away", do: func() { rename(t, a.File, a.File+".bak") }},
		{name: "create again", do: func() { write(t, a.File, "{}") }},
		{name: "remove", do: func() { remove(t, a.File) }},
	}
	for _, step := range steps {
		step.do()
		write(t, b.File, step.name)
		if before := r.until(t, b.File); !slices.Contains(before, a.File) {
			t.Errorf("%s: reported %v before the sentinel, want %q among them", step.name, before, a.File)
		}
	}
}

func TestWatch_IgnoresAChmodAndOtherFiles(t *testing.T) {
	a, b := pair(t)
	write(t, a.File, "{}")
	r := newRecorder()
	r.start(t, a, b)

	if err := os.Chmod(a.File, 0o600); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(filepath.Dir(a.File), "mcp.json"), "{}")
	saveAtomically(t, filepath.Join(filepath.Dir(a.File), "other.json"), "{}")
	write(t, b.File, "{}")

	if before := r.until(t, b.File); len(before) != 0 {
		t.Errorf("reported %v before the sentinel, want nothing for a chmod or another file", before)
	}
}

// A directory on the file's path made after Start is watched, and making it reports a change,
// since the file may be written before its directory's watch is added.
func TestWatch_AFileDirectoryMadeLaterIsWatched(t *testing.T) {
	_, b := pair(t)
	root := t.TempDir()
	tg := Target{File: filepath.Join(root, ".kiro", "settings", "cli.json"), Root: root}
	r := newRecorder()
	r.start(t, tg, b)

	mkdirAll(t, filepath.Dir(tg.File))
	write(t, b.File, "made")
	madeReported := slices.Contains(r.until(t, b.File), tg.File)
	saveAtomically(t, tg.File, "{}")
	write(t, b.File, "saved")

	if !madeReported {
		t.Error("making the file's directory reported no change")
	}
	if before := r.until(t, b.File); !slices.Contains(before, tg.File) {
		t.Errorf("a save in the new directory reported %v, want %q among them", before, tg.File)
	}
}

// A missing root is watched through its nearest existing parent.
func TestWatch_AMissingRootIsWatchedFromItsNearestParent(t *testing.T) {
	_, b := pair(t)
	home := t.TempDir()
	tg := Target{File: filepath.Join(home, ".kiro", "settings", "cli.json"), Root: filepath.Join(home, ".kiro")}
	r := newRecorder()
	r.start(t, tg, b)

	mkdirAll(t, filepath.Dir(tg.File))
	write(t, b.File, "made")
	r.until(t, b.File)
	write(t, tg.File, "{}")
	write(t, b.File, "written")

	if before := r.until(t, b.File); !slices.Contains(before, tg.File) {
		t.Errorf("a write under the root made later reported %v, want %q among them", before, tg.File)
	}
}

// A renamed ancestor re-anchors the watch on the path: the moved directory's file is no longer
// watched, and the one made in its place is.
func TestWatch_ARenamedAncestorReanchorsOnThePath(t *testing.T) {
	a, b := pair(t)
	write(t, a.File, "{}")
	r := newRecorder()
	r.start(t, a, b)
	kiro := filepath.Dir(filepath.Dir(a.File))
	moved := kiro + "-old"

	rename(t, kiro, moved)
	write(t, b.File, "renamed")
	renameReported := slices.Contains(r.until(t, b.File), a.File)
	write(t, filepath.Join(moved, "settings", "cli.json"), `{"x":1}`)
	write(t, b.File, "moved write")
	movedReports := r.until(t, b.File)
	mkdirAll(t, filepath.Dir(a.File))
	write(t, b.File, "remade")
	r.until(t, b.File)
	write(t, a.File, "{}")
	write(t, b.File, "new write")

	if !renameReported {
		t.Error("renaming an ancestor reported no change")
	}
	if len(movedReports) != 0 {
		t.Errorf("a write in the moved directory reported %v, want nothing", movedReports)
	}
	if before := r.until(t, b.File); !slices.Contains(before, a.File) {
		t.Errorf("a write in the remade directory reported %v, want %q among them", before, a.File)
	}
}

func TestWatch_AFailedAddReportsBlindUntilAnAddSucceeds(t *testing.T) {
	root := t.TempDir()
	tg := Target{File: filepath.Join(root, ".kiro", "settings", "cli.json"), Root: root}
	settings := filepath.Dir(tg.File)
	var mu sync.Mutex
	refuse := true
	saved := addWatch
	addWatch = func(w *fsnotify.Watcher, dir string) error {
		mu.Lock()
		defer mu.Unlock()
		if refuse && dir == settings {
			return syscall.ENOSPC
		}
		return saved(w, dir)
	}
	t.Cleanup(func() { addWatch = saved })
	r := newRecorder()
	r.start(t, tg)
	startedLive := r.nextLive(t)

	mkdirAll(t, settings)
	blind := !r.nextLive(t)
	mu.Lock()
	refuse = false
	mu.Unlock()
	rename(t, settings, settings+"-tmp")
	rename(t, settings+"-tmp", settings)

	if !startedLive {
		t.Error("a watch with nothing refused yet started blind")
	}
	if !blind {
		t.Error("a refused add of the settings directory did not report the watch blind")
	}
	if !r.nextLive(t) {
		t.Error("the watch stayed blind after the settings directory was added")
	}
}

func TestWatch_CloseEndsTheReports(t *testing.T) {
	a, _ := pair(t)
	r := newRecorder()
	w := r.start(t, a)

	w.Close()
	w.Close()
	write(t, a.File, "{}")

	select {
	case got := <-r.changed:
		t.Errorf("a closed watch reported %q", got)
	case <-time.After(100 * time.Millisecond):
	}
}

// Event names are absolute, so a relative target could never match one.
func TestStart_RefusesARelativePath(t *testing.T) {
	for name, tg := range map[string]Target{
		"file": {File: "cli.json", Root: "/"},
		"root": {File: "/tmp/cli.json", Root: "tmp"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Start([]Target{tg}, func(string) {}, func(bool) {}); !errors.Is(err, errRelative) {
				t.Errorf("Start(%+v) = %v, want errRelative", tg, err)
			}
		})
	}
}
