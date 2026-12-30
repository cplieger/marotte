package mcp

import (
	"bytes"
	"context"
	"log/slog"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
)

// captureSlog redirects slog.Default to an in-memory Debug buffer for the test and restores it on
// cleanup, for tests whose only observable effect is a log line.
func captureSlog(t *testing.T) *bytes.Buffer {
	t.Helper()
	buf := &bytes.Buffer{}
	capture.SwapDefault(t, slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	return buf
}

// importOf is a parsed paste of servers, each at its own place in the paste.
func importOf(servers ...*Server) *importRequest {
	req := &importRequest{}
	for i, sv := range servers {
		req.addServer(sv, i+1)
	}
	return req
}

type fakeSecretCall struct {
	client OAuthClient
	secret string
}

// fakeSecretSetter records each hand-off and answers err.
type fakeSecretSetter struct {
	err   error
	calls []fakeSecretCall
}

func (f *fakeSecretSetter) SetMCPClientSecret(_ context.Context, client OAuthClient, secret string) error {
	f.calls = append(f.calls, fakeSecretCall{client: client, secret: secret})
	return f.err
}
