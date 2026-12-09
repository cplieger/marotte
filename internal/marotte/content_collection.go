package marotte

// ContentCollection is the engine's content-collection value. Enabled decides whether AWS may use model requests for
// service improvement; OptIn only sets the isContentCollectionOptIn attribute on kiro-cli's usage telemetry.
type ContentCollection struct {
	Enabled bool
	OptIn   bool
}

// ContentCollectionSettingsParams builds MethodContentCollectionSettingsChanged's params, the same object initialize
// carries as settings.contentCollection. Both members are always sent: KAS keeps its prior opt-in when the member is
// absent, so only an explicit false withdraws an earlier true.
func ContentCollectionSettingsParams(c ContentCollection) map[string]any {
	return map[string]any{"contentCollection": map[string]any{"enabled": c.Enabled, "isContentCollectionOptIn": c.OptIn}}
}
