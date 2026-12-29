package marotte

// ChatBackups is how the backups of the chats stand.
type ChatBackups struct {
	// Folder is where they lie on the server.
	Folder string `json:"folder"`
	// Problem is why the last night has none: a code of sqlitestore's package backup, or backup_unreadable when the
	// folder could not be read; "" for none.
	Problem string `json:"problem,omitempty"`
	// Backups are the good ones, the newest first.
	Backups []ChatBackup `json:"backups"`
	// Running says that one is being made.
	Running bool `json:"running"`
}

// ChatBackup is one backup of the chats.
type ChatBackup struct {
	// Name is what the command store restore takes.
	Name string `json:"name"`
	// MadeAt is unix ms.
	MadeAt int64 `json:"made_at"`
	Bytes  int64 `json:"bytes"`
}
