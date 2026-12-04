package kirosession

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// statx, fstatfs and mountinfoPath are seams so a test can drop the mount id bit or place a folder on another
// filesystem type where mount(2) is refused.
var (
	statx         = unix.Statx
	fstatfs       = unix.Fstatfs
	mountinfoPath = "/proc/self/mountinfo"
)

// localTypes maps each allow-listed mountinfo filesystem type to its statfs(2) magic (ZFS has no unix constant).
var localTypes = map[string]int64{
	"ext4":    unix.EXT4_SUPER_MAGIC,
	"xfs":     unix.XFS_SUPER_MAGIC,
	"btrfs":   unix.BTRFS_SUPER_MAGIC,
	"zfs":     0x2fc12fc1,
	typeTmpfs: unix.TMPFS_MAGIC,
	"f2fs":    unix.F2FS_SUPER_MAGIC,
}

// lockScope answers nil only when d's statfs magic and its mount's mountinfo type are both allow-listed and
// agree. A 9P export can pass the underlying ext4 magic through (diod.conf(5) statfs_passthru), so the magic
// alone proves nothing; mountinfo (proc_pid_mountinfo(5)) names the mount's own type.
func lockScope(d *Dir) error {
	_, err := localType(d)
	return err
}

// localType answers the mountinfo type of d's mount once lockScope's two facts prove it local.
func localType(d *Dir) (string, error) {
	fd := d.fd
	var sf unix.Statfs_t
	if err := fstatfs(fd, &sf); err != nil {
		return "", fmt.Errorf("%w: fstatfs: %w", ErrUnproven, err)
	}
	mnt, err := mountID(fd)
	if err != nil {
		return "", err
	}
	typ, err := mountType(mnt)
	if err != nil {
		return "", err
	}
	magic, ok := localTypes[typ]
	if !ok {
		return "", fmt.Errorf("%w: filesystem type %q", ErrUnproven, typ)
	}
	if int64(sf.Type) != magic { //nolint:unconvert // Statfs_t.Type's width differs between architectures.
		return "", fmt.Errorf("%w: mount type %q with statfs magic %#x", ErrUnproven, typ, sf.Type)
	}
	return typ, nil
}

// mountType reads mnt's filesystem type, the first field after the " - " separator of its mountinfo line.
func mountType(mnt uint64) (string, error) {
	f, err := os.Open(mountinfoPath)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrUnproven, err)
	}
	defer func() { _ = f.Close() }()
	want := strconv.FormatUint(mnt, 10)
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) == 0 || fields[0] != want {
			continue
		}
		for i, field := range fields {
			if field == "-" && i+1 < len(fields) {
				return fields[i+1], nil
			}
		}
		return "", fmt.Errorf("%w: malformed mountinfo line for mount %d", ErrUnproven, mnt)
	}
	if err := sc.Err(); err != nil {
		return "", fmt.Errorf("%w: %w", ErrUnproven, err)
	}
	return "", fmt.Errorf("%w: mount %d is not in mountinfo", ErrUnproven, mnt)
}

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
// A kernel that does not fill it leaves the mask bit clear and the id zero, which would make every descriptor
// look like one mount, so a clear bit is ErrUnproven.
func mountID(fd int) (uint64, error) {
	var st unix.Statx_t
	if err := statx(fd, "", unix.AT_EMPTY_PATH, unix.STATX_MNT_ID, &st); err != nil {
		return 0, fmt.Errorf("%w: statx: %w", ErrUnproven, err)
	}
	if st.Mask&unix.STATX_MNT_ID == 0 {
		return 0, fmt.Errorf("%w: statx did not report a mount id", ErrUnproven)
	}
	return st.Mnt_id, nil
}

func renameNoReplace(fromFd int, fromName string, toFd int, toName string) error {
	return unix.Renameat2(fromFd, fromName, toFd, toName, unix.RENAME_NOREPLACE)
}

// bootTime is CLOCK_BOOTTIME, which counts suspend and never steps with the wall.
func bootTime() time.Duration {
	var ts unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_BOOTTIME, &ts); err != nil {
		panic(fmt.Sprintf("clock_gettime(CLOCK_BOOTTIME): %v", err))
	}
	return time.Duration(ts.Nano())
}

// birthTime is statx(2)'s btime in nanoseconds, 0 where the filesystem does not report one.
func birthTime(dir *Dir, name string) (int64, error) {
	var st unix.Statx_t
	if err := statx(dir.fd, name, unix.AT_SYMLINK_NOFOLLOW, unix.STATX_BTIME, &st); err != nil {
		return 0, err
	}
	if st.Mask&unix.STATX_BTIME == 0 {
		return 0, nil
	}
	return st.Btime.Sec*int64(time.Second) + int64(st.Btime.Nsec), nil
}

// bootIdentity is /proc/sys/kernel/random/boot_id, which changes at every boot (random(4)).
func bootIdentity() (string, error) {
	b, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", err
	}
	id := strings.TrimSpace(string(b))
	if id == "" {
		return "", fmt.Errorf("%w: an empty boot id", ErrUnproven)
	}
	return id, nil
}
