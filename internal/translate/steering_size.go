package translate

import (
	"context"
	"encoding/json"
	"log/slog"
	"strconv"
	"strings"

	"github.com/cplieger/marotte/internal/marotte"
)

// maxSizeFindings is the decoder's own bound on the per-document findings kept from one frame.
const maxSizeFindings = 64

type usageBreakdownWire struct {
	ContextFiles *struct {
		SizeWarning *sizeWarningWire `json:"sizeWarning"`
		Items       []struct {
			SizeWarning *sizeWarningWire `json:"sizeWarning"`
			Name        string           `json:"name"`
			URI         string           `json:"uri"`
		} `json:"items"`
	} `json:"contextFiles"`
}

type sizeWarningWire struct {
	Remediation string  `json:"remediation"`
	Chars       float64 `json:"chars"`
	Limit       float64 `json:"limit"`
}

// readSteeringSize reads context_usage's breakdown for KAS's always-included size findings:
// one per oversized document, keyed like readSteeringIssues or, for a document with no file
// URI, by its name, and the always tier's total. ok is false for a breakdown with no readable
// contextFiles, which says nothing about the steering.
func readSteeringSize(raw json.RawMessage) (perDoc map[string][]marotte.SteeringIssue, total *marotte.SteeringIssue, ok bool) {
	if len(raw) == 0 || string(raw) == jsonNull {
		return nil, nil, false
	}
	var w usageBreakdownWire
	if err := json.Unmarshal(raw, &w); err != nil {
		slog.Debug("context_usage: breakdown did not decode, steering size findings kept", "error", err)
		return nil, nil, false
	}
	files := w.ContextFiles
	if files == nil {
		return nil, nil, false
	}
	perDoc = map[string][]marotte.SteeringIssue{}
	found := 0
	for i := range files.Items {
		if found == maxSizeFindings {
			break
		}
		item := &files.Items[i]
		issue, isFinding := sizeIssue(item.SizeWarning)
		if !isFinding {
			continue
		}
		key, isFile := docKeyFromFileURI(item.URI)
		if !isFile {
			key = displayText(item.Name)
		}
		if key == "" {
			continue
		}
		perDoc[key] = append(perDoc[key], issue)
		found++
	}
	if issue, isFinding := sizeIssue(files.SizeWarning); isFinding {
		total = &issue
	}
	return perDoc, total, true
}

func sizeIssue(w *sizeWarningWire) (marotte.SteeringIssue, bool) {
	if w == nil {
		return marotte.SteeringIssue{}, false
	}
	chars, limit := wholeNumber(w.Chars), wholeNumber(w.Limit)
	if chars == 0 || limit == 0 {
		return marotte.SteeringIssue{}, false
	}
	return marotte.SteeringIssue{
		Code:        marotte.SteeringIssueAlwaysSize,
		Reason:      groupedDigits(chars) + " characters, recommended under " + groupedDigits(limit),
		Remediation: displayText(w.Remediation),
	}, true
}

// groupedDigits spells n >= 0 with comma thousands separators, as KAS's own notice does.
func groupedDigits(n int64) string {
	s := strconv.FormatInt(n, 10)
	var b strings.Builder
	for i := range len(s) {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// applySteeringSize takes a context_usage frame's size findings as the steering issues' whole size layer.
func (t *Translator) applySteeringSize(ctx context.Context, breakdown json.RawMessage) {
	if t.steeringIssues == nil {
		return
	}
	perDoc, total, ok := readSteeringSize(breakdown)
	if ok && t.steeringIssues.SetSize(perDoc, total) {
		t.bus.Broadcast(ctx, marotte.NewEvent(marotte.EventSteeringIssuesChanged, "", marotte.SteeringIssuesChangedPayload{}))
	}
}
