package red

import (
	"encoding/json"
	"os"
)

func encode(f *os.File, v any) error { return json.NewEncoder(f).Encode(v) }
