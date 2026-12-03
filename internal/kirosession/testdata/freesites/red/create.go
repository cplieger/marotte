package red

import "os"

func create(p string) (*os.File, error) { return os.Create(p) }
