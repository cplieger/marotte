package red

import "golang.org/x/sys/unix"

func rename(a, b string) error { return unix.Rename(a, b) }
