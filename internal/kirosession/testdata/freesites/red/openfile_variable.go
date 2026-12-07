package red

import "os"

func openVar(p string, flag int) (*os.File, error) { return os.OpenFile(p, flag, 0) }
