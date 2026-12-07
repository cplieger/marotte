package red

import "github.com/cplieger/marotte/internal/kirosession/testdata/freesites/helper"

func viaHelper(p string) error { return helper.Remove(p) }
