package settings

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/cplieger/marotte/internal/marotte"
)

// KeyKnowledgeIndexType's chosen values, KAS's index types: keyword (BM25) and semantic embeddings. KAS's third,
// "accurate", is a legacy alias for best (normalizeIndexType in 3.2.0), so no setting stores it.
const (
	KnowledgeIndexFast = "fast"
	KnowledgeIndexBest = "best"
)

// kiro-cli's own knowledge defaults in 3.2.0: resolveMaxFiles' 1e4, and the knowledgeChunking row's
// {size:512,overlap:128} with its size floor of 64. A value at its default is withheld.
const (
	DefaultKnowledgeMaxFiles     = 10000
	defaultKnowledgeChunkSize    = 512
	defaultKnowledgeChunkOverlap = 128
	minKnowledgeChunkSize        = 64
)

// DefaultKnowledgeChunking is the knowledge_chunking value config.json is silent about.
func DefaultKnowledgeChunking() marotte.KnowledgeChunking {
	return marotte.KnowledgeChunking{Size: defaultKnowledgeChunkSize, Overlap: defaultKnowledgeChunkOverlap}
}

// ValidKnowledgeIndexType reports whether v is unset ("") or one of KAS's two index types.
func ValidKnowledgeIndexType(v string) bool {
	return v == "" || v == KnowledgeIndexFast || v == KnowledgeIndexBest
}

// ValidKnowledgeMaxFiles reports whether n is a file cap KAS's knowledgeMaxFiles accepts: at least 1.
func ValidKnowledgeMaxFiles(n int) bool {
	return n >= 1
}

// validKnowledgeChunking reports whether c is a chunking KAS builds rather than replacing with its default: a size of
// at least 64 words and an overlap from 0 to below the size.
func validKnowledgeChunking(c marotte.KnowledgeChunking) bool {
	return c.Size >= minKnowledgeChunkSize && c.Overlap >= 0 && c.Overlap < c.Size
}

// ValidKnowledgePatterns reports whether every entry is a non-empty glob with no surrounding whitespace.
func ValidKnowledgePatterns(patterns []string) bool { return badKnowledgePattern(patterns) == 0 }

// badKnowledgePattern answers the one-based position of the first empty or padded entry, 0 when there is none.
func badKnowledgePattern(patterns []string) int {
	for i, p := range patterns {
		if p == "" || strings.TrimSpace(p) != p {
			return i + 1
		}
	}
	return 0
}

// decodeKnowledgeChunking is decodeChecked for knowledge_chunking, refusing an object missing either member, so a
// half-written value never reads as an overlap of 0.
func decodeKnowledgeChunking(dst *marotte.KnowledgeChunking, raw json.RawMessage) error {
	var members map[string]json.RawMessage
	if err := decodeInto(&members, raw); err != nil {
		return err
	}
	if _, ok := members["size"]; !ok {
		return fmt.Errorf("settings: %s has no size", KeyKnowledgeChunking)
	}
	if _, ok := members["overlap"]; !ok {
		return fmt.Errorf("settings: %s has no overlap", KeyKnowledgeChunking)
	}
	return decodeChecked(dst, raw, KeyKnowledgeChunking, validKnowledgeChunking)
}

// KnowledgeChunkingIn reads knowledge_chunking from d as the effective view does; ok is false for an absent or
// refused value, which reads as DefaultKnowledgeChunking.
func KnowledgeChunkingIn(d Document) (c marotte.KnowledgeChunking, ok bool) {
	raw, present := d.raw[KeyKnowledgeChunking]
	if !present || decodeKnowledgeChunking(&c, raw) != nil {
		return DefaultKnowledgeChunking(), false
	}
	return c, true
}

// knowledgePatchChecks refuse a knowledge value KAS would not build with, each with the sentence a PATCH answers.
var knowledgePatchChecks = map[string]func(json.RawMessage) error{
	KeyKnowledgeIndexType: func(r json.RawMessage) error {
		var v string
		if decodeChecked(&v, r, KeyKnowledgeIndexType, ValidKnowledgeIndexType) != nil {
			return fmt.Errorf(`%s must be "", %q or %q`, KeyKnowledgeIndexType, KnowledgeIndexFast, KnowledgeIndexBest)
		}
		return nil
	},
	KeyKnowledgeIncludePatterns: func(r json.RawMessage) error { return checkKnowledgePatterns(KeyKnowledgeIncludePatterns, r) },
	KeyKnowledgeExcludePatterns: func(r json.RawMessage) error { return checkKnowledgePatterns(KeyKnowledgeExcludePatterns, r) },
	KeyKnowledgeMaxFiles: func(r json.RawMessage) error {
		var v int
		if decodeChecked(&v, r, KeyKnowledgeMaxFiles, ValidKnowledgeMaxFiles) != nil {
			return fmt.Errorf("%s must be a whole number of at least 1", KeyKnowledgeMaxFiles)
		}
		return nil
	},
	KeyKnowledgeChunking: func(r json.RawMessage) error {
		var v marotte.KnowledgeChunking
		if decodeKnowledgeChunking(&v, r) != nil {
			return fmt.Errorf("%s must have a size of at least %d words and an overlap from 0 to below the size",
				KeyKnowledgeChunking, minKnowledgeChunkSize)
		}
		return nil
	},
}

func checkKnowledgePatterns(key string, raw json.RawMessage) error {
	var v []string
	if decodeInto(&v, raw) != nil {
		return fmt.Errorf("%s must be a list of patterns", key)
	}
	if i := badKnowledgePattern(v); i > 0 {
		return fmt.Errorf("%s entry %d is empty or has surrounding spaces", key, i)
	}
	return nil
}
