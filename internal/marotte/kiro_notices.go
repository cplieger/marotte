package marotte

import "github.com/cplieger/marotte/internal/wirenum"

// KiroNoticeSeverity is a Kiro service notice's level.
type KiroNoticeSeverity string

// The notice levels, KAS's INFO, WARNING and CRITICAL.
const (
	KiroNoticeInfo     KiroNoticeSeverity = "info"
	KiroNoticeWarning  KiroNoticeSeverity = "warning"
	KiroNoticeCritical KiroNoticeSeverity = "critical"
)

// Values lists KiroNoticeSeverity's wire members in declaration order.
func (KiroNoticeSeverity) Values() []string {
	return []string{string(KiroNoticeInfo), string(KiroNoticeWarning), string(KiroNoticeCritical)}
}

// KiroNotice is one Kiro service notice (_kiro/inAppNotifications/changed), already bounded and made plain
// single-line text by marotte. LearnMoreURL is an https URL, or absent.
type KiroNotice struct {
	ID           string             `json:"id"`
	Severity     KiroNoticeSeverity `json:"severity"`
	Text         string             `json:"text"`
	LearnMoreURL string             `json:"learn_more_url,omitempty"`
}

// KiroNoticesVersion orders lists that reach a reader by two paths, GET /api/kiro-notices and the kiro_notices
// event, as EngineStatusVersion does: newer is the higher (BootMS, Seq), compared in that order.
type KiroNoticesVersion struct {
	BootMS wirenum.Int64   `json:"boot_ms"`
	Seq    wirenum.Counter `json:"seq"`
}

// KiroNoticesPayload is the kiro_notices event's payload and GET /api/kiro-notices: the whole current list, which
// replaces the one held. Notices is never null; an empty list withdraws every notice.
type KiroNoticesPayload struct {
	Notices []KiroNotice       `json:"notices"`
	Version KiroNoticesVersion `json:"version"`
}
