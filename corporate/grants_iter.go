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
// An error is the last element: the grants before it are valid, and the rest
// was not read. A cursor that the bank returns a second time is
// [ErrGrantCursorRepeated]. Each range over the sequence starts from the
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
//
// GrantsIter is not in the [API] interface.
func (c *Client) GrantsIter(ctx context.Context) iter.Seq2[GrantInfo, error] {
	return func(yield func(GrantInfo, error) bool) {
		cursor, used := "", map[string]bool{}
		for {
			page, err := c.grantsPage(ctx, maxGrantsLimit, cursor, c.grantsPace.wait)
			if err != nil {
				_ = yield(GrantInfo{}, err)

				return
			}
			for i := range page.Grants {
				if !yield(page.Grants[i], nil) {
					return
				}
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

// note records a request without waiting.
func (p *grantsPace) note(context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.add(time.Now())

	return nil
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
		pause := p.take()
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

// take records a request and returns 0, or returns how long to wait.
func (p *grantsPace) take() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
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
		return fmt.Errorf("the limit of %d requests for grants a minute: %w", grantsPerMinute, err)
	}

	return a.Authorizer.SetAuth(r)
}
