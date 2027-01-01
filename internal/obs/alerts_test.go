package obs

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/go/apptest/alertrules"
	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/go/measure/v3"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/backup"
	"github.com/cplieger/marotte/internal/conditions"
)

// shippedAlerts holds every alert name alerts/promql.yaml has carried: "" for one still in the file, else the alert
// now covering its condition or "removed: <why>". Deleting or renaming a rule fails the test until its entry here
// records the decision.
var shippedAlerts = map[string]string{
	"MarotteDown":                        "",
	"MarotteEngineDown":                  "",
	"MarotteEngineCrashed":               "",
	"MarotteEngineCrashLoop":             "",
	"MarotteEngineStoppedExternally":     "",
	"MarotteEngineMemoryHigh":            "",
	"MarotteEngineWithoutHighThroughput": "",
	"MarottePromptFailures":              "",
	"MarotteSignInStagedCopyLeft":        "removed: a save in the database leaves no file behind",
	"MarotteSignInFailing":               "",
	"MarotteSignedOut":                   "",
	"MarotteScheduleFailing":             "removed: marotte starts no workflow on a schedule or a forge event",
	"MarotteScheduleStalled":             "MarotteRulesStalled",
	"MarotteScheduleSlotNotStarted":      "removed: marotte starts no workflow on a schedule or a forge event",
	"MarotteUnattendedRunNeedsApproval":  "removed: marotte starts no workflow on a schedule or a forge event",
	"MarotteUnattendedRunStopped":        "removed: marotte starts no workflow on a schedule or a forge event",
	"MarotteUnattendedRunCancelFailed":   "removed: marotte starts no workflow on a schedule or a forge event",
	"MarotteUnattendedRunSelfApproved":   "removed: marotte starts no workflow on a schedule or a forge event",
	"MarotteTriggerRuleBlocked":          "removed: marotte starts no workflow on a schedule or a forge event",
	"MarotteLaunchRulesNotWritten":       "removed: marotte starts no workflow on a schedule or a forge event",
	"MarotteTriggerQueueFull":            "removed: marotte starts no workflow on a schedule or a forge event",
	"MarotteTriggerPollFailing":          "removed: marotte starts no workflow on a schedule or a forge event",
	"MarotteTriggerCatchUpGap":           "removed: marotte starts no workflow on a schedule or a forge event",
	"MarotteRuleEngineWriteFailing":      "",
	"MarotteRulesStalled":                "",
	"MarotteRuleDeliveryFailing":         "",
	"MarotteBotTurnNeedsApproval":        "",
	"MarotteBotTurnSelfApproved":         "",
	"MarotteBotGitSiteUnreadable":        "",
	"MarotteRunRetentionFailing":         "",
	"MarotteRetentionStalled":            "",
	"MarotteStepIndexSignalMissing":      "",
	"MarotteChatBackupFailing":           "",
	"MarotteDataGone":                    "",
	"MarotteDatabaseUnreadable":          "",
	"MarotteDatabaseGone":                "",
	"MarotteSaveUnknown":                 "",
	"MarotteSavesFailing":                "",
	"MarotteDatabaseDamaged":             "",
	"MarotteDiskLow":                     "",
	"MarotteDatabaseLogLong":             "",
	"MarotteFolderRefuses":               "",
	"MarotteKeyFileFault":                "",
	"MarotteKeyFileGone":                 "",
	"MarotteSettingsUnconfirmed":         "",
	"MarotteOldBackupsStay":              "",
	"MarotteJobStalled":                  "",
	"MarotteErrorLogged":                 "",
}

// A code without an alert says why, so a library's new one fails this test until somebody has decided.
func TestAlerts(t *testing.T) {
	t.Cleanup(func() { conditionRead.Store(nil) })
	const byGauge = "MarotteChatBackupFailing tells it by marotte_chat_backup_failing, which is 0 while the backup is turned off"
	const noLimit = "marotte sets no limit on the size of its databases, so this cannot begin"
	alertrules.CheckPromQL(t, "../../alerts", alertrules.PromQL{
		Build: func(_ testing.TB, read alertrules.ConditionRead) *measure.Registry {
			ReadConditions(ConditionRead(read))
			return registry
		},
		Read: func(context.Context) ([]health.Condition, map[string][]string, error) {
			return []health.Condition{{Code: conditions.FolderRefuses, ID: "config", Level: health.LevelProblem, Since: time.Now().UTC().Truncate(time.Second)}},
				map[string][]string{conditions.SubjectFile: {"chats", "marotte"}, conditions.SubjectFolder: {"config"}, conditions.SubjectLoop: {"rules"}}, nil
		},
		Codes:    conditions.Codes,
		Released: shippedAlerts,
		NoRule: map[string]string{
			backup.CondFailed: byGauge, backup.CondFolderGone: byGauge, backup.CondLate: byGauge,
			sqlitestore.CondFull: noLimit, sqlitestore.CondNearFull: noLimit,
		},
		QuietErrors: map[string]string{
			"condition.state.began": "its code has an alert", "condition.state.changed": "its code has an alert", "condition.state.ended": "its code has an alert",
			"backup.failed": "MarotteChatBackupFailing", "sqlitestore.file.not_in_place": "MarotteDatabaseGone", "sqlitestore.damage.found": "MarotteDatabaseDamaged",
		},
	})
}

// The subjects are those of the codes, or /metrics would leave out the series of what is fine.
func TestConditions_haveTheSubjectsOfTheirCodes(t *testing.T) {
	var of []string
	for _, c := range conditions.Codes {
		if c.Subject != "" && !slices.Contains(of, c.Subject) {
			of = append(of, c.Subject)
		}
	}
	slices.Sort(of)
	if want := []string{conditions.SubjectFolder, conditions.SubjectLoop, conditions.SubjectFile}; !slices.Equal(of, want) {
		t.Errorf("the codes have the subjects %q, want %q", of, want)
	}
}
