package red

import "os"

func root(p string) (*os.Root, error) { return os.OpenRoot(p) }
