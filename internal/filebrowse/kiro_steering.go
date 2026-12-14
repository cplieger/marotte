package filebrowse

import (
	"io/fs"
	"path"
	"strings"
)

// steeringExt is the one extension KAS loads a steering document from.
const steeringExt = ".md"

// AllowKiroSteering grants read-only access to the global steering documents under steeringDir
// (`<KiroHome>/steering`), which the /config/home deny-list otherwise blocks: a `.md` file at any
// depth, nothing else. Nothing there is writable, deletable or listable, because marotte regenerates
// environment.md and Settings is custom.md's editor.
func (h *Handler) AllowKiroSteering(steeringDir string) {
	h.allowRead(steeringDir, kiroSteeringRel)
}

// kiroSteeringRel admits a steering document's path below the folder. The client's
// `isKiroSteeringDoc` mirrors it; testdata/kiro-steering-shapes.json holds both to the same answers.
func kiroSteeringRel(rel string) bool {
	return fs.ValidPath(rel) && strings.HasSuffix(rel, steeringExt) && len(path.Base(rel)) > len(steeringExt)
}
