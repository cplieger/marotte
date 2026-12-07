package red

import "os/exec"

func rm(p string) error { return exec.Command("rm", "-rf", p).Run() }
