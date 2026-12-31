package agent

// A step's captured output on the run surface: the run read carries each step's capture summary,
// and GET /api/runs/{id}/steps/capture?path= the whole text, for the shown step's result pane.

import (
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rpcerr"
	"github.com/cplieger/marotte/internal/workflow"
)

// captureSummaryLimit is the most bytes a capture summary holds: past what a collapsed row's two
// clamped lines show at any width.
const captureSummaryLimit = 400

// summarizedRead is an inspect reply as the run read serves it, each node's capture rewritten by summarizeCapture.
func summarizedRead(raw []byte) ([]byte, error) {
	return workflow.CopyRead(raw, summarizeCapture)
}

// summarizeCapture replaces a node's `capturedOutput` by `captureSummary` (captureSummary) and `hasCapture`. A
// watch's capture, or one that is not a string, stays whole: a watch's is the structured record its row decodes.
func summarizeCapture(kind string, capture jsontext.Value) []workflow.Member {
	if kind == "watch" || capture.Kind() != '"' {
		return []workflow.Member{{Name: "capturedOutput", Value: capture}}
	}
	// The read has parsed it, so what AppendUnquote can still object to is broken UTF-8, which it has replaced.
	text, _ := jsontext.AppendUnquote(nil, capture)
	summary, _ := jsontext.AppendQuote(nil, captureSummary(string(text)))
	return []workflow.Member{{Name: "captureSummary", Value: summary}, {Name: "hasCapture", Value: json.RawMessage("true")}}
}

// captureSummary is what a collapsed row shows of a capture: its first three lines, at most
// captureSummaryLimit bytes cut on a rune. The row shows two; the third keeps its line clamp's
// ellipsis where the whole capture puts it.
func captureSummary(text string) string {
	end, lines := 0, 0
	for end < len(text) && lines < 3 {
		i := strings.IndexByte(text[end:], '\n')
		if i < 0 {
			end = len(text)
			break
		}
		end += i + 1
		lines++
	}
	if lines == 3 {
		end--
	}
	if end > captureSummaryLimit {
		end = captureSummaryLimit
		for end > 0 && !utf8.RuneStart(text[end]) {
			end--
		}
	}
	return text[:end]
}

// handleStepCapture serves GET /api/runs/{id}/steps/capture?path=: the whole captured output of the
// node at path, a workflow.PathKey, absent when it captured nothing. A path the run's
// own tree does not name is a 404; an engine that does not answer, a 502; a reply with no tree or
// naming another run, a 500.
func (rr *runRoutes) handleStepCapture(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	nodePath, ok := httpreply.QueryValue(w, r, "path")
	if !ok {
		return
	}
	capture, found, err := workflow.CaptureAt(id, rr.runs.heldRaw(id), nodePath)
	if err != nil || capture == nil {
		// The held read may predate the capture, or the step's start.
		var fresh inspectRead
		fresh, err = rr.runs.rawInspect(r.Context(), id)
		if err != nil {
			writeInspectErr(w, id, err)
			return
		}
		capture, found, err = workflow.CaptureAt(id, fresh.raw, nodePath)
	}
	if err != nil {
		slog.Warn("step capture: run state undecodable", "workflow_id", logsafe.Field(id),
			"node_path", logsafe.Field(nodePath), "error", err, "detail", rpcerr.Details(err))
		httpreply.InternalError(w, errors.New("step capture unavailable"))
		return
	}
	if !found {
		httpreply.NotFound(w, errStepUnknown.Error())
		return
	}
	httpserver.WriteJSON(w, marotte.RunStepCapture{WorkflowID: id, NodePath: nodePath, CapturedOutput: capture})
}
