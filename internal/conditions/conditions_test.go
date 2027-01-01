package conditions

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/health/v2/healthtest"
	"github.com/cplieger/go/sqlitestore"
)

func TestCodes(t *testing.T) {
	if err := Codes.Validate(); err != nil {
		t.Error(err)
	}
	healthtest.CheckDetail(t, Codes, Detail)
	page, err := os.ReadFile("../../static-src/conditions.ts")
	if err != nil {
		t.Fatal(err)
	}
	for _, code := range Codes.Names() {
		if s := string(page); !strings.Contains(s, "\n  "+code+": (") && !strings.Contains(s, "\n  \""+code+"\",") {
			t.Errorf("static-src/conditions.ts has no words for %s, and does not say who else has", code)
		}
	}
}

func TestWatch(t *testing.T) {
	var log bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(before) })
	gone := health.Condition{Code: sqlitestore.CondGone, ID: "chats", Level: health.LevelProblem, Since: time.Now().UTC().Truncate(time.Second), Unhealthy: true}
	full := health.Condition{Code: sqlitestore.CondDiskLow, ID: "chats", Level: health.LevelWarning, Since: gone.Since}
	var wrong []health.Condition
	var unasked []string
	var why error
	told := 0
	w := NewWatch(func(context.Context) { told++ }, func(context.Context) ([]health.Condition, []string, error) { return wrong, unasked, why })
	red := func() (names []string) {
		for _, c := range w.Checks() {
			if !c.Signal.Healthy() {
				names = append(names, c.Name)
			}
		}
		return names
	}
	look := func(name string, want, wantRed []string, wantTold int) {
		t.Helper()
		w.Again(t.Context())
		all, at := w.Now()
		var got []string
		for _, c := range all {
			got = append(got, c.Code)
		}
		if !slices.Equal(got, want) || !slices.Equal(red(), wantRed) || told != wantTold || at.IsZero() {
			t.Errorf("%s: %q, red %q, told %d times; want %q, %q, %d", name, got, red(), told, want, wantRed, wantTold)
		}
	}
	look("nothing", nil, nil, 0)
	wrong = []health.Condition{full}
	look("a warning", []string{full.Code}, nil, 1)
	look("the same again", []string{full.Code}, nil, 1)
	wrong, unasked, why = []health.Condition{gone}, []string{full.Code}, errors.New("no such file")
	look("the disk goes, and nobody can ask for its room", []string{gone.Code, full.Code}, []string{gone.Code}, 2)
	wrong, unasked, why = nil, nil, nil
	look("all is back", nil, nil, 3)
	for _, line := range []string{"condition.state.began", "condition.state.ended", "no such file", `detail="A database was moved`} {
		if !strings.Contains(log.String(), line) {
			t.Errorf("the log has no %s:\n%s", line, log.String())
		}
	}
}

// A folder that somebody mounted is told apart by its disk: /dev/shm is one of its own.
func TestFolders(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("nothing refuses root")
	}
	mounted, err := os.MkdirTemp("/dev/shm", "marotte-folders-")
	if err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { _ = os.Chmod(mounted, 0o700); _ = os.RemoveAll(mounted) }) //nolint:gosec // a folder
	other, err := os.MkdirTemp("/dev/shm", "marotte-folders-")
	if err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { _ = os.Chmod(other, 0o700); _ = os.RemoveAll(other) }) //nolint:gosec // a folder
	look := Folders(Folder{"config", mounted}, Folder{"home", other}, Folder{"tools", filepath.Join(mounted, "tools")}, Folder{"uploads", "/nowhere/at/all"})
	ids := func() (ids []string) {
		wrong, _, _ := look(t.Context())
		for _, c := range wrong {
			if err := Codes.Check(c); err != nil {
				t.Error(err)
			}
			ids = append(ids, c.ID)
		}
		return ids
	}
	if got := ids(); got != nil {
		t.Errorf("%q take nothing, want none", got)
	}
	if err := errors.Join(os.Chmod(mounted, 0o500), os.Chmod(other, 0o500)); err != nil { //nolint:gosec // folders
		t.Fatal(err)
	}
	if got := ids(); !slices.Equal(got, []string{"config", "home"}) {
		t.Errorf("%q take nothing, want the outer ones alone", got)
	}
}
