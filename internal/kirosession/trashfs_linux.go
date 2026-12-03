package kirosession

import (
	"errors"

	"golang.org/x/sys/unix"
)

// openDirFd opens parentFd/name as a directory crossing no symlink or mount where openat2(2) exists (Linux 5.6+),
// else with O_NOFOLLOW, leaving the mount check to the caller's mount id comparison.
func openDirFd(parentFd int, name string) (int, error) {
	fd, err := unix.Openat2(parentFd, name, &unix.OpenHow{
		Flags:   unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV | unix.RESOLVE_NO_MAGICLINKS,
	})
	if errors.Is(err, unix.ENOSYS) {
		return unix.Openat(parentFd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	}
	return fd, err
}

// mountID is statx(2)'s mount id, which tells a same-device bind mount from its source where st_dev cannot.
func mountID(fd int) (uint64, error) {
	var st unix.Statx_t
	if err := unix.Statx(fd, "", unix.AT_EMPTY_PATH, unix.STATX_MNT_ID, &st); err != nil {
		return 0, err
	}
	return st.Mnt_id, nil
}

func renameNoReplace(fromFd int, fromName string, toFd int, toName string) error {
	return unix.Renameat2(fromFd, fromName, toFd, toName, unix.RENAME_NOREPLACE)
}
