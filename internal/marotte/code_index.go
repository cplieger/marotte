package marotte

// CodeIndexStatusPayload is the payload for type="code_index_status" and one row of GET /api/code-index:
// kiro-cli's latest report on a workspace root's code index (_kiro/codeIntelligence/indexStatus). Build is
// the newest build kiro-cli knows for the root, nil when none ran since the engine started.
type CodeIndexStatusPayload struct {
	Build         *CodeIndexBuild `json:"build,omitempty"`
	WorkspaceRoot string          `json:"workspace_root"`
	Store         CodeIndexStore  `json:"store"`
}

// CodeIndexStore is the saved index. State is kiro-cli's none, ready, stale or unreadable, kept as sent because
// its set is open, or unknown when kiro-cli's replay did not report the folder. Summary counts a ready or stale
// index, and Staleness says why a stale one no longer matches what it was built from: a file changed, its ignore
// rules no longer match (an index that recorded none included) or its indexer changed.
type CodeIndexStore struct {
	Summary   *CodeIndexSummary   `json:"summary,omitempty"`
	Staleness *CodeIndexStaleness `json:"staleness,omitempty"`
	State     string              `json:"state"`
}

// CodeIndexStaleness is why kiro-cli reports a built index stale. Reason is kiro-cli's files-changed,
// other-ignore-rules or indexer-changed, kept as sent because its set is open; Edited, Added and Deleted count the
// files a files-changed index no longer matches.
type CodeIndexStaleness struct {
	Reason  string `json:"reason"`
	Edited  int    `json:"edited,omitempty"`
	Added   int    `json:"added,omitempty"`
	Deleted int    `json:"deleted,omitempty"`
}

// CodeIndexSummary is what a saved index holds.
type CodeIndexSummary struct {
	Files     int `json:"files"`
	Functions int `json:"functions"`
}

// CodeIndexBuild is one index build. State is kiro-cli's queued, running, succeeded, failed or canceled,
// kept as sent. Message is kiro-cli's progress line; Reason and Detail say why a build failed or was canceled.
type CodeIndexBuild struct {
	BuildID string `json:"build_id"`
	State   string `json:"state"`
	Message string `json:"message,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Detail  string `json:"detail,omitempty"`
}

// ToolCodeIndex is a code_index_explore call's `_meta.kiro.codeIndex`: the answer's Outcome and each queried
// folder's. Outcome is kiro-cli's answered, building, buildFailed, queryFailed or unavailable, kept as sent because
// its set is open; a build-progress frame carries Folders' builds alone.
type ToolCodeIndex struct {
	Outcome string                `json:"outcome,omitempty"`
	Folders []ToolCodeIndexFolder `json:"folders,omitempty"`
}

// ToolCodeIndexFolder is one queried workspace folder: its Outcome, its saved index (Store, on an answered
// folder) and its newest build.
type ToolCodeIndexFolder struct {
	Store         *CodeIndexStore `json:"store,omitempty"`
	Build         *CodeIndexBuild `json:"build,omitempty"`
	WorkspaceRoot string          `json:"workspace_root"`
	Outcome       string          `json:"outcome,omitempty"`
}

// CodeIndexView is GET /api/code-index: Root is the workspace root Build and Cancel act on, and Statuses
// is the latest status of every root kiro-cli reported, sorted by root.
type CodeIndexView struct {
	Root     string                   `json:"root"`
	Statuses []CodeIndexStatusPayload `json:"statuses"`
}
