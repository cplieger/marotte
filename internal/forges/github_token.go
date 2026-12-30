package forges

import (
	"strings"

	"github.com/cplieger/go/core/urlform"
)

// dotcomAPIBase is github.com's API root, the one host the tools engine sends a
// GitHub token to.
const dotcomAPIBase = "https://api.github.com"

// dotcomGitHub is the github.com connection among hs when it addresses
// github.com's own API. The host compares without case, as forgeapi does when
// it picks api.github.com for the connection's own requests.
func dotcomGitHub(hs []readHandle) (readHandle, bool) {
	for i := range hs {
		h := &hs[i]
		api := strings.TrimSuffix(h.apiBase, "/")
		if h.kind == KindGitHub && urlform.EqualASCIIFold(h.host, KindGitHub.defaultHost()) &&
			(api == "" || urlform.EqualASCIIFold(api, dotcomAPIBase)) {
			return *h, true
		}
	}
	return readHandle{}, false
}
