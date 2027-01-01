// Package conditions holds what can be wrong with marotte itself: the codes, a sentence for each, and the one look that
// finds out which of them stand (Watch). The log, /metrics, /healthz and the page all go by the last look.
package conditions

import (
	"slices"

	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/backup"
	"github.com/cplieger/go/storewire/settingsapi"
)

// marotte's own codes.
const (
	// Unreadable is a file of the store that did not open, or that alone is missing. Its ID is that of store.DB.Files.
	Unreadable = "store_unreadable"
	// FolderRefuses is a folder that somebody mounted and in which marotte can write nothing. Its ID is a Folder's.
	FolderRefuses = "folder_takes_nothing"
	// LoopStalled is one of marotte's own jobs that hangs. Its ID is that of the health.Loop.
	LoopStalled = "loop_stalled"
)

// The subjects of marotte's own codes, for the series of what is fine.
const (
	SubjectFile   = "store_file"
	SubjectFolder = "folder"
	SubjectLoop   = "loop"
)

// Codes are all of them.
var Codes = slices.Concat(sqlitestore.ConditionCodes(), health.Codes{{
	Name: Unreadable, Subject: SubjectFile, Level: health.LevelProblem, Urgent: true,
	Meaning: "A database did not open, or it alone is missing, so marotte runs without what it holds.",
}}, backup.ConditionCodes(), settingsapi.ConditionCodes(), health.Codes{
	health.KeyFileMissing(), health.KeyFileForeign(), health.KeyFileOlder(), health.KeyFileUnusable(), health.KeyFileGone(),
	{
		Name: FolderRefuses, Subject: SubjectFolder, Level: health.LevelProblem, Urgent: true,
		Meaning: "Somebody has mounted a folder that marotte needs, and marotte can write nothing there.",
	},
	{
		Name: LoopStalled, Subject: SubjectLoop, Level: health.LevelProblem, Urgent: true,
		Meaning: "One of marotte's own jobs hangs, so what it does is not done until marotte is restarted.",
	},
})

var details = map[string]string{
	Unreadable:                    "marotte cannot open one of its databases. Its log says why. Bring a backup back, or restart marotte once the cause is gone.",
	sqlitestore.CondLost:          "The data is gone, and a backup or the key file is still there. Look whether the disk with the data is mounted. When it is, choose on marotte's page between a backup and a fresh start.",
	sqlitestore.CondUnknown:       "Nobody knows whether the last save arrived, so nothing is saved any more. Restart marotte.",
	sqlitestore.CondGone:          "A database was moved, deleted or replaced while marotte runs, or its disk went away, so nothing is saved. Bring it back. When marotte does not go on by itself then, restart it.",
	sqlitestore.CondDamaged:       "The last check has found damage in a database. Stop marotte and bring a backup back.",
	sqlitestore.CondFailing:       "For two minutes or more the disk has taken no save. Look at its free space and its permissions.",
	sqlitestore.CondFull:          "A database has reached the largest size it may have, so soon nothing can be saved. Delete old chats.",
	sqlitestore.CondNearFull:      "A database holds more than four fifths of what it may. Delete old chats.",
	sqlitestore.CondDiskLow:       "The disk of the databases has little room left, so an update or a backup may not fit. Make room.",
	sqlitestore.CondLogLong:       "The log of a database grows and grows. Restart marotte.",
	backup.CondFailed:             "The last backup has failed. marotte's log says why, and it tries again by itself.",
	backup.CondFolderGone:         "The folder of the backups was not there at the last try. Bring it back.",
	backup.CondLate:               "Last night's backup is missing. marotte's log says why.",
	backup.CondOldStay:            "An old backup could not be deleted, so the folder of the backups grows. Look at its permissions.",
	settingsapi.CondUnconfirmed:   "Nobody has confirmed the settings since an update or a restore. Look at them on marotte's page.",
	health.KeyFileMissing().Name:  "The key file is missing, so no saved sign-in or secret can be used. Put it back, or begin with a new one on marotte's page.",
	health.KeyFileForeign().Name:  "The key file is that of another installation, so no saved sign-in or secret can be used. Put the right one back.",
	health.KeyFileOlder().Name:    "The key file is one from before, so no saved sign-in or secret can be used. Put the later one back.",
	health.KeyFileUnusable().Name: "The key file cannot be used, so no saved sign-in or secret can be used. marotte's page says what helps.",
	health.KeyFileGone().Name:     "The key file went away while marotte runs, or another file lies in its place. marotte still has the key: put your copy of the right file back before marotte stops.",
	FolderRefuses:                 "marotte can write nothing in a folder that is mounted for it. Look at the free space of its disk, its permissions, and whether it is mounted read-only.",
	LoopStalled:                   "One of marotte's own jobs hangs. Restart marotte.",
}

// Detail is the sentence for a code, with no path, host or name in it, since /healthz answers everybody.
func Detail(code string) string { return details[code] }
