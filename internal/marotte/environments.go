package marotte

import "github.com/cplieger/marotte/internal/wirenum"

// Environment availability, KAS's _kiro/environment/changed availability.
const (
	EnvironmentsAvailable   = "available"
	EnvironmentsUnavailable = "unavailable"
)

// EnvironmentsView is GET /api/environments and the environments_changed payload: the signed-in account's persistent
// Kiro sandboxes as KAS last pushed them. Boot names the marotte process and Seq counts its pushes, so a reader keeps
// the view with the newer pair. Unavailable carries KAS's reason (loading, signedOut, turnedOff, notPermitted, ...)
// and message, and no sandboxes.
type EnvironmentsView struct {
	Boot         string               `json:"boot"`
	Availability string               `json:"availability"`
	Reason       string               `json:"reason,omitempty"`
	Message      string               `json:"message,omitempty"`
	Sandboxes    []EnvironmentSandbox `json:"sandboxes"`
	Seq          wirenum.Counter      `json:"seq"`
}

// EnvironmentSandbox is one persistent sandbox. Status is KAS's open set (RUNNING, STOPPED, PENDING, ...).
type EnvironmentSandbox struct {
	ID                 string      `json:"id"`
	DisplayName        string      `json:"display_name"`
	Status             string      `json:"status"`
	CreatedAt          string      `json:"created_at"`
	LifecycleType      string      `json:"lifecycle_type,omitempty"`
	IdleTimeoutMinutes wirenum.Int `json:"idle_timeout_minutes,omitempty"`
}

// EnvironmentCreateRequest is POST /api/environments; KAS validates every field.
type EnvironmentCreateRequest struct {
	IdleTimeoutMinutes *wirenum.Int `json:"idle_timeout_minutes,omitempty"`
	ExtraVolumeSizeGiB *wirenum.Int `json:"extra_volume_size_gib,omitempty"`
	DisplayName        string       `json:"display_name"`
}

// EnvironmentUpdateRequest is PATCH /api/environments/{id}; an absent field is unchanged.
type EnvironmentUpdateRequest struct {
	DisplayName        *string      `json:"display_name,omitempty"`
	IdleTimeoutMinutes *wirenum.Int `json:"idle_timeout_minutes,omitempty"`
}

// EnvironmentNetwork is GET /api/environments/{id}/network: the sandbox's egress as KAS reads it. NetworkAccess is
// open_internet, common_dependencies or integrations_only, empty when the service named none.
type EnvironmentNetwork struct {
	NetworkAccess string   `json:"network_access,omitempty"`
	VPC           string   `json:"vpc,omitempty"`
	CustomDomains []string `json:"custom_domains"`
}
