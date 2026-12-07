package red

import "golang.org/x/sys/unix"

func creat(p string) (int, error) { return unix.Creat(p, 0o600) }
