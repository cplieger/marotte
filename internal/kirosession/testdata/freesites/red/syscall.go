package red

import "syscall"

func unlink(p string) error { return syscall.Unlink(p) }
