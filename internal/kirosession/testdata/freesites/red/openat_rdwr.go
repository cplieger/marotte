package red

import "golang.org/x/sys/unix"

func pwrite(dir int, b []byte) error {
	fd, err := unix.Openat(dir, "x", unix.O_RDWR, 0)
	if err != nil {
		return err
	}
	_, err = unix.Pwrite(fd, b, 0)
	return err
}
