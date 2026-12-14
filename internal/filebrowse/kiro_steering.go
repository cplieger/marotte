package filebrowse

import (
	"io/fs"
	"path"
	"strings"
)

// steeringExt is the one extension KAS loads a steering document from.
const steeringExt = ".md"

// AllowKiroSteering grants read-only access to the global steering documents under steeringDir
// (`<KiroHome>/steering`) where the mount policy refuses them, as the /config/home deny-list does:
// a `.md` file at any depth, nothing else, and nothing writable, deletable or listable there,
// because marotte regenerates environment.md and Settings is custom.md's editor. A folder a mount
// admits keeps the mount's access.
func (h *Handler) AllowKiroSteering(steeringDir string) {
	h.allowRead(steeringDir, readOnlyGlobalSteering, kiroSteeringRel)
}

// kiroSteeringRel admits a steering document's path below the folder. The client's
// `isKiroSteeringDoc` mirrors it; testdata/kiro-steering-shapes.json holds both to the same answers.
func kiroSteeringRel(rel string) bool {
	return fs.ValidPath(rel) && strings.HasSuffix(rel, steeringExt) && len(path.Base(rel)) > len(steeringExt)
}
