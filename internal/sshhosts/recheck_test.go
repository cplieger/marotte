package sshhosts

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestSnapshotChangedDuringCheck pins the re-check before a publication: a change to the walked closure between
// the walk and the publish (an edited included file, a new config.d/00-new.conf, a removed match, a chmod that
// keeps bytes, inode, size and mtime) answers config_changed_during_check naming the file, and marotte.conf is
// left byte-identical, for Save and for Remove.
func TestSnapshotChangedDuringCheck(t *testing.T) {
	t.Parallel()
	cases := []struct {
		change func(t *testing.T, dir string)
		file   string
		name   string
	}{
		{
			name: "edited included file",
			change: func(t *testing.T, dir string) {
				t.Helper()
				writeFile(t, filepath.Join(dir, "config.d", "10-a.conf"), "Host other\n  User y\n", 0o600)
			},
			file: "config.d/10-a.conf",
		},
		{
			name: "new included file",
			change: func(t *testing.T, dir string) {
				t.Helper()
				writeFile(t, filepath.Join(dir, "config.d", "00-new.conf"), "Host web1\n  User other\n", 0o600)
			},
			file: "config.d/00-new.conf",
		},
		{
			name: "removed match",
			change: func(t *testing.T, dir string) {
				t.Helper()
				if err := os.Remove(filepath.Join(dir, "config.d", "10-a.conf")); err != nil {
					t.Fatal(err)
				}
			},
			file: "config.d/10-a.conf",
		},
		{
			name: "chmod only",
			change: func(t *testing.T, dir string) {
				t.Helper()
				p := filepath.Join(dir, "config.d", "10-a.conf")
				fi, err := os.Stat(p)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(p, 0o640); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(p, time.Time{}, fi.ModTime()); err != nil {
					t.Fatal(err)
				}
			},
			file: "config.d/10-a.conf",
		},
	}
	ops := []struct {
		run  func(t *testing.T, s *Service) error
		name string
	}{
		{name: "save", run: func(t *testing.T, s *Service) error {
			t.Helper()
			_, err := s.SaveHost(t.Context(), web1())
			return err
		}},
		{name: "remove", run: func(t *testing.T, s *Service) error {
			t.Helper()
			return s.removeHost(t.Context(), "web0", revisionOf(t, s, "web0"))
		}},
	}
	for _, op := range ops {
		for _, tc := range cases {
			t.Run(op.name+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				var armed bool
				var dir string
				s, d := newTestService(t, Config{beforeRecheck: func() {
					if armed {
						armed = false
						tc.change(t, dir)
					}
				}})
				dir = d
				plantKeyFiles(t, dir, "web1_ed25519")
				writeFile(t, filepath.Join(dir, configName), includeLine+"\n", 0o600)
				writeFile(t, filepath.Join(dir, "config.d", "10-a.conf"), "Host other\n  User x\n", 0o600)
				saveHosts(t, s, "web0")
				managed := filepath.Join(dir, managedName)
				before := readFile(t, managed)
				armed = true
				err := op.run(t, s)
				if !errors.Is(err, errChangedDuringCheck) {
					t.Fatalf("err = %v, want %v", err, errChangedDuringCheck)
				}
				if got := refusalBody(errChangedDuringCheck, ReasonConfigChangedDuringCheck, err).File; got != tc.file {
					t.Errorf("file = %q, want %q", got, tc.file)
				}
				if got := readFile(t, managed); got != before {
					t.Errorf("marotte.conf changed:\n%s\nwant\n%s", got, before)
				}
			})
		}
	}
}

// TestSSHDirMoved pins the re-check's first step: when the pathname ~/.ssh names another directory than the one
// marotte holds open, a Save or Remove answers ssh_dir_moved and writes nothing to either directory.
func TestSSHDirMoved(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"save", "remove"} {
		t.Run(op, func(t *testing.T) {
			t.Parallel()
			var armed bool
			var dir string
			s, d := newTestService(t, Config{beforeRecheck: func() {
				if !armed {
					return
				}
				armed = false
				if err := os.Rename(dir, dir+".held"); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}})
			dir = d
			plantKeyFiles(t, dir, "web1_ed25519")
			writeFile(t, filepath.Join(dir, configName), includeLine+"\n", 0o600)
			saveHosts(t, s, "web0")
			before := readFile(t, filepath.Join(dir, managedName))
			rev := revisionOf(t, s, "web0")
			armed = true
			var err error
			if op == "save" {
				_, err = s.SaveHost(t.Context(), web1())
			} else {
				err = s.removeHost(t.Context(), "web0", rev)
			}
			if !errors.Is(err, errSSHDirMoved) {
				t.Fatalf("err = %v, want %v", err, errSSHDirMoved)
			}
			if got := readFile(t, filepath.Join(dir+".held", managedName)); got != before {
				t.Errorf("held marotte.conf changed:\n%s\nwant\n%s", got, before)
			}
			entries, rerr := os.ReadDir(dir)
			if rerr != nil {
				t.Fatal(rerr)
			}
			if len(entries) != 0 {
				t.Errorf("the new ~/.ssh gained %d entries", len(entries))
			}
		})
	}
}

// TestRecheckBeforeIncludeWrite pins the re-check between marotte.conf's publication and the Include write: a file
// changed in that window stops the Save with step published, config left byte-identical.
func TestRecheckBeforeIncludeWrite(t *testing.T) {
	t.Parallel()
	var calls int
	var dir string
	s, d := newTestService(t, Config{beforeRecheck: func() {
		calls++
		if calls == 2 {
			writeFile(t, filepath.Join(dir, "config.d", "10-a.conf"), "Host other\n  User y\n", 0o600)
		}
	}})
	dir = d
	plantKeyFiles(t, dir, "web1_ed25519")
	const config = "Host borgcube\n  User root\n"
	writeFile(t, filepath.Join(dir, configName), config, 0o600)
	writeFile(t, filepath.Join(dir, "config.d", "10-a.conf"), "Host other\n  User x\n", 0o600)
	_, err := s.SaveHost(t.Context(), web1())
	if !errors.Is(err, errChangedDuringCheck) {
		t.Fatalf("err = %v, want %v", err, errChangedDuringCheck)
	}
	body := refusalBody(errChangedDuringCheck, ReasonConfigChangedDuringCheck, err)
	if body.File != "config.d/10-a.conf" || body.Step != stepPublished {
		t.Errorf("file, step = %q, %q, want config.d/10-a.conf, %q", body.File, body.Step, stepPublished)
	}
	if got := readFile(t, filepath.Join(dir, configName)); got != config {
		t.Errorf("config changed:\n%s", got)
	}
}
