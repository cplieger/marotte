//go:build linux

package kirosession

import "testing"

func TestFreeSites_OnlyTrashfsFrees(t *testing.T) {
	for _, v := range freeSiteViolations(loadGuarded(t, ".", "../agent")) {
		t.Error(v)
	}
}
