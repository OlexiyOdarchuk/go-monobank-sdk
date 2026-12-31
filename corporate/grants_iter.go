package corporate

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"net/http"
	"sync"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/retry"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/rowerr"
)

// ErrGrantCursorRepeated ends [Client.GrantsIter] when the bank returns a
// cursor that the walk has already used: going on would read the same pages
// again.
var ErrGrantCursorRepeated = errors.New("corporate: the bank returned a grant cursor that was already used")

// maxGrantsLimit is the largest page of [Client.Grants].
const maxGrantsLimit = 100

// GrantsIter reads all active grants, newest first, page by page.
//
//	for g, err := range cli.GrantsIter(ctx) {
//		if err != nil {
//			return err
//		}
//		process(g)
//	}
//
// A row that cannot be read gives a [monobank.RowError] after the grants of its
// page, and the walk goes on. The loop above stops there; to read the rest, go on
// after such an error. Any other error is the last element and ends the walk
// early, so the rest was not read; the grants before it are valid. A cursor that
// the bank returns a second time is [ErrGrantCursorRepeated]. Each range over the sequence starts from the
// first page.
//
// The bank allows 10 requests a minute per X-Key-Id, and every one counts,
// retries and refused ones included. GrantsIter keeps to that: before a
// request that would be the 11th in a minute it waits, until ctx ends. If
// ctx has a deadline before the end of the wait, the error comes at once and
// matches [context.DeadlineExceeded]. Calls of [Client.Grants] on the same
// client are counted too, though Grants itself never waits; another client or
// process with the same key is not. Ten pages hold 1000 grants, so a shorter
// list needs no wait.
func (c *Client) GrantsIter(ctx context.Context) iter.Seq2[GrantInfo, error] {
	return func(yield func(GrantInfo, error) bool) {
		var (
			cursor string
			used   = map[string]bool{}
		)
		for {
			page, err := c.grantsPage(ctx, maxGrantsLimit, cursor, c.grantsPace.wait)
			if page == nil {
				_ = yield(GrantInfo{}, err)

				return
			}
			for i := range page.Grants {
				if !yield(page.Grants[i], nil) {
					return
				}
			}
			rows := rowerr.Of(err)
			for _, row := range rows {
				if !yield(GrantInfo{}, row) {
					return
				}
			}
			if err != nil && rows == nil {
				_ = yield(GrantInfo{}, err)

				return
			}
			if page.NextCursor == nil {
				return
			}
			cursor = *page.NextCursor
			if used[cursor] {
				_ = yield(GrantInfo{}, ErrGrantCursorRepeated)

				return
			}
			used[cursor] = true
		}
	}
}

const (
	grantsPerMinute = 10
	// grantsWindow is a minute and a margin: the bank counts requests when
	// they arrive, and a later one can take less time to get there.
	grantsWindow = time.Minute + time.Second
)

// grantsPace remembers when the last requests for grants were sent.
type grantsPace struct {
	mu   sync.Mutex
	sent []time.Time // at most grantsPerMinute, oldest first
}

// note records a request made at now without waiting.
func (p *grantsPace) note(now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.add(now)
}

func (p *grantsPace) add(now time.Time) {
	p.sent = append(p.sent, now)
	if extra := len(p.sent) - grantsPerMinute; extra > 0 {
		p.sent = p.sent[extra:]
	}
}

// wait blocks until one more request keeps to the limit, and records it.
func (p *grantsPace) wait(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		pause := p.take(time.Now())
		if pause <= 0 {
			return nil
		}
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < pause {
			return fmt.Errorf("the next request may be sent in %v, after the deadline: %w",
				pause.Round(time.Second), context.DeadlineExceeded)
		}
		timer := time.NewTimer(pause)
		select {
		case <-ctx.Done():
			timer.Stop()

			return ctx.Err()
		case <-timer.C:
		}
	}
}

// take records a request made at now and returns 0, or returns how long to
// wait.
func (p *grantsPace) take(now time.Time) time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.sent) == grantsPerMinute {
		if pause := grantsWindow - now.Sub(p.sent[0]); pause > 0 {
			return pause
		}
	}
	p.add(now)

	return 0
}

// pacedAuth calls pace before it signs. The client authorizes every attempt,
// so retries are counted, and the wait does not make X-Time old.
type pacedAuth struct {
	auth.Authorizer
	pace func(context.Context) error
}

func (a pacedAuth) SetAuth(r *http.Request) error {
	if err := a.pace(r.Context()); err != nil {
		// Final, as for the client's own limiter: before a retry the error
		// keeps the bank's last answer.
		return &retry.Final{Err: fmt.Errorf("corporate: the limit of %d requests for grants a minute: %w", grantsPerMinute, err)}
	}

	return a.Authorizer.SetAuth(r)
}
