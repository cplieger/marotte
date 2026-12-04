package sshhosts

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// The reasons OpenDir refuses the SSH directory, logged after "ssh hosts disabled: ".
const (
	ReasonRootHomeMismatch = "root_home_mismatch"
	ReasonDirRemote        = "ssh_dir_remote"
	ReasonDirBusy          = "tx_dir_busy"
	ReasonDirUnlockable    = "tx_dir_unlockable"
)

// rootHome is the image's fixed home for uid 0: root's passwd row names it and nothing remaps it.
const rootHome = "/config/home"

// probeHost is the destination of the config dump. The .invalid suffix never resolves (RFC 6761), and -G opens no
// connection anyway.
const probeHost = "marotte-probe.invalid"

// remoteFSTypes are the statfs f_type values of network filesystems, where flock excludes nothing across hosts.
var remoteFSTypes = map[int64]string{
	0x6969:     "nfs",
	0xFE534D42: "smb2",
	0xFF534D42: "cifs",
	0x517B:     "smb",
	0x00C36400: "ceph",
	0x5346414F: "afs",
	0x6B414653: "kafs",
	0x01021997: "9p",
	0x0BD00BD0: "lustre",
	0x47504653: "gpfs",
}

// DirError is a refused SSH directory: Reason is one of the Reason constants or, for a failed config dump, ssh's
// own line.
type DirError struct {
	Reason string
	Detail string
}

func (e *DirError) Error() string {
	if e.Detail == "" {
		return e.Reason
	}
	return e.Reason + ": " + e.Detail
}

// DirSeams replaces the two kernel calls a test cannot make answer otherwise. Nil fields use unix.Fstatfs and
// unix.Flock.
type DirSeams struct {
	Fstatfs func(fd int, st *unix.Statfs_t) error
	Flock   func(fd, how int) error
}

// Dir is the directory ssh reads, opened once and locked for the process lifetime, so a second marotte on the same
// directory object is refused.
type Dir struct {
	f    *os.File
	Path string
}

// Close releases the lock.
func (d *Dir) Close() error { return d.f.Close() }

// OpenDir asks ssh which directory it reads for this uid, requires it to be home's .ssh, opens it and takes the
// one-writer lock. uid is the process uid; home is $HOME. A nil runner is execRunner.
func OpenDir(ctx context.Context, runner Runner, home string, uid int, seams DirSeams) (*Dir, error) {
	if runner == nil {
		runner = execRunner{}
	}
	if seams.Fstatfs == nil {
		seams.Fstatfs = unix.Fstatfs
	}
	if seams.Flock == nil {
		seams.Flock = unix.Flock
	}
	if uid == 0 && filepath.Clean(home) != rootHome {
		return nil, &DirError{Reason: ReasonRootHomeMismatch, Detail: fmt.Sprintf("HOME is %s, root's home is %s", home, rootHome)}
	}
	path, err := sshReadsDir(ctx, runner)
	if err != nil {
		return nil, err
	}
	if want := filepath.Join(home, ".ssh"); filepath.Clean(path) != want {
		return nil, &DirError{Reason: fmt.Sprintf("ssh reads %s but HOME is %s", path, home)}
	}
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &DirError{Reason: "open " + path, Detail: err.Error()}
	}
	if err := checkDirObject(f, seams); err != nil {
		_ = f.Close()
		return nil, err
	}
	return &Dir{f: f, Path: filepath.Clean(path)}, nil
}

// checkDirObject refuses remote storage, takes the lock on f and proves a second open description of the same
// directory cannot take it too.
func checkDirObject(f *os.File, seams DirSeams) error {
	var st unix.Statfs_t
	if err := seams.Fstatfs(int(f.Fd()), &st); err != nil {
		return &DirError{Reason: "statfs " + f.Name(), Detail: err.Error()}
	}
	if name, ok := remoteFSTypes[st.Type]; ok {
		return &DirError{Reason: ReasonDirRemote, Detail: "~/.ssh is on a network filesystem (" + name + "); SSH hosts need single-host local storage"}
	}
	if err := seams.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		if errors.Is(err, unix.EWOULDBLOCK) {
			return &DirError{Reason: ReasonDirBusy, Detail: "another marotte holds " + f.Name()}
		}
		return &DirError{Reason: "lock " + f.Name(), Detail: err.Error()}
	}
	probe, err := os.OpenFile(f.Name(), os.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return &DirError{Reason: "open " + f.Name(), Detail: err.Error()}
	}
	defer func() { _ = probe.Close() }()
	switch err := seams.Flock(int(probe.Fd()), unix.LOCK_EX|unix.LOCK_NB); {
	case err == nil:
		return &DirError{Reason: ReasonDirUnlockable, Detail: "a second lock on " + f.Name() + " was granted"}
	case !errors.Is(err, unix.EWOULDBLOCK):
		return &DirError{Reason: ReasonDirUnlockable, Detail: err.Error()}
	}
	return nil
}

// sshReadsDir is the parent of the first userknownhostsfile in ssh's config dump with no config file read, the
// directory ssh expands ~ to for this uid.
func sshReadsDir(ctx context.Context, runner Runner) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := runner.Run(ctx, &Cmd{Bin: binSSH, Args: []string{"-G", "-F", sshNone, "--", probeHost}})
	if err != nil {
		return "", &DirError{Reason: "ssh -G", Detail: err.Error()}
	}
	if out.Exit != 0 {
		if line := lastLine(out.Stderr); line != "" {
			return "", &DirError{Reason: line}
		}
		return "", &DirError{Reason: fmt.Sprintf("ssh -G exited %d", out.Exit)}
	}
	sc := bufio.NewScanner(bytes.NewReader(out.Stdout))
	for sc.Scan() {
		key, value, _ := strings.Cut(sc.Text(), " ")
		if key != "userknownhostsfile" {
			continue
		}
		first, _, _ := strings.Cut(value, " ")
		if !filepath.IsAbs(first) {
			break
		}
		return filepath.Dir(first), nil
	}
	return "", &DirError{Reason: "ssh -G named no absolute userknownhostsfile"}
}
