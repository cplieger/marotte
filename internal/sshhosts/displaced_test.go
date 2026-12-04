package sshhosts

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// failFS is osFS whose calls answer the error fail returns for them (nil runs the call).
type failFS struct {
	osFS
	t    *testing.T
	fail func(op, path string) error
}

func (f *failFS) check(op, path string) error {
	if f.fail == nil {
		return nil
	}
	return f.fail(op, path)
}

func (f *failFS) Openat(dirfd int, name string, flags int, mode uint32) (int, error) {
	if err := f.check("open", filepath.Join(fdPath(f.t, dirfd), name)); err != nil {
		return -1, err
	}
	return f.osFS.Openat(dirfd, name, flags, mode)
}

func (f *failFS) Write(fd int, data []byte) (int, error) {
	if err := f.check("write", fdPath(f.t, fd)); err != nil {
		return 0, err
	}
	return f.osFS.Write(fd, data)
}

func (f *failFS) Fsync(fd int) error {
	if err := f.check("fsync", fdPath(f.t, fd)); err != nil {
		return err
	}
	return f.osFS.Fsync(fd)
}

func (f *failFS) Renameat2(olddirfd int, oldname string, newdirfd int, newname string, flags uint) error {
	if err := f.check("rename", filepath.Join(fdPath(f.t, olddirfd), oldname)); err != nil {
		return err
	}
	return f.osFS.Renameat2(olddirfd, oldname, newdirfd, newname, flags)
}

func digestOf(b string) string {
	sum := sha256.Sum256([]byte(b))
	return hex.EncodeToString(sum[:])
}

func displacedPath(dir, name string) string {
	return filepath.Join(dir, privDirName, privDisplaced, name)
}

func writeManifestRows(t *testing.T, dir string, rows []slotRow) {
	t.Helper()
	b, err := json.Marshal(manifest{Rows: rows})
	if err != nil {
		t.Fatal(err)
	}
	writeTree(t, dir, map[string]string{".marotte/displaced/manifest.json": string(b)})
}

func rowFor(txid string, slot int, body, origin string) slotRow {
	return slotRow{
		Name: slotName(txid, slot), TxID: txid, Slot: slot, SHA256: digestOf(body), Size: int64(len(body)), Origin: origin,
	}
}

func rowNames(rows []slotRow) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Name)
	}
	slices.Sort(out)
	return out
}

func TestManifestValidation(t *testing.T) {
	good := rowFor(txID, 1, "B1\n", originInclude)
	t.Run("absent is empty", func(t *testing.T) {
		_, _, p := recoveryFixture(t, PrivSeams{})
		m, err := p.loadManifest()
		if err != nil || len(m.Rows) != 0 {
			t.Errorf("loadManifest = %+v, %v", m, err)
		}
	})
	t.Run("valid rows load", func(t *testing.T) {
		dir, _, p := recoveryFixture(t, PrivSeams{})
		writeManifestRows(t, dir, []slotRow{good, rowFor(txID, 2, "B2\n", originRecovery)})
		m, err := p.loadManifest()
		if err != nil || len(m.Rows) != 2 || m.Rows[0] != good {
			t.Errorf("loadManifest = %+v, %v", m, err)
		}
	})
	bad := map[string]string{
		"truncated":       `{"rows":[{"name":"config.` + txID + `.1"`,
		"unknown field":   `{"rows":[],"extra":1}`,
		"trailing data":   `{"rows":[]} {}`,
		"duplicate names": mustJSON(t, manifest{Rows: []slotRow{good, good}}),
		"name not derived": mustJSON(t, manifest{Rows: []slotRow{func() slotRow {
			r := good
			r.Name = slotName(txID, 2)
			return r
		}()}}),
		"bad txid": mustJSON(t, manifest{Rows: []slotRow{func() slotRow {
			r := good
			r.TxID, r.Name = "XYZ", "config.XYZ.1"
			return r
		}()}}),
		"slot zero": mustJSON(t, manifest{Rows: []slotRow{func() slotRow {
			r := good
			r.Slot, r.Name = 0, "config."+txID+".0"
			return r
		}()}}),
		"bad digest": mustJSON(t, manifest{Rows: []slotRow{func() slotRow {
			r := good
			r.SHA256 = strings.ToUpper(r.SHA256)
			return r
		}()}}),
		"negative size": mustJSON(t, manifest{Rows: []slotRow{func() slotRow {
			r := good
			r.Size = -1
			return r
		}()}}),
		"bad origin": mustJSON(t, manifest{Rows: []slotRow{func() slotRow {
			r := good
			r.Origin = "editor"
			return r
		}()}}),
		"oversize": `{"rows":[]}` + strings.Repeat(" ", manifestMax),
	}
	for name, body := range bad {
		t.Run(name+" is corrupt and left as it is", func(t *testing.T) {
			dir, _, p := recoveryFixture(t, PrivSeams{})
			writeTree(t, dir, map[string]string{".marotte/displaced/manifest.json": body})
			if _, err := p.loadManifest(); !errors.Is(err, errManifestInvalid) {
				t.Errorf("loadManifest error = %v, want errManifestInvalid", err)
			}
			if b, _ := os.ReadFile(displacedPath(dir, manifestName)); string(b) != body {
				t.Error("manifest changed")
			}
		})
	}
	t.Run("a symlink is corrupt", func(t *testing.T) {
		dir, _, p := recoveryFixture(t, PrivSeams{})
		outside := filepath.Join(t.TempDir(), "m.json")
		if err := os.WriteFile(outside, []byte(`{"rows":[]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, displacedPath(dir, manifestName)); err != nil {
			t.Fatal(err)
		}
		if _, err := p.loadManifest(); !errors.Is(err, errManifestInvalid) {
			t.Errorf("loadManifest error = %v, want errManifestInvalid", err)
		}
	})
	t.Run("a directory is corrupt", func(t *testing.T) {
		dir, _, p := recoveryFixture(t, PrivSeams{})
		if err := os.Mkdir(displacedPath(dir, manifestName), 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := p.loadManifest(); !errors.Is(err, errManifestInvalid) {
			t.Errorf("loadManifest error = %v, want errManifestInvalid", err)
		}
	})
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestMoveSlotSyncsHashesAndNumbers(t *testing.T) {
	dir, _, p := recoveryFixture(t, PrivSeams{})
	writeTree(t, dir, map[string]string{
		".marotte/tx/" + txID + "/config.out":      "Host editor\n",
		".marotte/displaced/config." + txID + ".1": "B1\n",
	})
	tx, err := os.Open(filepath.Join(dir, ".marotte/tx", txID))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Close() }()
	// slot 3 is gone from the directory but still named by a row, so the move takes 4.
	rows := []slotRow{rowFor(txID, 1, "B1\n", originInclude), rowFor(txID, 3, "gone\n", originInclude)}
	fs := &orderFS{t: t}
	row, err := p.moveSlot(fs, tx, txConfigOut, txID, rows, originInclude)
	if err != nil {
		t.Fatal(err)
	}
	row.Created = time.Time{}
	if row != rowFor(txID, 4, "Host editor\n", originInclude) {
		t.Errorf("row = %+v", row)
	}
	if b, err := os.ReadFile(displacedPath(dir, row.Name)); err != nil || string(b) != "Host editor\n" {
		t.Errorf("slot = %q, %v", b, err)
	}
	src, _ := filepath.EvalSymlinks(filepath.Join(dir, ".marotte/tx", txID))
	if indexOf(fs.log, "fsync "+filepath.Join(src, txConfigOut)) > indexOf(fs.log, "rename "+filepath.Join(src, txConfigOut)) {
		t.Errorf("data synced after the rename: %q", fs.log)
	}
}

func TestCopySlot(t *testing.T) {
	t.Run("publishes whole bytes and leaves no temp", func(t *testing.T) {
		dir, _, p := recoveryFixture(t, PrivSeams{})
		body := strings.Repeat("B1 line\n", 40000)
		writeTree(t, dir, map[string]string{".marotte/tx/" + txID + "/config.out": body})
		src := openRO(t, filepath.Join(dir, ".marotte/tx", txID, txConfigOut))
		row, err := p.copySlot(osFS{}, src, txID, 1)
		if err != nil {
			t.Fatal(err)
		}
		row.Created = time.Time{}
		if row != rowFor(txID, 1, body, originInclude) {
			t.Errorf("row = %+v", row)
		}
		if b, _ := os.ReadFile(displacedPath(dir, slotName(txID, 1))); string(b) != body {
			t.Error("slot bytes differ")
		}
		if exists(displacedPath(dir, copyTempName(txID, 1))) {
			t.Error("copy temp left")
		}
	})
	for _, op := range []string{"write", "fsync", "rename"} {
		t.Run("a failed "+op+" removes the temp and publishes nothing", func(t *testing.T) {
			dir, _, p := recoveryFixture(t, PrivSeams{})
			writeTree(t, dir, map[string]string{".marotte/tx/" + txID + "/config.out": "B1\n"})
			src := openRO(t, filepath.Join(dir, ".marotte/tx", txID, txConfigOut))
			fs := &failFS{t: t, fail: func(o, path string) error {
				if o == op && strings.Contains(path, "copy.") {
					return unix.ENOSPC
				}
				return nil
			}}
			if _, err := p.copySlot(fs, src, txID, 1); !errors.Is(err, unix.ENOSPC) {
				t.Errorf("copySlot error = %v", err)
			}
			if exists(displacedPath(dir, copyTempName(txID, 1))) || exists(displacedPath(dir, slotName(txID, 1))) {
				t.Error("temp or slot left")
			}
		})
	}
}

func openRO(t *testing.T, path string) *os.File {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

// TestRecordRetriesAfterENOSPC pins astra design pass 5 item 6: a Record failing at any step leaves the old
// manifest and no temp of its own, so the next Record in the same process succeeds with no restart.
func TestRecordRetriesAfterENOSPC(t *testing.T) {
	old := []slotRow{rowFor(txID, 1, "B1\n", originInclude)}
	next := append(slices.Clone(old), rowFor(txID, 2, "B2\n", originInclude))
	for _, op := range []string{"write", "fsync", "rename"} {
		t.Run(op, func(t *testing.T) {
			dir, _, p := recoveryFixture(t, PrivSeams{})
			writeManifestRows(t, dir, old)
			before, _ := os.ReadFile(displacedPath(dir, manifestName))
			fs := &failFS{t: t, fail: func(o, path string) error {
				if o == op && strings.HasSuffix(path, manifestTempName) {
					return unix.ENOSPC
				}
				return nil
			}}
			if err := p.record(fs, next); !errors.Is(err, unix.ENOSPC) {
				t.Errorf("record error = %v", err)
			}
			if b, _ := os.ReadFile(displacedPath(dir, manifestName)); string(b) != string(before) {
				t.Error("manifest changed by a failed record")
			}
			if exists(displacedPath(dir, manifestTempName)) {
				t.Error("manifest temp left")
			}
			if err := p.record(osFS{}, next); err != nil {
				t.Fatalf("retry: %v", err)
			}
			m, err := p.loadManifest()
			if err != nil || !slices.Equal(m.Rows, next) {
				t.Errorf("after retry = %+v, %v", m, err)
			}
		})
	}
	t.Run("a failed directory sync after the rename reports the error with the new manifest in place", func(t *testing.T) {
		dir, _, p := recoveryFixture(t, PrivSeams{})
		writeManifestRows(t, dir, old)
		fs := &failFS{t: t, fail: func(o, path string) error {
			if o == "fsync" && strings.HasSuffix(path, privDisplaced) {
				return unix.EIO
			}
			return nil
		}}
		if err := p.record(fs, next); !errors.Is(err, unix.EIO) {
			t.Errorf("record error = %v", err)
		}
		if m, err := p.loadManifest(); err != nil || !slices.Equal(m.Rows, next) {
			t.Errorf("manifest = %+v, %v", m, err)
		}
		if err := p.record(osFS{}, next); err != nil {
			t.Errorf("retry: %v", err)
		}
	})
	t.Run("a temp this process did not create refuses", func(t *testing.T) {
		dir, _, p := recoveryFixture(t, PrivSeams{})
		writeTree(t, dir, map[string]string{".marotte/displaced/" + manifestTempName: "partial"})
		if err := p.record(osFS{}, next); err == nil {
			t.Error("record over a foreign temp succeeded")
		}
		if b, _ := os.ReadFile(displacedPath(dir, manifestTempName)); string(b) != "partial" {
			t.Error("foreign temp changed")
		}
	})
}

func TestReconcile(t *testing.T) {
	t.Run("exact temps removed, other names kept and reported", func(t *testing.T) {
		dir, d, p := recoveryFixture(t, PrivSeams{})
		writeTree(t, dir, map[string]string{
			".marotte/displaced/copy." + txID + ".1": "partial",
			".marotte/displaced/" + manifestTempName: "partial",
			".marotte/displaced/copy.notes":          "mine",
			".marotte/displaced/config.notes":        "mine",
		})
		if err := os.Mkdir(displacedPath(dir, copyTempName(txID, 2)), 0o700); err != nil {
			t.Fatal(err)
		}
		issues := p.recoverPrivate(d, osFS{})
		if exists(displacedPath(dir, copyTempName(txID, 1))) || exists(displacedPath(dir, manifestTempName)) {
			t.Error("a temp is left")
		}
		for _, n := range []string{"copy.notes", "config.notes", copyTempName(txID, 2)} {
			if !exists(displacedPath(dir, n)) {
				t.Errorf("%s removed", n)
			}
			if !hasIssue(issues, ".marotte/displaced/"+n, detailUnknown) {
				t.Errorf("%s not reported: %+v", n, issues)
			}
		}
	})
	t.Run("rowless slot gets a recovery row, an absent slot's row is dropped", func(t *testing.T) {
		dir, d, p := recoveryFixture(t, PrivSeams{})
		writeTree(t, dir, map[string]string{".marotte/displaced/config." + txID + ".2": "B2\n"})
		writeManifestRows(t, dir, []slotRow{rowFor(txID, 1, "B1\n", originInclude)})
		issues := p.recoverPrivate(d, osFS{})
		m, err := p.loadManifest()
		if err != nil {
			t.Fatal(err)
		}
		if len(m.Rows) != 1 || m.Rows[0].Name != slotName(txID, 2) || m.Rows[0].SHA256 != digestOf("B2\n") ||
			m.Rows[0].Size != 3 || m.Rows[0].Origin != originRecovery {
			t.Errorf("rows = %+v", m.Rows)
		}
		if !hasIssue(issues, ".marotte/displaced/"+slotName(txID, 2), detailInterrupted) {
			t.Errorf("issues = %+v", issues)
		}
		// A second start changes nothing.
		before := treeOf(t, filepath.Join(dir, privDirName, privDisplaced))
		p.recoverPrivate(d, osFS{})
		after := treeOf(t, filepath.Join(dir, privDirName, privDisplaced))
		if !mapsEqual(before, after) {
			t.Error("second recovery changed displaced/")
		}
	})
	t.Run("a non-regular slot name is reported unknown and kept", func(t *testing.T) {
		dir, d, p := recoveryFixture(t, PrivSeams{})
		if err := os.Mkdir(displacedPath(dir, slotName(txID, 1)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("../../config", displacedPath(dir, slotName(txID, 2))); err != nil {
			t.Fatal(err)
		}
		issues := p.recoverPrivate(d, osFS{})
		for _, slot := range []int{1, 2} {
			if !hasIssue(issues, ".marotte/displaced/"+slotName(txID, slot), detailUnknown) {
				t.Errorf("slot %d not reported unknown: %+v", slot, issues)
			}
		}
		if m, _ := p.loadManifest(); len(m.Rows) != 0 {
			t.Errorf("rows = %+v", m.Rows)
		}
	})
	t.Run("recovery moves get rows equal to their bytes", func(t *testing.T) {
		dir, d, p := recoveryFixture(t, PrivSeams{})
		writeTree(t, dir, map[string]string{
			".marotte/tx/" + txID + "/config.new": "T\n", ".marotte/tx/" + txID + "/config.out": "B1\n",
		})
		p.recoverPrivate(d, osFS{})
		m, err := p.loadManifest()
		if err != nil {
			t.Fatal(err)
		}
		if got := rowNames(m.Rows); !slices.Equal(got, []string{slotName(txID, 1), slotName(txID, 2)}) {
			t.Fatalf("rows = %v", got)
		}
		for _, r := range m.Rows {
			b, _ := os.ReadFile(displacedPath(dir, r.Name))
			if r.SHA256 != digestOf(string(b)) || r.Size != int64(len(b)) || r.Origin != originRecovery {
				t.Errorf("row %+v does not describe %q", r, b)
			}
		}
	})
}

// TestCorruptManifestSuspendsBackupMutation pins astra design pass 5 item 3: unreadable metadata keeps the
// manifest, every slot, every temp and the pending transaction, and is reported.
func TestCorruptManifestSuspendsBackupMutation(t *testing.T) {
	dir, d, p := recoveryFixture(t, PrivSeams{})
	writeTree(t, dir, map[string]string{
		".marotte/displaced/manifest.json":         `{"rows":[`,
		".marotte/displaced/copy." + txID + ".1":   "partial",
		".marotte/displaced/config." + txID + ".2": "B2\n",
		".marotte/tx/" + txID + "/config.out":      "B3\n",
	})
	before := treeOf(t, filepath.Join(dir, privDirName))
	for range 2 {
		issues := p.recoverPrivate(d, osFS{})
		if !hasIssue(issues, ".marotte/displaced/"+manifestName, detailManifestInvalid) {
			t.Errorf("issues = %+v", issues)
		}
		if !hasIssue(issues, ".marotte/tx/"+txID+"/"+txConfigOut, detailInterrupted) {
			t.Errorf("pending transaction not reported: %+v", issues)
		}
	}
	if after := treeOf(t, filepath.Join(dir, privDirName)); !mapsEqual(before, after) {
		t.Error(".marotte changed under a corrupt manifest")
	}
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}
