package agent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/marotte"
)

// engineSlowRetryAfter is the Retry-After, in seconds, of a listing or a launch the engine did not answer in time.
const engineSlowRetryAfter = 10

// recipeListPatience is how long the recipe list waits on a fresh listing before it answers the held catalog: a
// healthy engine lists about forty recipes in a second. A var so a test can shorten it.
var recipeListPatience = 5 * time.Second

var (
	// errRecipeListSlow is a listing the engine did not answer, past its deadline or because it exited: retryable,
	// not a refusal.
	errRecipeListSlow = errors.New("the recipe list is still loading, try again in a few seconds")
	// errEngineSlow is a launch the engine did not answer in time before the run was created (unanswered).
	errEngineSlow          = errors.New("the agent engine is busy, try again in a few seconds")
	errUnknownRecipe       = errors.New("unknown recipe source")
	errMissingRecipeSource = errors.New("missing recipe source")
	errAgentNameInvalid    = errors.New("invalid agent name")
	errAgentPromptRequired = errors.New("an agent run needs a prompt")
)

// recipeCatalog shares one listRecipes call among concurrent readers and holds its last answer. KAS reports a catalog
// change (recipes_changed, which makes the hold stale) only through a session opened with workflows on, so even a
// fresh hold can lag; a launch still reads its recipe from the hold (launchRecipe), because KAS's workflow/new
// validates the source itself, while a schedule save reads live.
type recipeCatalog struct {
	flight *recipeListing
	// refreshed tells the recipe list to read again once a fresh hold replaces a stale one it answered; nil tells
	// nobody.
	refreshed func()
	held      []marotte.Recipe
	// gen counts invalidations and heldGen is the gen the held listing began in: the hold is fresh while they match,
	// and a listing that began before the hold's never replaces it.
	gen, heldGen uint64
	mu           sync.Mutex
	shownStale   bool
}

// recipeListing is one listRecipes call in flight; done closes once recipes and err are set.
type recipeListing struct {
	done    chan struct{}
	err     error
	recipes []marotte.Recipe
}

// invalidate makes the held catalog stale and detaches the listing in flight, whose waiters still get its answer, so
// a reader after a reported change starts a listing of its own.
func (c *recipeCatalog) invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gen++
	c.flight = nil
}

// heldCatalog is the held catalog, nil when there is none, and whether a change was reported since its listing began.
func (c *recipeCatalog) heldCatalog() (held []marotte.Recipe, stale bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.held, c.heldGen != c.gen
}

// live joins or starts the one listing, never answering the hold. list runs on lt's context, never on a caller's,
// so a caller walking away does not fail the others; each caller waits only as long as its ctx.
func (c *recipeCatalog) live(
	ctx context.Context, lt *lifetime, list func(context.Context) ([]marotte.Recipe, error),
) ([]marotte.Recipe, error) {
	c.mu.Lock()
	f, err := c.joinLocked(lt, list)
	c.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return f.wait(ctx)
}

// display is live for the recipe list a person opens, answering the hold, fresh or stale, when there is one, once
// the listing has run patience long or ran out of time. stale reports a stale hold answered.
func (c *recipeCatalog) display(
	ctx context.Context, lt *lifetime, list func(context.Context) ([]marotte.Recipe, error), patience time.Duration,
) (recipes []marotte.Recipe, stale bool, err error) {
	c.mu.Lock()
	held, heldStale := c.held, c.heldGen != c.gen
	f, err := c.joinLocked(lt, list)
	c.mu.Unlock()
	if err != nil {
		return nil, false, err
	}
	if held == nil {
		recipes, err = f.wait(ctx)
		return recipes, false, err
	}
	t := time.NewTimer(patience)
	defer t.Stop()
	select {
	case <-f.done:
		if errors.Is(f.err, errRecipeListSlow) {
			return c.answerHeld(held, heldStale)
		}
		return f.recipes, false, f.err
	case <-t.C:
		return c.answerHeld(held, heldStale)
	case <-ctx.Done():
		return nil, false, classifyRecipeListErr(ctx.Err())
	}
}

func (c *recipeCatalog) answerHeld(held []marotte.Recipe, stale bool) ([]marotte.Recipe, bool, error) {
	if stale {
		c.mu.Lock()
		c.shownStale = true
		c.mu.Unlock()
	}
	return held, stale, nil
}

// joinLocked returns the listing in flight, starting one when there is none. c.mu is held.
func (c *recipeCatalog) joinLocked(
	lt *lifetime, list func(context.Context) ([]marotte.Recipe, error),
) (*recipeListing, error) {
	if c.flight != nil {
		return c.flight, nil
	}
	f := &recipeListing{done: make(chan struct{})}
	gen := c.gen
	if !lt.goUnlessDraining(func() { c.run(lt.shutdownCtx, f, gen, list) }) {
		return nil, errRuntimeDraining
	}
	c.flight = f
	return f, nil
}

func (f *recipeListing) wait(ctx context.Context) ([]marotte.Recipe, error) {
	select {
	case <-f.done:
		return f.recipes, f.err
	case <-ctx.Done():
		return nil, classifyRecipeListErr(ctx.Err())
	}
}

func (c *recipeCatalog) run(
	bg context.Context, f *recipeListing, gen uint64, list func(context.Context) ([]marotte.Recipe, error),
) {
	cctx, cancel := context.WithTimeout(bg, sessionListTimeout)
	defer cancel()
	recipes, err := list(cctx)
	if recipes == nil && err == nil {
		recipes = []marotte.Recipe{}
	}
	f.recipes, f.err = recipes, classifyRecipeListErr(err)
	c.mu.Lock()
	if c.flight == f {
		c.flight = nil
	}
	if err == nil && gen >= c.heldGen {
		c.held, c.heldGen = recipes, gen
	}
	refreshed := c.shownStale && c.heldGen == c.gen
	if refreshed {
		c.shownStale = false
	}
	c.mu.Unlock()
	close(f.done)
	if refreshed && c.refreshed != nil {
		c.refreshed()
	}
}

func classifyRecipeListErr(err error) error {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, marotte.ErrBridgeExited) {
		return fmt.Errorf("%w: %w", errRecipeListSlow, err)
	}
	return err
}

// writeEngineSlow answers a listing or a launch the engine did not answer in time with 503 and a Retry-After,
// reporting whether err was one.
func writeEngineSlow(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, errRecipeListSlow):
		writeTryLater(w, errRecipeListSlow.Error(), recipeListSlowCode)
	case errors.Is(err, errEngineSlow):
		writeTryLater(w, errEngineSlow.Error(), engineSlowCode)
	default:
		return false
	}
	return true
}

func writeTryLater(w http.ResponseWriter, reason, code string) {
	w.Header().Set("Retry-After", strconv.Itoa(engineSlowRetryAfter))
	httpserver.WriteJSONStatus(w, http.StatusServiceUnavailable, httpreply.ErrorJSONWithCode(reason, code))
}

// The 503s' machine reasons, so a client branches on them rather than on the sentence.
const (
	recipeListSlowCode      = "recipe_list_slow"
	engineSlowCode          = "engine_slow"
	modelListUnreadableCode = "model_list_unreadable"
)
