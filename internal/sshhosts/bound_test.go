package sshhosts

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// namePager is a listing that hands out names a page at a time and fails with err after them.
type namePager struct {
	err   error
	names []string
}

type nameEntry string

func (e nameEntry) Name() string             { return string(e) }
func (nameEntry) IsDir() bool                { return false }
func (nameEntry) Type() fs.FileMode          { return 0 }
func (nameEntry) Info() (fs.FileInfo, error) { return nil, errors.New("no info") }
func (p *namePager) ReadDir(n int) ([]os.DirEntry, error) {
	if len(p.names) == 0 {
		if p.err != nil {
			return nil, p.err
		}
		return nil, io.EOF
	}
	k := min(n, len(p.names))
	out := make([]os.DirEntry, 0, k)
	for _, name := range p.names[:k] {
		out = append(out, nameEntry(name))
	}
	p.names = p.names[k:]
	return out, nil
}

func TestBoundCountsEverySlot(t *testing.T) {
	t.Run("slots past the first page are counted", func(t *testing.T) {
		dir, _, p := recoveryFixture(t, PrivSeams{})
		for i := range 300 {
			mustMkdir(t, displacedPath(dir, "zz"+strconv.Itoa(i)), 0o700)
		}
		for i := 1; i <= 4; i++ {
			writeTree(t, dir, map[string]string{".marotte/displaced/config." + txID + "." + strconv.Itoa(i): strings.Repeat("x", i)})
		}
		got, err := p.slotUsage(nil)
		if err != nil {
			t.Fatal(err)
		}
		if got != (slotUsage{Count: 4, Bytes: 10}) {
			t.Errorf("usage = %+v, want 4 slots of 10 bytes", got)
		}
	})
	t.Run("a non-EOF read error refuses", func(t *testing.T) {
		dir, _, p := recoveryFixture(t, PrivSeams{})
		writeTree(t, dir, map[string]string{".marotte/displaced/config." + txID + ".1": "B1\n"})
		names := make([]string, 0, 300)
		for i := range 299 {
			names = append(names, "zz"+strconv.Itoa(i))
		}
		names = append(names, "config."+txID+".1")
		_, err := p.slotUsage(&namePager{names: names, err: errors.New("EIO")})
		if err == nil || !strings.Contains(err.Error(), "EIO") {
			t.Errorf("err = %v, want the read error", err)
		}
	})
	t.Run("a slot gone between listing and open is not counted", func(t *testing.T) {
		_, _, p := recoveryFixture(t, PrivSeams{})
		got, err := p.slotUsage(&namePager{names: []string{"config." + txID + ".7"}})
		if err != nil || got != (slotUsage{}) {
			t.Errorf("usage = %+v, %v; want none", got, err)
		}
	})
	t.Run("a directory or a symlink at a slot name is not counted", func(t *testing.T) {
		dir, _, p := recoveryFixture(t, PrivSeams{})
		mustMkdir(t, displacedPath(dir, "config."+txID+".1"), 0o700)
		writeTree(t, dir, map[string]string{"config": strings.Repeat("c", 100)})
		if err := os.Symlink("../../config", displacedPath(dir, "config."+txID+".2")); err != nil {
			t.Fatal(err)
		}
		writeTree(t, dir, map[string]string{".marotte/displaced/config." + txID + ".3": "B3\n"})
		got, err := p.slotUsage(nil)
		if err != nil || got != (slotUsage{Count: 1, Bytes: 3}) {
			t.Errorf("usage = %+v, %v; want only the regular slot", got, err)
		}
	})
	t.Run("manifest rows and other names are not counted", func(t *testing.T) {
		dir, _, p := recoveryFixture(t, PrivSeams{})
		writeManifestRows(t, dir, []slotRow{rowFor(txID, 9, "gone\n", originInclude)})
		writeTree(t, dir, map[string]string{
			".marotte/displaced/copy." + txID + ".1": "partial",
			".marotte/displaced/notes":               "n",
		})
		got, err := p.slotUsage(nil)
		if err != nil || got != (slotUsage{}) {
			t.Errorf("usage = %+v, %v; want none", got, err)
		}
	})
	t.Run("each pass lists afresh", func(t *testing.T) {
		dir, _, p := recoveryFixture(t, PrivSeams{})
		writeTree(t, dir, map[string]string{".marotte/displaced/config." + txID + ".1": "B1\n"})
		for range 2 {
			if got, err := p.slotUsage(nil); err != nil || got.Count != 1 {
				t.Errorf("usage = %+v, %v; want 1 slot on every pass", got, err)
			}
		}
		if err := os.Remove(filepath.Join(dir, ".marotte/displaced/config."+txID+".1")); err != nil {
			t.Fatal(err)
		}
		if got, err := p.slotUsage(nil); err != nil || got.Count != 0 {
			t.Errorf("after deletion usage = %+v, %v; want none", got, err)
		}
	})
}

func TestBoundThresholds(t *testing.T) {
	for _, tc := range []struct {
		name        string
		u           slotUsage
		prospective int64
		admit       bool
	}{
		{"three slots and the copy make four", slotUsage{Count: 3, Bytes: 100}, 100, true},
		{"four slots and the copy reach five", slotUsage{Count: 4, Bytes: 100}, 100, false},
		{"five slots are over", slotUsage{Count: 5}, 1, false},
		{"one byte under 1 MiB", slotUsage{Count: 1, Bytes: boundBytes - 101}, 100, true},
		{"exactly 1 MiB", slotUsage{Count: 1, Bytes: boundBytes - 100}, 100, false},
		{"one byte over 1 MiB", slotUsage{Count: 1, Bytes: boundBytes - 99}, 100, false},
		{"no slots and a 1 MiB config", slotUsage{}, boundBytes, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.u.admits(tc.prospective); got != tc.admit {
				t.Errorf("admits(%+v, %d) = %v, want %v", tc.u, tc.prospective, got, tc.admit)
			}
		})
	}
}
