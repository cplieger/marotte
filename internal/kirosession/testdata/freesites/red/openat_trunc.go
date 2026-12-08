package red

import "golang.org/x/sys/unix"

func openatTrunc(dir int) (int, error) {
	return unix.Openat(dir, "x", unix.O_RDONLY|unix.O_TRUNC|unix.O_CLOEXEC, 0)
}
