package subject

import (
	"strings"

	"github.com/cplieger/marotte/internal/marotte"
)

// TopicShape is how a kind's topic is spelled from its ref.
type TopicShape uint8

// The topic shapes.
const (
	// Broadcast kinds publish on "", which every connection receives.
	Broadcast TopicShape = iota
	// RunOfRef kinds publish on Prefix followed by the ref's workflow part, the text before
	// its first "/".
	RunOfRef
)

// TopicRow is one kind's entry in the topic table.
type TopicRow struct {
	Kind   Kind
	Prefix string
	Shape  TopicShape
}

// topics is the one table from kind to topic. The digest's resolveOne reads it (a kind it does
// not name is gone) and cmd/wire-codegen writes it as static-src/wire/topics.gen.ts. Its order is
// the kinds' declaration order.
var topics = []TopicRow{
	{Kind: KindChats},
	// A chat's frames stay broadcast until emit picks a chat's content topic from this table.
	{Kind: KindChat},
	{Kind: KindLiveTurn},
	{Kind: KindRunTurn, Shape: RunOfRef, Prefix: marotte.RunTopic("")},
	{Kind: KindPending},
	{Kind: KindRuns},
	{Kind: KindTabs},
	{Kind: KindCatalog},
	{Kind: KindStatus},
	{Kind: KindForgeInventory},
	{Kind: KindMCPStatus},
	{Kind: KindMCPIdentityProvider},
}

// Topics answers a copy of the topic table, one row per Kind.
func Topics() []TopicRow {
	return append([]TopicRow(nil), topics...)
}

// TopicOf answers the hub topic a change of (kind, ref) publishes on, "" for a broadcast kind,
// and false for a kind the table does not name.
func TopicOf(kind Kind, ref string) (string, bool) {
	for _, r := range topics {
		if r.Kind != kind {
			continue
		}
		if r.Shape == RunOfRef {
			wf, _, _ := strings.Cut(ref, "/")
			return r.Prefix + wf, true
		}
		return "", true
	}
	return "", false
}
