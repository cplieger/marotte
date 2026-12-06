package green

import (
	"encoding/json"
	"io/fs"
	"os"

	"golang.org/x/sys/unix"
)

const rdonly = os.O_RDONLY

func readAll(p string, v any) error {
	f, err := os.OpenFile(p, rdonly, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	var _ fs.File = f
	dec := json.NewDecoder(f)
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return fs.ErrInvalid
	}
	return nil
}

func openDir(dir int) (int, error) {
	return unix.Openat(dir, "x", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
}

func openPath(dir int) (int, error) {
	return unix.Openat2(dir, "x", &unix.OpenHow{Flags: unix.O_RDONLY | unix.O_PATH})
}

func now() (unix.Timespec, error) {
	var ts unix.Timespec
	err := unix.ClockGettime(unix.CLOCK_BOOTTIME, &ts)
	return ts, err
}

func stat(dir int) error {
	var st unix.Stat_t
	if err := unix.Fstatat(dir, "x", &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	_, err := os.ReadDir(".")
	return err
}
