package git

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/httpreply"
)

// requirePOST writes a 405 if the method isn't POST and returns false.
// Returns true when the caller should proceed.
func requirePOST(w http.ResponseWriter, r *http.Request) bool {
	return httpreply.RequireMethod(w, r, http.MethodPost)
}

// decodePostBody enforces the JSON body cap (httpserver.MaxJSONBody) and decodes into v; on failure it
// writes a 400 with msg and returns false. Method checks are requirePOST's.
func decodePostBody(w http.ResponseWriter, r *http.Request, v any, decodeErrMsg string) bool {
	return httpreply.DecodeBody(w, r, v, decodeErrMsg)
}

// decodePostBodyOptional enforces the body cap and decodes into v; an absent body is allowed (v
// stays zero) because push/pull/stash name no required field. A malformed body writes a 400 and an
// oversize one a 413, and both return false.
func decodePostBodyOptional(w http.ResponseWriter, r *http.Request, v any) bool {
	return httpreply.DecodeBodyOptional(w, r, v)
}

// writeCmdResult writes a git-command result: {jsonKeyOutput: clientBlock(out)} on success,
// {"error": clientBlock(errMsg)} on failure, errMsg being the subprocess output when non-empty,
// else err.Error(). The output field is omitted on failure so partial stdout is not mistaken for
// success.
func writeCmdResult(w http.ResponseWriter, out string, err error) {
	if err != nil {
		httpserver.WriteJSON(w, httpreply.ErrorJSON(clientBlock(cmdFailure(out, err))))
		return
	}
	httpserver.WriteJSON(w, map[string]string{jsonKeyOutput: clientBlock(out)})
}

// cmdFailure is the Git failure text a client or log sees, before its emit helper redacts it:
// gitCmd's failure output (stdout then stderr) when present, else the error, so an empty stream
// never yields a message ending at a colon.
func cmdFailure(out string, err error) string {
	if strings.TrimSpace(out) != "" {
		return out
	}
	return err.Error()
}

// Credentials come from the credential helper marotte registers per connected forge in
// ~/.gitconfig, so no per-call env injection is needed.
func gitCmdWithCreds(ctx context.Context, timeout time.Duration, dir, _ string, args ...string) (string, error) {
	tctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return cmdOutput(gitExec(tctx, dir, args...))
}
