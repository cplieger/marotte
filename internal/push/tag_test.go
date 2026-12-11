package push

import (
	"encoding/json"
	"os"
	"regexp"
	"testing"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/marotte"
)

// TestTagOf_MatchesTheCrossLanguageGolden pins the derivation both halves compute:
// the same fixture is read by static-src/sse-tag.test.ts, so a drift on either
// side fails a test rather than silencing a device.
func TestTagOf_MatchesTheCrossLanguageGolden(t *testing.T) {
	data, err := os.ReadFile("testdata/tag_golden.json")
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	var cases []struct {
		Endpoint string `json:"endpoint"`
		Tag      string `json:"tag"`
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatalf("parse golden: %v", err)
	}
	if len(cases) == 0 {
		t.Fatal("golden holds no case")
	}
	for _, tc := range cases {
		got := tagOf(tc.Endpoint)
		if got != tc.Tag {
			t.Errorf("TagOf(%q) = %q, want %q", tc.Endpoint, got, tc.Tag)
		}
		if len(got) != tagLen {
			t.Errorf("TagOf(%q) has length %d, want %d", tc.Endpoint, len(got), tagLen)
		}
		if !httpserver.ValidRequestID(got) {
			t.Errorf("TagOf(%q) = %q is outside the SSE-Client grammar", tc.Endpoint, got)
		}
	}
}

// TestTagOf_DistinctEndpointsDistinctTags pins that two endpoints differing in
// their token part fold to two tags: a truncation that collided them would let
// one device's presence silence another's pushes.
func TestTagOf_DistinctEndpointsDistinctTags(t *testing.T) {
	a := tagOf("https://fcm.googleapis.com/fcm/send/aaa")
	b := tagOf("https://fcm.googleapis.com/fcm/send/aab")
	if a == b {
		t.Errorf("TagOf collided two endpoints on %q", a)
	}
}

// TestTopicOf_MatchesTheCrossLanguageGolden pins the subject's tag against the worker's pushTargetTag (the same
// fixture is read by static-src/push-subject.test.ts) and the RFC 8030 section 5.4 Topic hashed from it: at most 32
// base64url characters, or the push service refuses the push.
func TestTopicOf_MatchesTheCrossLanguageGolden(t *testing.T) {
	data, err := os.ReadFile("testdata/subject_golden.json")
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	var cases []struct {
		ChatID  string `json:"chat_id"`
		Subject string `json:"subject"`
		Tag     string `json:"tag"`
		Topic   string `json:"topic"`
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatalf("parse golden: %v", err)
	}
	if len(cases) == 0 {
		t.Fatal("golden holds no case")
	}
	for _, tc := range cases {
		subject := marotte.PushSubject{ChatID: marotte.ChatID(tc.ChatID), Key: tc.Subject}
		if got := subject.Tag(); got != tc.Tag {
			t.Errorf("Tag(%+v) = %q, want %q", subject, got, tc.Tag)
		}
		got := topicOf(subject)
		if got != tc.Topic {
			t.Errorf("topicOf(%+v) = %q, want %q", subject, got, tc.Topic)
		}
		if !topicGrammar.MatchString(got) {
			t.Errorf("topicOf(%+v) = %q is outside RFC 8030's 32-character base64url grammar", subject, got)
		}
	}
}

var topicGrammar = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)
