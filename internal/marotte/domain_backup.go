package marotte

// ChatBackups is how the backups of the chats stand.
type ChatBackups struct {
	// Last is the newest good one, absent when there is none.
	Last *ChatBackup `json:"last,omitempty"`
	// Folder is where they lie on the server.
	Folder string `json:"folder"`
	// Problem is why the last night has none: a code of sqlitestore's package backup, or backup_unreadable when the
	// folder could not be read; "" for none.
	Problem string `json:"problem,omitempty"`
	// Running says that one is being made.
	Running bool `json:"running"`
}

// ChatBackup is one backup of the chats.
type ChatBackup struct {
	// MadeAt is unix ms.
	MadeAt int64 `json:"made_at"`
	Bytes  int64 `json:"bytes"`
}
