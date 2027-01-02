package httpreply

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/marotte/internal/conditions"
	"github.com/cplieger/marotte/internal/store"
)

func TestServerError_TellsDataThatIsAway(t *testing.T) {
	for code, err := range map[string]error{
		sqlitestore.CondLost: fmt.Errorf("%w: %w", store.ErrNoSetup, sqlitestore.ErrLost), sqlitestore.CondGone: sqlitestore.ErrGone,
		sqlitestore.CondUnknown: sqlitestore.ErrUnknown, string(httpwire.CodeStoreFull): sqlitestore.ErrFull, sqlitestore.CondFailing: sqlitestore.ErrDisk, sqlitestore.CondUnreadable: store.ErrUnavailable,
	} {
		rec := httptest.NewRecorder()
		ServerError(rec, "the chat could not be saved", fmt.Errorf("save: %w", err))
		says := cmp.Or(ownWords[code], conditions.Detail(code))
		if body := rec.Body.String(); rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") == "" ||
			!strings.Contains(body, `"code":"`+code+`"`) || !strings.Contains(body, "the chat could not be saved. "+says) {
			t.Errorf("%v = %d %s, want 503 with %s and what helps", err, rec.Code, body, code)
		}
	}
	rec := httptest.NewRecorder()
	why := errors.Join(errors.New("the key"), fmt.Errorf("its store: %w", sqlitestore.ErrGone))
	if ServerError(rec, "not saved: "+sqlitestore.ErrGone.Error()+".", why); strings.Contains(rec.Body.String(), conditions.Detail(sqlitestore.CondGone)) {
		t.Errorf("an answer that says why already = %s", rec.Body)
	}
	rec = httptest.NewRecorder()
	if ServerError(rec, "the chat could not be saved", errors.New("a bug")); rec.Code != http.StatusInternalServerError {
		t.Errorf("another error = %d, want 500", rec.Code)
	}
}
