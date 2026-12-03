package red

import "golang.org/x/sys/unix"

func apply(f func(int, string, int) error) error { return f(0, "x", 0) }

func unlinkValue() error { return apply(unix.Unlinkat) }
