//go:build !linux

package kirosession

import (
	"fmt"
	"time"

	"golang.org/x/sys/unix"
)

func openDirFd(parentFd int, name string) (int, error) {
	return unix.Openat(parentFd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
}

// mountID falls back to st_dev, which cannot tell a same-device bind mount from its source.
func mountID(fd int) (uint64, error) {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return 0, err
	}
	return uint64(st.Dev), nil //nolint:gosec // st_dev is a device number, never negative.
}

// renameNoReplace answers ENOSYS: without RENAME_NOREPLACE no rename here is safe against KAS re-creating a name.
func renameNoReplace(int, string, int, string) error { return unix.ENOSYS }

// lockScope answers ErrUnproven: without statx mount ids and mountinfo no mount here is proven local.
func lockScope(d *Dir) error {
	_, err := localType(d)
	return err
}

func localType(*Dir) (string, error) {
	return "", fmt.Errorf("%w: no mount evidence on this platform", ErrUnproven)
}

var processStart = time.Now()

// bootTime is the monotonic time since process start; nothing is removed here, so only its order matters.
func bootTime() time.Duration { return time.Since(processStart) }

// birthTime answers 0: nothing is removed on this platform.
func birthTime(*Dir, string) (int64, error) { return 0, nil }

// bootIdentity answers one id per process: nothing is removed on this platform.
func bootIdentity() (string, error) { return "process", nil }
