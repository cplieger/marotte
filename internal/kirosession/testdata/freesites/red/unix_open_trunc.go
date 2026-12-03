package red

import "golang.org/x/sys/unix"

func openTrunc(p string) (int, error) { return unix.Open(p, unix.O_RDONLY|unix.O_TRUNC, 0) }
