package red

import "os"

func link(a, b string) error { return os.Link(a, b) }
