package marotte

import "time"

// ConfigStanding is one non-active item of the workspace's composed configuration. Key is the Docs row's Path for a
// file-backed item (steering, skill, agent, workflow) and the server name for an MCP server; an item with neither
// has no row to join. Kind is kiro-cli's reason (`displaced`, `disabled`), kept as it came.
type ConfigStanding struct {
	Type          string `json:"type"`
	Key           string `json:"key"`
	Kind          string `json:"kind"`
	DecidedBy     string `json:"decided_by"`
	DecidedByName string `json:"decided_by_name"`
	Compose       string `json:"compose,omitempty"`
	Setting       string `json:"setting,omitempty"`
}

// AgentLoadError is the last load error kiro-cli reported for an agent file.
type AgentLoadError struct {
	At         time.Time `json:"at"`
	ReasonCode string    `json:"reason_code"`
	Error      string    `json:"error"`
}

// LoadedFiles is which skill and agent files kiro-cli loaded at its last workspace read. Keys are Docs row Paths;
// Scope is the doc key of the .kiro tree the read asked about, so a row under Scope missing from Keys was not
// loaded. ReadAt is when the read was issued: a file written after it is not yet judged.
type LoadedFiles struct {
	ReadAt time.Time `json:"read_at"`
	Scope  string    `json:"scope"`
	Keys   []string  `json:"keys"`
}

// ConfigStandingResponse is GET /api/config/standing's answer. LoadErrors is keyed by the Docs row's Path, and is
// shown whether or not the row also has a standing. Loaded is absent until a workspace read has decoded.
type ConfigStandingResponse struct {
	LoadErrors map[string]AgentLoadError `json:"load_errors"`
	Loaded     *LoadedFiles              `json:"loaded,omitempty"`
	Standing   []ConfigStanding          `json:"standing"`
}
