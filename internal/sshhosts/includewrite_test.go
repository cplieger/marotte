package sshhosts

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// editorSave replaces dir/config with body by rename, as a rename-based editor saves.
func editorSave(t *testing.T, dir, body string) {
	t.Helper()
	tmp := filepath.Join(dir, ".config.swp")
	writeFile(t, tmp, body, 0o644)
	if err := os.Rename(tmp, filepath.Join(dir, "config")); err != nil {
		t.Fatal(err)
	}
}

func includeErr(t *testing.T, err error) *includeError {
	t.Helper()
	var ie *includeError
	if !errors.As(err, &ie) {
		t.Fatalf("err = %v, want an *includeError", err)
	}
	return ie
}

// slotBodies lists every slot's bytes by name, and fails unless each has one manifest row equal to them.
func slotBodies(t *testing.T, dir string, p *privDir) map[string]string {
	t.Helper()
	m, err := p.loadManifest()
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(dir, privDirName, privDisplaced))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, e := range entries {
		_, _, ok := parseNumbered(e.Name(), "config")
		if !ok {
			if e.Name() != manifestName {
				t.Errorf("displaced/ holds %s", e.Name())
			}
			continue
		}
		body := readFile(t, displacedPath(dir, e.Name()))
		out[e.Name()] = body
		i := slices.IndexFunc(m.Rows, func(r slotRow) bool { return r.Name == e.Name() })
		if i < 0 || m.Rows[i].SHA256 != digestOf(body) || m.Rows[i].Size != int64(len(body)) {
			t.Errorf("slot %s has no row equal to its bytes (rows %+v)", e.Name(), m.Rows)
		}
	}
	return out
}

func assertTxEmpty(t *testing.T, dir string) {
	t.Helper()
	if got := txEntries(t, dir); len(got) != 0 {
		t.Errorf("tx/ holds %v, want nothing", got)
	}
}

const tLine = "Include config.d/*.conf\n\n"

func TestIncludeEqualCaseKeepsB0InSlot1(t *testing.T) {
	t.Parallel()
	s, dir := newTestService(t, Config{})
	plantKeyFiles(t, dir, "web1_ed25519")
	writeFile(t, filepath.Join(dir, "config"), "# B0\n", 0o644)
	if _, err := s.SaveHost(t.Context(), web1()); err != nil {
		t.Fatalf("SaveHost: %v", err)
	}
	if got := readFile(t, filepath.Join(dir, "config")); got != tLine+"# B0\n" {
		t.Errorf("config = %q", got)
	}
	if got := bySlot(t, slotBodies(t, dir, s.priv)); len(got) != 1 || got[1] != "# B0\n" {
		t.Errorf("slots = %v, want slot 1 = B0", got)
	}
	assertTxEmpty(t, dir)
}

// exchangeHook runs before[i] just before the i-th RENAME_EXCHANGE the Service makes.
func exchangeHook(t *testing.T, before ...func()) *hookFS {
	n := 0
	return &hookFS{t: t, rename: func(olddirfd int, oldname string, newdirfd int, newname string, flags uint) error {
		if flags&unix.RENAME_EXCHANGE != 0 {
			if n < len(before) && before[n] != nil {
				before[n]()
			}
			n++
		}
		return unix.Renameat2(olddirfd, oldname, newdirfd, newname, flags)
	}}
}

func TestIncludeRestoreKeepsAllThree(t *testing.T) {
	t.Parallel()
	var dir string
	fs := exchangeHook(t,
		func() { editorSave(t, dir, "# B1\n") },
		func() { editorSave(t, dir, "# B2\n") },
	)
	s, d := newTestService(t, Config{fs: fs})
	dir = d
	plantKeyFiles(t, dir, "web1_ed25519")
	writeFile(t, filepath.Join(dir, "config"), "# B0\n", 0o644)
	_, err := s.SaveHost(t.Context(), web1())
	ie := includeErr(t, err)
	if !errors.Is(err, errConfigConflict) {
		t.Errorf("err = %v, want config_conflict", err)
	}
	editorSave(t, dir, "# B3\n")
	if got := readFile(t, filepath.Join(dir, "config")); got != "# B3\n" {
		t.Errorf("config = %q, want B3", got)
	}
	slots := bySlot(t, slotBodies(t, dir, s.priv))
	if slots[1] != "# B1\n" || slots[2] != "# B2\n" {
		t.Errorf("slots = %v, want 1 = B1 and 2 = B2", slots)
	}
	if _, slot, ok := parseNumbered(filepath.Base(ie.ConflictFile), "config"); !ok || slot != 2 {
		t.Fatalf("conflict_file = %q, want slot 2", ie.ConflictFile)
	}
	if got := readFile(t, filepath.Join(dir, ie.ConflictFile)); got != "# B2\n" {
		t.Errorf("conflict_file %s holds %q, want B2", ie.ConflictFile, got)
	}
	assertTxEmpty(t, dir)
}

func TestIncludeRestoreNoEditorAfter(t *testing.T) {
	t.Parallel()
	var dir string
	fs := exchangeHook(t, func() { editorSave(t, dir, "# B1\n") })
	s, d := newTestService(t, Config{fs: fs})
	dir = d
	plantKeyFiles(t, dir, "web1_ed25519")
	writeFile(t, filepath.Join(dir, "config"), "# B0\n", 0o644)
	_, err := s.SaveHost(t.Context(), web1())
	if !errors.Is(err, errConfigChanged) {
		t.Fatalf("err = %v, want config_changed", err)
	}
	if got := readFile(t, filepath.Join(dir, "config")); got != "# B1\n" {
		t.Errorf("config = %q, want B1 restored", got)
	}
	fi, err := os.Stat(filepath.Join(dir, "config"))
	if err != nil || fi.Mode().Perm() != 0o644 {
		t.Errorf("restored config mode = %v, %v, want 644", fi.Mode().Perm(), err)
	}
	slots := bySlot(t, slotBodies(t, dir, s.priv))
	if slots[1] != "# B1\n" || slots[2] != tLine+"# B0\n" {
		t.Errorf("slots = %v, want 1 = B1 and 2 = T", slots)
	}
	assertTxEmpty(t, dir)
}

// TestIncludeRestoreFromVerifiedCopy pins that exchange 2 puts back the bytes slot 1 holds, never the displaced
// file itself: an editor appending through a descriptor still open on it writes into a kept copy.
func TestIncludeRestoreFromVerifiedCopy(t *testing.T) {
	t.Parallel()
	var dir string
	var held *os.File
	t.Cleanup(func() {
		if held != nil {
			_ = held.Close()
		}
	})
	fs := exchangeHook(t,
		func() {
			editorSave(t, dir, "# B1\n")
			f, err := os.OpenFile(filepath.Join(dir, "config"), os.O_WRONLY|os.O_APPEND, 0)
			if err != nil {
				t.Fatal(err)
			}
			held = f
		},
		func() {
			// Between slot 1's Record and exchange 2.
			if _, err := held.WriteString("# late\n"); err != nil {
				t.Fatal(err)
			}
		},
	)
	s, d := newTestService(t, Config{fs: fs})
	dir = d
	plantKeyFiles(t, dir, "web1_ed25519")
	writeFile(t, filepath.Join(dir, "config"), "# B0\n", 0o644)
	_, err := s.SaveHost(t.Context(), web1())
	if !errors.Is(err, errConfigChanged) {
		t.Fatalf("err = %v, want config_changed", err)
	}
	if got := readFile(t, filepath.Join(dir, "config")); got != "# B1\n" {
		t.Errorf("config = %q, want slot 1's bytes B1", got)
	}
	editorSave(t, dir, "# B3\n")
	slots := bySlot(t, slotBodies(t, dir, s.priv))
	if slots[1] != "# B1\n" || !slices.Contains(mapValues(slotBodies(t, dir, s.priv)), "# B1\n# late\n") {
		t.Errorf("slots = %v, want B1 in slot 1 and the late write kept", slots)
	}
}

// bySlot keys one write's slots by number; it fails when two writes' slots share one.
func bySlot(t *testing.T, m map[string]string) map[int]string {
	t.Helper()
	out := map[int]string{}
	for name, body := range m {
		_, slot, _ := parseNumbered(name, "config")
		if _, dup := out[slot]; dup {
			t.Fatalf("two writes hold slot %d: %v", slot, m)
		}
		out[slot] = body
	}
	return out
}

func mapValues(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	return out
}

// TestIncludeBackupPathProbe pins that storage refusing RENAME_NOREPLACE into displaced/ is found before exchange 1.
func TestIncludeBackupPathProbe(t *testing.T) {
	t.Parallel()
	for _, errno := range []unix.Errno{unix.EXDEV, unix.EINVAL, unix.ENOSYS} {
		t.Run(errno.Error(), func(t *testing.T) {
			t.Parallel()
			exchanged := false
			fs := &hookFS{t: t, rename: func(olddirfd int, oldname string, newdirfd int, newname string, flags uint) error {
				if flags&unix.RENAME_EXCHANGE != 0 {
					exchanged = true
				}
				if oldname == txProbe {
					return errno
				}
				return unix.Renameat2(olddirfd, oldname, newdirfd, newname, flags)
			}}
			s, dir := newTestService(t, Config{fs: fs})
			plantKeyFiles(t, dir, "web1_ed25519")
			writeFile(t, filepath.Join(dir, "config"), "# B0\n", 0o644)
			_, err := s.SaveHost(t.Context(), web1())
			if !errors.Is(err, errIncludeMissing) || exchanged {
				t.Errorf("err = %v, exchanged = %v; want include_missing before any exchange", err, exchanged)
			}
			if got := readFile(t, filepath.Join(dir, "config")); got != "# B0\n" {
				t.Errorf("config = %q, want B0", got)
			}
			if !exists(filepath.Join(dir, "config.d", "marotte.conf")) {
				t.Error("marotte.conf not published")
			}
			assertTxEmpty(t, dir)
		})
	}
}

func TestIncludeManualPlacement(t *testing.T) {
	t.Parallel()
	fs := &hookFS{t: t, rename: func(olddirfd int, oldname string, newdirfd int, newname string, flags uint) error {
		if flags&unix.RENAME_EXCHANGE != 0 {
			return unix.EINVAL
		}
		return unix.Renameat2(olddirfd, oldname, newdirfd, newname, flags)
	}}
	s, dir := newTestService(t, Config{fs: fs})
	plantKeyFiles(t, dir, "web1_ed25519")
	writeFile(t, filepath.Join(dir, "config"), "# B0\n", 0o644)
	if _, err := s.SaveHost(t.Context(), web1()); !errors.Is(err, errIncludeMissing) {
		t.Errorf("err = %v, want include_missing", err)
	}
	if got := readFile(t, filepath.Join(dir, "config")); got != "# B0\n" {
		t.Errorf("config = %q, want B0", got)
	}
	assertTxEmpty(t, dir)
}

// TestIncludeStagesTCompleteBeforeNaming pins that config.new only ever names a complete, synced T: T is written
// as config.tmp, and a failed sync removes it with nothing named config.new.
func TestIncludeStagesTCompleteBeforeNaming(t *testing.T) {
	t.Parallel()
	t.Run("renamed from the synced temp", func(t *testing.T) {
		t.Parallel()
		var dir string
		var atRename string
		fs := &hookFS{t: t, rename: func(olddirfd int, oldname string, newdirfd int, newname string, flags uint) error {
			if oldname == txConfigTmp && newname == txConfigNew {
				b, _ := os.ReadFile(filepath.Join(fdPath(t, olddirfd), oldname))
				atRename = string(b)
			}
			return unix.Renameat2(olddirfd, oldname, newdirfd, newname, flags)
		}}
		s, d := newTestService(t, Config{fs: fs})
		dir = d
		plantKeyFiles(t, dir, "web1_ed25519")
		writeFile(t, filepath.Join(dir, "config"), "# B0\n", 0o644)
		if _, err := s.SaveHost(t.Context(), web1()); err != nil {
			t.Fatalf("SaveHost: %v", err)
		}
		if atRename != tLine+"# B0\n" {
			t.Errorf("config.tmp at its rename = %q, want T", atRename)
		}
	})
	t.Run("failed sync names nothing", func(t *testing.T) {
		t.Parallel()
		fs := &failFS{t: t, fail: func(op, p string) error {
			if op == "fsync" && filepath.Base(p) == txConfigTmp {
				return unix.EIO
			}
			return nil
		}}
		s, dir := newTestService(t, Config{fs: fs})
		plantKeyFiles(t, dir, "web1_ed25519")
		writeFile(t, filepath.Join(dir, "config"), "# B0\n", 0o644)
		_, err := s.SaveHost(t.Context(), web1())
		if ie := includeErr(t, err); ie.Step != stepNone || !errors.Is(err, errConfigWriteFailed) {
			t.Errorf("err = %v step %q, want config_write_failed at step none", err, ie.Step)
		}
		if got := readFile(t, filepath.Join(dir, "config")); got != "# B0\n" {
			t.Errorf("config = %q, want B0", got)
		}
		assertTxEmpty(t, dir)
	})
}

// TestIncludeErrorNamesSurvivors pins that a failure after exchange 1 says which step completed and where every
// version now lies, and that a manifest temp left by a full disk does not block the next Record.
func TestIncludeErrorNamesSurvivors(t *testing.T) {
	t.Parallel()
	full := true
	fs := &failFS{t: t, fail: func(op, p string) error {
		if full && op == "write" && filepath.Base(p) == manifestTempName {
			return unix.ENOSPC
		}
		return nil
	}}
	s, dir := newTestService(t, Config{fs: fs})
	plantKeyFiles(t, dir, "web1_ed25519")
	writeFile(t, filepath.Join(dir, "config"), "# B0\n", 0o644)
	_, err := s.SaveHost(t.Context(), web1())
	ie := includeErr(t, err)
	if !errors.Is(err, errConfigWriteFailed) || ie.Step != stepExchanged {
		t.Errorf("err = %v step %q, want config_write_failed after the exchange", err, ie.Step)
	}
	if len(ie.Surviving) != 1 || readFile(t, filepath.Join(dir, ie.Surviving[0])) != "# B0\n" {
		t.Errorf("surviving = %q, want the one slot holding B0", ie.Surviving)
	}
	if ie.Observed == "" {
		t.Error("observed is empty")
	}
	if exists(displacedPath(dir, manifestTempName)) {
		t.Error("manifest.json.new left behind")
	}
	assertTxEmpty(t, dir)
	// Disk freed: the next Include write records the rowless slot before it starts, with no restart.
	full = false
	editorSave(t, dir, "# B1\n")
	in := web1()
	in.Alias = "web2"
	if _, err := s.SaveHost(t.Context(), in); err != nil {
		t.Fatalf("second SaveHost: %v", err)
	}
	slots := slotBodies(t, dir, s.priv)
	if !slices.Contains(mapValues(slots), "# B0\n") || !slices.Contains(mapValues(slots), "# B1\n") {
		t.Errorf("slots = %v, want B0 and B1 each with its row", slots)
	}
}

func TestIncludeCreateRaceStopsActivation(t *testing.T) {
	t.Parallel()
	var dir string
	fs := &hookFS{t: t, rename: func(olddirfd int, oldname string, newdirfd int, newname string, flags uint) error {
		if oldname == txConfigNew && flags&unix.RENAME_NOREPLACE != 0 {
			writeFile(t, filepath.Join(dir, "config"), "User backup\n", 0o600)
		}
		return unix.Renameat2(olddirfd, oldname, newdirfd, newname, flags)
	}}
	s, d := newTestService(t, Config{fs: fs})
	dir = d
	plantKeyFiles(t, dir, "web1_ed25519")
	_, err := s.SaveHost(t.Context(), web1())
	if ie := includeErr(t, err); ie.Step != stepRaceStopped {
		t.Errorf("step = %q, want race_stopped", ie.Step)
	}
	if got := readFile(t, filepath.Join(dir, "config")); got != "User backup\n" {
		t.Errorf("config = %q, want the editor's file untouched", got)
	}
	if !exists(filepath.Join(dir, "config.d", "marotte.conf")) {
		t.Error("marotte.conf not published")
	}
	assertTxEmpty(t, dir)
}

func TestRaceStoppedReportsObservedMapping(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, editor, detail string
		want                 MappingState
	}{
		{name: "without the Include", editor: "User backup\n", want: MappingOverridden, detail: "user"},
		{name: "with the Include", editor: "Include config.d/*.conf\n", want: MappingVerified},
		{name: "unevaluable", editor: "Match exec true\n", want: MappingUnverified, detail: "marotte cannot evaluate config"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var dir string
			fs := &hookFS{t: t, rename: func(olddirfd int, oldname string, newdirfd int, newname string, flags uint) error {
				if oldname == txConfigNew && flags&unix.RENAME_NOREPLACE != 0 {
					writeFile(t, filepath.Join(dir, "config"), tc.editor, 0o600)
				}
				return unix.Renameat2(olddirfd, oldname, newdirfd, newname, flags)
			}}
			s, d := newTestService(t, Config{fs: fs})
			dir = d
			plantKeyFiles(t, dir, "web1_ed25519")
			_, err := s.SaveHost(t.Context(), web1())
			ie := includeErr(t, err)
			if ie.Step != stepRaceStopped {
				t.Fatalf("step = %q, want race_stopped", ie.Step)
			}
			if ie.Mapping != tc.want {
				t.Errorf("mapping = %q, want %q (detail %q)", ie.Mapping, tc.want, ie.MappingDetail)
			}
			if !strings.Contains(ie.MappingDetail, tc.detail) {
				t.Errorf("mapping_detail = %q, want it to name %q", ie.MappingDetail, tc.detail)
			}
			body := refusalBody(errConfigChanged, ReasonConfigChanged, err)
			if body.Mapping != tc.want || body.MappingDetail != ie.MappingDetail {
				t.Errorf("answer mapping = %q %q, want %q %q", body.Mapping, body.MappingDetail, tc.want, ie.MappingDetail)
			}
			if got := readFile(t, filepath.Join(dir, "config")); got != tc.editor {
				t.Errorf("config = %q, want the editor's file untouched", got)
			}
		})
	}
}

func TestIncludeBoundRefusesBeforeExchange(t *testing.T) {
	t.Parallel()
	exchanged := false
	fs := &hookFS{t: t, rename: func(olddirfd int, oldname string, newdirfd int, newname string, flags uint) error {
		if flags&unix.RENAME_EXCHANGE != 0 {
			exchanged = true
		}
		return unix.Renameat2(olddirfd, oldname, newdirfd, newname, flags)
	}}
	s, dir := newTestService(t, Config{fs: fs})
	plantKeyFiles(t, dir, "web1_ed25519")
	for i := 1; i <= 4; i++ {
		writeFile(t, displacedPath(dir, slotName(txID, i)), "old\n", 0o600)
	}
	writeFile(t, filepath.Join(dir, "config"), "# B0\n", 0o644)
	_, err := s.SaveHost(t.Context(), web1())
	if !errors.Is(err, errIncludeMissing) || !errors.Is(includeErr(t, err).Cause, errDisplacedFull) || exchanged {
		t.Errorf("err = %v, exchanged = %v; want include_missing at the Bound", err, exchanged)
	}
	if s.displacedFull == nil || s.displacedFull.Count != 4 {
		t.Errorf("displacedFull = %+v, want 4 slots", s.displacedFull)
	}
	if got := readFile(t, filepath.Join(dir, "config")); got != "# B0\n" {
		t.Errorf("config = %q, want B0", got)
	}
}

func TestDisplacedFullReportedUntilAdmitted(t *testing.T) {
	t.Parallel()
	s, dir := newTestService(t, Config{})
	plantKeyFiles(t, dir, "web1_ed25519")
	for i := 1; i <= 4; i++ {
		writeFile(t, displacedPath(dir, slotName(txID, i)), "old\n", 0o600)
	}
	writeFile(t, filepath.Join(dir, "config"), "# B0\n", 0o644)
	if _, err := s.SaveHost(t.Context(), web1()); !errors.Is(err, errIncludeMissing) {
		t.Fatalf("err = %v, want include_missing", err)
	}
	v, err := s.list(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := Problem{Code: ProblemDisplacedFull, Subject: privDirName + "/" + privDisplaced, Count: 4, Bytes: 16}
	if !slices.Contains(v.Problems, want) {
		t.Errorf("problems = %+v, want %+v", v.Problems, want)
	}
	if err := os.Remove(displacedPath(dir, slotName(txID, 4))); err != nil {
		t.Fatal(err)
	}
	in := web1()
	in.Replace = false
	in.Alias = "web2"
	sv, err := s.SaveHost(t.Context(), in)
	v = sv.View
	if err != nil {
		t.Fatalf("second save after deleting a slot: %v", err)
	}
	for _, p := range v.Problems {
		if p.Code == ProblemDisplacedFull {
			t.Errorf("displaced_full still reported after an admitted write: %+v", p)
		}
	}
}
