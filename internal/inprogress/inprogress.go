// Package inprogress counts the deliveries a webhook handler is processing,
// so that a program can wait for them before it ends.
package inprogress

import (
	"context"
	"fmt"
	"sync"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/nilctx"
)

// Counter counts the deliveries being processed. The zero value is ready to
// use. A Counter must not be copied after first use.
type Counter struct {
	mu sync.Mutex
	n  int
	// none is closed when n goes back to 0. It is nil until somebody waits.
	none chan struct{}
}

// Begin counts a delivery until end is called, once. Defer end, so that a
// panic ends the count too.
func (c *Counter) Begin() (end func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n++

	return c.end
}

func (c *Counter) end() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.endLocked()
}

func (c *Counter) endLocked() {
	c.n--
	if c.n == 0 && c.none != nil {
		close(c.none)
		c.none = nil
	}
}

// running is the count and, unless it is 0, what is closed when it gets
// there.
func (c *Counter) running() (int, <-chan struct{}) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.n > 0 && c.none == nil {
		c.none = make(chan struct{})
	}

	return c.n, c.none
}

// Wait waits until no delivery is counted, also when more of them begin
// meanwhile, or until ctx ends. The error then wraps ctx.Err() and says how
// many are left; pkg is its prefix. When nothing is counted it is nil, even
// if ctx has ended.
func (c *Counter) Wait(ctx context.Context, pkg string) error {
	for {
		n, none := c.running()
		if n == 0 {
			return nil
		}
		if err := nilctx.Err(ctx); err != nil {
			return fmt.Errorf("%s: deliveries still being processed: %d: %w", pkg, n, err)
		}
		select {
		case <-none:
		case <-ctx.Done():
		}
	}
}
