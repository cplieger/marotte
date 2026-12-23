package sshhosts

import (
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// plantSlot writes displaced/<slot> with body and, when origin is not empty, records its row.
func plantSlot(t *testing.T, s *Service, dir string, slot int, body, origin string) string {
	t.Helper()
	name := slotName(txID, slot)
	writeFile(t, displacedPath(dir, name), body, 0o600)
	if origin == "" {
		return name
	}
	m, err := s.priv.loadManifest()
	if err != nil {
		t.Fatal(err)
	}
	rows := append(m.Rows, newRow(txID, slot, digestOf(body), int64(len(body)), origin))
	if err := s.priv.record(osFS{}, rows); err != nil {
		t.Fatal(err)
	}
	return name
}

func backupPath(name string) string { return privDirName + "/" + privDisplaced + "/" + name }

// listUntil lists until the backup at path reaches state or the deadline passes, and returns the last View.
func listUntil(t *testing.T, s *Service, path string, state BackupState) View {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		v, err := s.list(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(v.Backups, func(b Backup) bool { return b.Path == path })
		if (i >= 0 && v.Backups[i].State == state) || time.Now().After(deadline) {
			return v
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func hasProblem(v View, code ProblemCode, subject string) bool {
	return slices.ContainsFunc(v.Problems, func(p Problem) bool { return p.Code == code && p.Subject == subject })
}

func TestBackupInventory(t *testing.T) {
	t.Parallel()
	t.Run("healthy slot listed verified with no problem", func(t *testing.T) {
		t.Parallel()
		s, dir := newTestService(t, Config{})
		name := plantSlot(t, s, dir, 1, "# B0\n", originInclude)
		v := listUntil(t, s, backupPath(name), BackupVerified)
		want := Backup{Path: backupPath(name), Size: 5, Observed: 5, Origin: originInclude, State: BackupVerified}
		if !slices.Contains(v.Backups, want) {
			t.Errorf("backups = %+v, want %+v", v.Backups, want)
		}
		if hasProblem(v, ProblemConfigBackup, backupPath(name)) {
			t.Errorf("problems = %+v, want no config_backup", v.Problems)
		}
	})
	t.Run("config text equal to the slot under a changed Include context stays verified", func(t *testing.T) {
		t.Parallel()
		s, dir := newTestService(t, Config{})
		body := "Host a\n  HostName 10.0.0.1\n"
		name := plantSlot(t, s, dir, 1, body, originInclude)
		writeFile(t, filepath.Join(dir, "config"), "Include config.d/*.conf\n\n"+body, 0o600)
		writeFile(t, filepath.Join(dir, "config.d", "00-other.conf"), "Host b\n", 0o600)
		v := listUntil(t, s, backupPath(name), BackupVerified)
		if i := slices.IndexFunc(v.Backups, func(b Backup) bool { return b.Path == backupPath(name) }); i < 0 || v.Backups[i].State != BackupVerified {
			t.Errorf("backups = %+v, want %s verified", v.Backups, name)
		}
	})
	t.Run("different content of the same size differs", func(t *testing.T) {
		t.Parallel()
		s, dir := newTestService(t, Config{})
		name := plantSlot(t, s, dir, 1, "# B0\n", originInclude)
		writeFile(t, displacedPath(dir, name), "# B9\n", 0o600)
		v := listUntil(t, s, backupPath(name), BackupDiffers)
		want := Backup{Path: backupPath(name), Size: 5, Observed: 5, Origin: originInclude, State: BackupDiffers}
		if !slices.Contains(v.Backups, want) {
			t.Errorf("backups = %+v, want %+v", v.Backups, want)
		}
		if !hasProblem(v, ProblemConfigBackup, backupPath(name)) {
			t.Errorf("problems = %+v, want config_backup %s", v.Problems, backupPath(name))
		}
	})
	t.Run("another size differs with the observed size", func(t *testing.T) {
		t.Parallel()
		s, dir := newTestService(t, Config{})
		name := plantSlot(t, s, dir, 1, "# B0\n", originInclude)
		writeFile(t, displacedPath(dir, name), "# B0\nHost late\n", 0o600)
		v, err := s.list(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		want := Backup{Path: backupPath(name), Size: 5, Observed: 15, Origin: originInclude, State: BackupDiffers}
		if !slices.Contains(v.Backups, want) {
			t.Errorf("backups = %+v, want %+v", v.Backups, want)
		}
	})
	t.Run("recovered baseline keeps its origin", func(t *testing.T) {
		t.Parallel()
		s, dir := newTestService(t, Config{})
		name := plantSlot(t, s, dir, 1, "# B0\n", originRecovery)
		v := listUntil(t, s, backupPath(name), BackupVerified)
		want := Backup{Path: backupPath(name), Size: 5, Observed: 5, Origin: originRecovery, State: BackupVerified}
		if !slices.Contains(v.Backups, want) {
			t.Errorf("backups = %+v, want %+v", v.Backups, want)
		}
	})
	t.Run("rowless slot unrecorded and include_interrupted", func(t *testing.T) {
		t.Parallel()
		s, dir := newTestService(t, Config{})
		name := plantSlot(t, s, dir, 1, "# B0\n", "")
		v, err := s.list(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		want := Backup{Path: backupPath(name), Observed: 5, State: BackupUnrecorded}
		if !slices.Contains(v.Backups, want) {
			t.Errorf("backups = %+v, want %+v", v.Backups, want)
		}
		if !slices.Contains(v.Problems, Problem{Code: ProblemRecoveryNeeded, Subject: backupPath(name), Detail: "include_interrupted"}) {
			t.Errorf("problems = %+v, want recovery_needed include_interrupted", v.Problems)
		}
	})
	t.Run("slot name that is not a regular file is unknown", func(t *testing.T) {
		t.Parallel()
		s, dir := newTestService(t, Config{})
		name := slotName(txID, 1)
		if err := os.MkdirAll(displacedPath(dir, name), 0o700); err != nil {
			t.Fatal(err)
		}
		v, err := s.list(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(v.Problems, Problem{Code: ProblemRecoveryNeeded, Subject: backupPath(name), Detail: "unknown"}) {
			t.Errorf("problems = %+v, want recovery_needed unknown", v.Problems)
		}
		if slices.ContainsFunc(v.Backups, func(b Backup) bool { return b.Path == backupPath(name) }) {
			t.Errorf("backups = %+v, want no entry for a directory", v.Backups)
		}
	})
	t.Run("row whose slot the person deleted is omitted", func(t *testing.T) {
		t.Parallel()
		s, dir := newTestService(t, Config{})
		name := plantSlot(t, s, dir, 1, "# B0\n", originInclude)
		if err := os.Remove(displacedPath(dir, name)); err != nil {
			t.Fatal(err)
		}
		v, err := s.list(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if len(v.Backups) != 0 || hasProblem(v, ProblemConfigBackup, backupPath(name)) {
			t.Errorf("backups = %+v, problems = %+v, want neither", v.Backups, v.Problems)
		}
	})
}

// TestBackupVerifiedOutsideLock holds one slot's verification and shows a Save completing meanwhile, the GETs
// answering pending and sharing the one job.
func TestBackupVerifiedOutsideLock(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	var started atomic.Int32
	s, dir := newTestService(t, Config{beforeVerify: func(string) {
		started.Add(1)
		<-release
	}})
	plantKeyFiles(t, dir, "web1_ed25519")
	writeFile(t, filepath.Join(dir, "config"), includeLine+"\n\n", 0o600)
	name := plantSlot(t, s, dir, 1, "# B0\n", originInclude)
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			v, err := s.list(t.Context())
			if err != nil {
				t.Error(err)
				return
			}
			if i := slices.IndexFunc(v.Backups, func(b Backup) bool { return b.Path == backupPath(name) }); i < 0 || v.Backups[i].State != BackupPending {
				t.Errorf("backups = %+v, want %s pending", v.Backups, name)
			}
		})
	}
	wg.Wait()
	done := make(chan error, 1)
	go func() {
		_, err := s.SaveHost(t.Context(), web1())
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("save while a backup is verified: %v", err)
		}
	case <-time.After(10 * time.Second):
		close(release)
		t.Fatal("save waited for a backup's verification")
	}
	close(release)
	listUntil(t, s, backupPath(name), BackupVerified)
	if n := started.Load(); n != 1 {
		t.Errorf("verification jobs started = %d, want 1 shared job", n)
	}
}

// TestBackupChangingWhileVerified grows a slot while its job reads it: the job keeps it pending, and the next
// GET sees the new size.
func TestBackupChangingWhileVerified(t *testing.T) {
	t.Parallel()
	var dir string
	var once sync.Once
	s, d := newTestService(t, Config{beforeVerify: func(name string) {
		once.Do(func() {
			f, err := os.OpenFile(displacedPath(dir, name), os.O_WRONLY|os.O_APPEND, 0)
			if err == nil {
				_, _ = f.WriteString("Host late\n")
				_ = f.Close()
			}
		})
	}})
	dir = d
	name := plantSlot(t, s, dir, 1, "# B0\n", originInclude)
	v := listUntil(t, s, backupPath(name), BackupDiffers)
	want := Backup{Path: backupPath(name), Size: 5, Observed: 15, Origin: originInclude, State: BackupDiffers}
	if !slices.Contains(v.Backups, want) {
		t.Errorf("backups = %+v, want %+v", v.Backups, want)
	}
}
