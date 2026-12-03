//go:build !linux

package kirosession

import "golang.org/x/sys/unix"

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
