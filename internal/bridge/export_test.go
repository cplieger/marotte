package bridge

import "testing"

// SetSpawnCheck vets every kiro-cli env an engine starts during t with check.
func SetSpawnCheck(t testing.TB, check func(env []string) error) {
	old := spawnCheck
	spawnCheck = check
	t.Cleanup(func() { spawnCheck = old })
}
