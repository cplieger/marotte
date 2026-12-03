package red

import "golang.org/x/sys/unix"

func openat2Write(dir int) (int, error) {
	return unix.Openat2(dir, "x", &unix.OpenHow{Flags: unix.O_WRONLY})
}
