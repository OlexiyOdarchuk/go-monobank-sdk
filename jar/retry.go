package jar

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/retry"
)

// WithRetry changes the automatic retry of temporary failures, which is
// on without this option: 3 attempts in total, the first one included,
// with a base delay of 500 ms and a maximum of 30 s, as in the shared
// client of the SDK ([monobank.WithRetry]). The pause before a retry is
// what the response asks for in Retry-After, or else a random time
// between a half and the whole of baseDelay * 2^(retry-1), capped at
// maxDelay.
//
// WithRetry(1, 0, 0) turns retries off. Do that when something of your
// own already repeats requests, such as the client of [WithHTTPClient]:
// the attempts of the two layers multiply.
//
// attempts counts the first request too. 0 restores all three defaults,
// whatever the delays; a negative number turns retries off, as 1 does. A
// baseDelay or maxDelay that is not positive keeps the value set by an
// earlier WithRetry, else the default.
//
// [Client.ByLongID], a GET, and [Client.ByShortID], a POST, are both
// retried. The bank does not document the endpoint of [Client.ByShortID].
// As far as the SDK has seen it only looks a jar up, so the SDK treats it
// as safe to repeat, and it may be sent more than once, with the same body
// each time. An answer other than a 429 or a 5xx is returned as it is, a
// 404 and a 200 that reports an error among them, and so is one that breaks
// off. A failure of the network is retried too: a refused connection or a
// timeout, and also one that will not pass by itself, such as a certificate
// that is not trusted.
//
// Each attempt has its own timeout (that of [WithHTTPClient], 60 s by
// default), so bound the whole call with a context deadline. Without one,
// a Retry-After of 30 s on every answer means 3 requests and 60 s of
// pauses.
//
// A pause that would last until the context's deadline or longer is not
// slept: the call returns at once, with an error that wraps both
// [context.DeadlineExceeded] and the failure of the last attempt. If the
// context ends while the call waits to retry, the error wraps that error
// and the failure in the same way.
//
// maxDelay caps every backoff sleep. When the server asks for a wait in
// Retry-After, that wait is slept if it is at most maxDelay; a longer one
// ends the retries and the error of the last answer is returned at once,
// since retrying sooner would only get the same answer. "Retry-After: 0"
// or a past date still waits at least 50 ms. The wait itself is not
// reported: [APIError] has no field for it.
func WithRetry(attempts int, baseDelay, maxDelay time.Duration) Option {
	return func(c *Client) { c.retry = c.retry.With(attempts, baseDelay, maxDelay) }
}

// isTransientStatus reports whether an answer with this status is worth
// asking for again: the limit, and the server's own failures.
func isTransientStatus(code int) bool {
	return code == http.StatusTooManyRequests || (code >= 500 && code <= 599)
}

// networkFailure is the error of an attempt that got no whole answer. Both
// lookups change nothing, so it is worth another one unless the caller ended
// the call.
func networkFailure(ctx context.Context, doing string, err error) error {
	err = fmt.Errorf("jar: %s: %w", doing, err)
	if ctx.Err() != nil {
		return err
	}

	return &retry.Transient{RetryAfter: retry.NoHint, Cause: err}
}
