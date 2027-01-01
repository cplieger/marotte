package httpreply

import (
	"cmp"
	"log/slog"
	"net/http"
	"strings"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/marotte/internal/conditions"
	"github.com/cplieger/marotte/internal/store"
)

// awayRetrySeconds is how often marotte looks for a store or a key file that is back.
const awayRetrySeconds = "10"

// ownWords are for an answer that conditions.Detail has no sentence for, or one about a longer time.
var ownWords = map[string]string{
	store.Unreadable:        "marotte cannot open one of its databases. Its log says why. Bring a backup back, or restart marotte once the cause is gone.",
	sqlitestore.CondFailing: "The disk takes nothing more. Look at its free space.",
}

// Away reports whether err only says that marotte's data or its key file is away, full or shut, with the code of that and
// the sentence that helps. The same request can pass later, so its answer is a 503.
func Away(err error) (code, says string, is bool) {
	if code, is = store.Refusal(err); !is {
		return "", "", false
	}
	return code, cmp.Or(ownWords[code], conditions.Detail(code)), true
}

// WriteAway answers such an err with 503, the code and clientMsg with the sentence behind it, and reports whether it was
// one.
func WriteAway(w http.ResponseWriter, clientMsg string, err error) bool {
	code, says, is := Away(err)
	if !is {
		return false
	}
	slog.Warn("httpreply: marotte's data or its key file is away", "code", code, "client_msg", clientMsg, "error", err)
	if clientMsg = strings.TrimRight(clientMsg, "."); clientMsg != "" {
		says = clientMsg + ". " + says
	}
	RetryAway(w)
	httpserver.WriteJSONStatus(w, http.StatusServiceUnavailable, ErrorJSONWithCode(says, code))
	return true
}

// WriteNotSaved answers a save that failed with a code of its own: 503 with the sentence that helps behind clientMsg when
// err is Away, else 500.
func WriteNotSaved(w http.ResponseWriter, clientMsg, code string, err error) {
	status := http.StatusInternalServerError
	if _, says, is := Away(err); is {
		status, clientMsg = http.StatusServiceUnavailable, strings.TrimRight(clientMsg, ".")+". "+says
		RetryAway(w)
	}
	httpserver.WriteJSONStatus(w, status, ErrorJSONWithCode(clientMsg, code))
}

// RetryAway sets when to try again after an Away.
func RetryAway(w http.ResponseWriter) { w.Header().Set("Retry-After", awayRetrySeconds) }
