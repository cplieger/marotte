package red

import "os"

func removeAllValue(r *os.Root) func(string) error {
	f := r.RemoveAll
	return f
}
