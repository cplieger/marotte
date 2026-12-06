package marotte

import "slices"

// ColdCatalogPin reports whether a Model select's choices are KAS's cold-catalog pin: while its model catalog is still
// empty, KAS sends the session's saved model as the one choice, equal to currentValue. Every Model select KAS builds
// before the catalog loads has this shape, on session/new and session/load alike. Such a select names the current
// model only, never the catalog, the served set or the effort tiers.
func ColdCatalogPin(current string, choices []string) bool {
	return current != "" && len(choices) == 1 && choices[0] == current
}

// ApplyServedModels records the entitlement ids the session advertised, UNFILTERED,
// and reports whether the chat changed. Empty input means the backend supplied no
// catalog and preserves what the chat already holds, so a model the account can
// still run is never refused because one read came back silent.
//
// The DISPLAY catalog is deliberately not here: it is workspace-wide, it lives
// once in agent.catalog, and copying it onto every chat is what made /api/chats
// 1.25 MiB (see TestChat_PersistsNoWorkspaceCatalog).
func ApplyServedModels(c *Chat, unfiltered []SessionModel) bool {
	if len(unfiltered) == 0 {
		return false
	}
	served := make([]string, 0, len(unfiltered))
	for i := range unfiltered {
		if unfiltered[i].ID == "" {
			continue
		}
		served = append(served, unfiltered[i].ID)
	}
	if slices.Equal(c.ServedModelIDs, served) {
		return false
	}
	c.ServedModelIDs = served
	return true
}
