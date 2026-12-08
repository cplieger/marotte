package agent

// The Memories tab's Import and Export: KAS's _kiro/memory/{getImportPrompt,previewImport,import,export}, relayed
// sessionless.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/cplieger/go/httpserver"
	"github.com/cplieger/go/textsafe"
	"github.com/cplieger/marotte/internal/httpreply"
)

// memoryImportMaxBytes is kiro-cli 3.2.1's own import limit (acp-server.js requireImportContent, 10 MiB of UTF-8),
// so an oversize paste is refused here rather than after crossing the wire.
const memoryImportMaxBytes = 10 << 20

// maxMemoryImportTextBytes bounds each per-line reason and detail relayed to the client.
const maxMemoryImportTextBytes = 256

// memoryImportLine is one skipped or failed import line. Reason is KAS's open vocabulary (duplicate_in_file,
// quota, validation, secret_blocked, unsupported_scope, needs_repo_path, parse_error).
type memoryImportLine struct {
	Reason string `json:"reason"`
	Detail string `json:"detail,omitempty"`
	Line   int    `json:"line"`
}

// memoryImportReport counts the added and duplicate lines, which the refetched list shows or which need nothing,
// and keeps skipped and failed per line, which are what a user fixes and imports again.
type memoryImportReport struct {
	Skipped    []memoryImportLine `json:"skipped"`
	Failed     []memoryImportLine `json:"failed"`
	Added      int                `json:"added"`
	Duplicates int                `json:"duplicates"`
}

// memoryImportPlanItem is one line a preview would add or finds already saved. MemoryType is empty on a duplicate.
type memoryImportPlanItem struct {
	Title      string `json:"title"`
	MemoryType string `json:"memoryType,omitempty"`
	Scope      string `json:"scope"`
	Line       int    `json:"line"`
}

// memoryImportPlan is previewImport's answer: what an import of the same content would add, find already saved,
// skip or fail, per line, with nothing applied.
type memoryImportPlan struct {
	Added      []memoryImportPlanItem `json:"added"`
	Duplicates []memoryImportPlanItem `json:"duplicates"`
	Skipped    []memoryImportLine     `json:"skipped"`
	Failed     []memoryImportLine     `json:"failed"`
}

type memoryImportPromptResponse struct {
	Prompt string `json:"prompt"`
}

func decodeMemoryImportReport(raw json.RawMessage) (memoryImportReport, error) {
	var res struct {
		Added      []json.RawMessage  `json:"added"`
		Duplicates []json.RawMessage  `json:"duplicates"`
		Skipped    []memoryImportLine `json:"skipped"`
		Failed     []memoryImportLine `json:"failed"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return memoryImportReport{}, err
	}
	return memoryImportReport{
		Skipped: boundedImportLines(res.Skipped), Failed: boundedImportLines(res.Failed),
		Added: len(res.Added), Duplicates: len(res.Duplicates),
	}, nil
}

func decodeMemoryImportPlan(raw json.RawMessage) (memoryImportPlan, error) {
	var res struct {
		Added      []memoryImportPlanItem `json:"added"`
		Duplicates []memoryImportPlanItem `json:"duplicates"`
		Skipped    []memoryImportLine     `json:"skipped"`
		Failed     []memoryImportLine     `json:"failed"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return memoryImportPlan{}, err
	}
	return memoryImportPlan{
		Added: boundedPlanItems(res.Added), Duplicates: boundedPlanItems(res.Duplicates),
		Skipped: boundedImportLines(res.Skipped), Failed: boundedImportLines(res.Failed),
	}, nil
}

func boundedPlanItems(items []memoryImportPlanItem) []memoryImportPlanItem {
	out := make([]memoryImportPlanItem, 0, len(items))
	for _, it := range items {
		out = append(out, memoryImportPlanItem{
			Title:      textsafe.SanitizeSingleLineBounded(it.Title, maxMemoryImportTextBytes),
			MemoryType: textsafe.SanitizeSingleLineBounded(it.MemoryType, maxMemoryImportTextBytes),
			Scope:      textsafe.SanitizeSingleLineBounded(it.Scope, maxMemoryImportTextBytes),
			Line:       it.Line,
		})
	}
	return out
}

func boundedImportLines(lines []memoryImportLine) []memoryImportLine {
	out := make([]memoryImportLine, 0, len(lines))
	for _, l := range lines {
		out = append(out, memoryImportLine{
			Reason: textsafe.SanitizeSingleLineBounded(l.Reason, maxMemoryImportTextBytes),
			Detail: textsafe.SanitizeSingleLineBounded(l.Detail, maxMemoryImportTextBytes),
			Line:   l.Line,
		})
	}
	return out
}

// handleMemoryImportPrompt serves GET /api/memory/import-prompt: KAS's prompt to give another assistant, which the
// Import dialog reads when it opens.
func (st *Settings) handleMemoryImportPrompt(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpreply.MethodNotAllowed(w, http.MethodGet)
		return
	}
	raw, err := st.memoryCall(r.Context(), methodKiroMemoryGetImportPrompt, map[string]any{})
	if err != nil {
		writeMemoryErr(w, err)
		return
	}
	var res memoryImportPromptResponse
	if err := json.Unmarshal(raw, &res); err != nil {
		writeMemoryErr(w, err)
		return
	}
	httpserver.WriteJSON(w, res)
}

// readImportContent reads a POST's raw body, the JSONL to import, under kiro-cli's limit; false means it answered.
func readImportContent(w http.ResponseWriter, r *http.Request) (string, bool) {
	if r.Method != http.MethodPost {
		httpreply.MethodNotAllowed(w, http.MethodPost)
		return "", false
	}
	httpserver.LimitBody(w, r, memoryImportMaxBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			httpserver.WriteJSONStatus(w, http.StatusRequestEntityTooLarge,
				httpreply.ErrorJSON("The import is over kiro-cli's 10 MiB limit."))
			return "", false
		}
		httpreply.BadRequest(w, "couldn't read the import")
		return "", false
	}
	return string(body), true
}

// handleMemoryImportPreview serves POST /api/memory/import-preview: the raw body is the JSONL the Import dialog
// would import, and the answer is a memoryImportPlan. A read, not an engine mutation: KAS applies nothing.
func (st *Settings) handleMemoryImportPreview(w http.ResponseWriter, r *http.Request) {
	content, ok := readImportContent(w, r)
	if !ok {
		return
	}
	raw, err := st.memoryCall(r.Context(), methodKiroMemoryPreviewImport, map[string]any{keyContent: content})
	if err != nil {
		writeMemoryErr(w, err)
		return
	}
	plan, err := decodeMemoryImportPlan(raw)
	if err != nil {
		writeMemoryErr(w, err)
		return
	}
	httpserver.WriteJSON(w, plan)
}

// handleMemoryImport serves POST /api/memory/import: the raw body is the JSONL KAS imports, and the answer is a
// memoryImportReport.
func (st *Settings) handleMemoryImport(w http.ResponseWriter, r *http.Request) {
	content, ok := readImportContent(w, r)
	if !ok {
		return
	}
	st.memoryWrite(w, r, "memory import", func(ctx context.Context) engineReply {
		raw, err := st.memoryCall(ctx, methodKiroMemoryImport, map[string]any{keyContent: content})
		if err != nil {
			return memoryFailure(err)
		}
		report, err := decodeMemoryImportReport(raw)
		if err != nil {
			// KAS answered, so the import may have landed; only its report is unreadable.
			return engineReply{err: err, write: func(w http.ResponseWriter) { writeMemoryErr(w, err) }, applied: true}
		}
		return engineReply{write: func(w http.ResponseWriter) { httpserver.WriteJSON(w, report) }, applied: true}
	})
}

// handleMemoryExport serves GET /api/memory/export: KAS's JSON Lines export (one memory per line) as a
// download. KAS's content is already the file text, so it is written as is.
func (st *Settings) handleMemoryExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpreply.MethodNotAllowed(w, http.MethodGet)
		return
	}
	raw, err := st.memoryCall(r.Context(), methodKiroMemoryExport, map[string]any{})
	if err != nil {
		writeMemoryErr(w, err)
		return
	}
	var res struct {
		Content *string `json:"content"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		writeMemoryErr(w, err)
		return
	}
	if res.Content == nil {
		writeMemoryErr(w, errors.New("memory export: reply carried no content"))
		return
	}
	h := w.Header()
	h.Set("Content-Disposition", `attachment; filename="kiro-memories-`+time.Now().Format(time.DateOnly)+`.jsonl"`)
	h.Set("Content-Type", mimeTypeJSONL)
	if _, err := w.Write([]byte(*res.Content)); err != nil {
		slog.Debug("memory export: write failed", "error", err)
	}
}

// mimeTypeJSONL is JSON Lines' media type (https://jsonlines.org/).
const mimeTypeJSONL = "application/jsonl"
