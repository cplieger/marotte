package server

import (
	"encoding/json"
	"maps"
	"slices"
)

// diagnosticsReport is the part of `kiro-cli diagnostic --format json-pretty` the browser is shown: an allowlist, so a
// member kiro-cli adds later (or a value such as an env var's, the working folder or the CLI path) never reaches it.
type diagnosticsReport struct {
	QDetails struct {
		Version string `json:"version,omitempty"`
		Hash    string `json:"hash,omitempty"`
		Date    string `json:"date,omitempty"`
	} `json:"q-details"`
	SystemInfo struct {
		OS         map[string]diagnosticsOS `json:"os,omitempty"`
		Chip       string                   `json:"chip,omitempty"`
		Memory     string                   `json:"memory,omitempty"`
		TotalCores int                      `json:"total-cores,omitempty"`
	} `json:"system-info"`
	Environment struct {
		InstallMethod string `json:"install-method,omitempty"`
	} `json:"environment"`
	EnvVarNames []string `json:"env-vars"`
	Cloud       struct {
		ExtractedKASVersion []string `json:"extracted-kas-versions,omitempty"`
		RemoteSessions      bool     `json:"remote-sessions-endpoint-configured"`
		CloudConfig         bool     `json:"cloud-config-endpoint-configured"`
	} `json:"cloud"`
}

// diagnosticsOS is one OS entry (kiro-cli keys it by the OS family, "linux" or "macos").
type diagnosticsOS struct {
	KernelVersion string `json:"kernel_version,omitempty"`
	ID            string `json:"id,omitempty"`
	Name          string `json:"name,omitempty"`
	PrettyName    string `json:"pretty_name,omitempty"`
	VersionID     string `json:"version_id,omitempty"`
	Version       string `json:"version,omitempty"`
}

// projectDiagnostics is kiro-cli's diagnostic JSON reduced to diagnosticsReport, indented, with the env vars by name
// only. It fails on output that is not one JSON object of that shape.
func projectDiagnostics(raw []byte) ([]byte, error) {
	var in struct {
		EnvVars map[string]json.RawMessage `json:"env-vars"`
		diagnosticsReport
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	out := in.diagnosticsReport
	out.EnvVarNames = slices.Sorted(maps.Keys(in.EnvVars))
	return json.MarshalIndent(out, "", "  ")
}
