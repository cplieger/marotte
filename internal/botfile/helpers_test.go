package botfile

import (
	"testing"

	"github.com/cplieger/marotte/internal/rule"
)

// testSecretKind is a trigger kind with a server-held secret, so the not_exported marker is tested before the
// webhook kind ships.
const testSecretKind rule.TriggerKind = "test_secret"

const sentenceTestSecret = `A test_secret trigger in a Bot file says "secret": "not_exported"`

// withTestSecretKind adds testSecretKind to the secret kinds for t. Tests that call it never run in parallel.
func withTestSecretKind(t *testing.T) {
	t.Helper()
	secretKinds[testSecretKind] = sentenceTestSecret
	t.Cleanup(func() { delete(secretKinds, testSecretKind) })
}

const examplePrompt = "Re-read your goal and your memory file, check the workflows you launched, then take the next " +
	"step toward the goal. If nothing is due, answer in one line and stop."

// encode is Encode of a value, for the tests' built files.
func encode(f File) []byte { return Encode(&f) }

// exampleFile is docs/bot-file.md's example, the golden's setup.
func exampleFile() File {
	return File{
		Format: Format, Version: fileVersion, Name: "CI watcher",
		Goal:     "Keep CI green on cplieger/marotte and tell me what breaks.",
		Steering: "Answer in English.", Memory: true, Model: "claude-sonnet-4.5", Effort: "high",
		Rules: []RuleEntry{{ID: "r7k2mq4xwz3a5b6c7d8e9f0g1h", Spec: rule.Spec{
			Name: "Check in on the goal", Enabled: true, Prompt: examplePrompt,
			Triggers: []rule.Trigger{{
				ID: "t3n5p7r9s2u4w", Kind: rule.KindEvery,
				Every: &rule.EveryTrigger{Minutes: 120, Anchor: rule.AnchorIdle},
			}},
		}}},
	}
}
