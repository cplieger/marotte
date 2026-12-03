package command

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/cplieger/marotte/internal/apicaller"
	"github.com/cplieger/marotte/internal/marotte"
)

// contextEditor edits a chat session's context files, the paths KAS re-reads before every prompt.
type contextEditor interface {
	// EditContext runs edit on the chat's session, opening one when none is resident. It answers ErrChatNotFound for
	// a chat with no record, ErrBotContextOwned for an add, remove or clear on a started Bot, BotDraftRefusal's
	// error for a draft, and any other error when the record could not be read or the session could not be opened. A path KAS or marotte refused is a line of the result, not an error.
	EditContext(ctx context.Context, chatID marotte.ChatID, edit marotte.EditContextCommand) (marotte.EditContextResult, error)
}

// ErrBotContextOwned refuses a context edit on a started Bot: its one context file is its memory file, which its
// Memory setting keeps.
var ErrBotContextOwned = errors.New("this Bot's context is its memory file, which the Bot's Memory setting keeps, so /context can only show it")

// errContextAddOwnerOnly refuses a program's add: a pin is re-read into every prompt, so only the page adds one.
var errContextAddOwnerOnly = errors.New("/context add is sent from marotte's page; a program cannot pin a file")

var errContextNoSession = errors.New("this chat's session did not open, so its context was not changed")

// maxContextPathBytes is Linux's PATH_MAX: no longer path names a file.
const maxContextPathBytes = 4096

// cmdEditContext runs one /context form on the chat's session and answers each path's outcome.
func cmdEditContext(ctx context.Context, editor contextEditor, cmd *marotte.ClientCommand) (any, error) {
	if err := requireChatID(cmd); err != nil {
		return nil, err
	}
	var p marotte.EditContextCommand
	if err := json.Unmarshal(cmd.Payload, &p); err != nil {
		return nil, StatusError(http.StatusBadRequest, ErrInvalidPayload)
	}
	if err := validEditContext(&p); err != nil {
		return nil, StatusError(http.StatusBadRequest, err)
	}
	if cmd.From != nil && p.Subcommand == marotte.SessionContextAdd {
		slog.Warn("command refused: a context add from a program", "chat", cmd.ChatID)
		return nil, StatusErrorReason(http.StatusForbidden, apicaller.ReasonOwnerOnly, errContextAddOwnerOnly)
	}
	res, err := editor.EditContext(ctx, cmd.ChatID, p)
	switch {
	case err == nil:
		return res, nil
	case errors.Is(err, ErrChatNotFound):
		return nil, StatusError(http.StatusNotFound, ErrChatNotFound)
	case errors.Is(err, ErrBotContextOwned):
		return nil, StatusErrorReason(http.StatusConflict, "bot_context", ErrBotContextOwned)
	}
	if _, _, ok := StatusOf(err); ok {
		return nil, err
	}
	// The door's own error names marotte's internals; the client shows the reason verbatim.
	slog.Warn("context edit: no session to edit", "chat", cmd.ChatID, keyError, err)
	return nil, StatusError(http.StatusBadGateway, errContextNoSession)
}

func validEditContext(p *marotte.EditContextCommand) error {
	switch p.Subcommand {
	case marotte.SessionContextAdd, marotte.SessionContextRemove:
	case marotte.SessionContextClear, marotte.SessionContextShow:
		if len(p.Paths) > 0 || p.Force {
			return fmt.Errorf("%w: /context %s takes no paths", ErrInvalidPayload, p.Subcommand)
		}
		return nil
	default:
		return fmt.Errorf("%w: subcommand must be add, remove, clear or show", ErrInvalidPayload)
	}
	if p.Force && p.Subcommand != marotte.SessionContextAdd {
		return fmt.Errorf("%w: only /context add takes --force", ErrInvalidPayload)
	}
	if len(p.Paths) == 0 || len(p.Paths) > marotte.MaxContextPaths {
		return fmt.Errorf("%w: /context %s takes 1 to %d paths", ErrInvalidPayload, p.Subcommand, marotte.MaxContextPaths)
	}
	for _, path := range p.Paths {
		if strings.TrimSpace(path) == "" || len(path) > maxContextPathBytes {
			return fmt.Errorf("%w: a path is empty or longer than %d bytes", ErrInvalidPayload, maxContextPathBytes)
		}
	}
	return nil
}
