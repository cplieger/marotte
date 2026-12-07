package red

import "os"

func beat(p string) error { return os.WriteFile(p, nil, 0o600) }
