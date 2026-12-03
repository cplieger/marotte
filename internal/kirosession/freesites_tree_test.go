//go:build linux && freesitesguard

// Built with -tags freesitesguard until the removal's last direct free site outside trashfs goes; the tag then goes
// and the guard runs in every suite.

package kirosession

import "testing"

func TestFreeSites_OnlyTrashfsFrees(t *testing.T) {
	for _, v := range freeSiteViolations(loadGuarded(t, ".", "../agent")) {
		t.Error(v)
	}
}
