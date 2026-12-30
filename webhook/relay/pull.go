package relay

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/relayseal"
)

// maxPullWait is the longest wait a pull may ask for, in seconds.
const maxPullWait = 25

// pullQuery is the query of a pull. Without "after" the cursor is zero.
type pullQuery struct {
	after cursor
	wait  time.Duration
}

// readPullQuery reads the query of a pull. It is
// application/x-www-form-urlencoded as WHATWG defines it, but a bad escape
// and bytes that are not UTF-8 are refused, not replaced. url.ParseQuery
// refuses a ";", an ordinary character here, and tells no bad escape from
// it. The errors come in one order, whatever the order of the parameters: an
// escape, then "after", then "wait".
func readPullQuery(raw string) (pullQuery, *apiError) {
	var after, wait []string
	for pair := range strings.SplitSeq(raw, "&") {
		name, value, _ := strings.Cut(pair, "=")
		name, okName := formDecode(name)
		value, okValue := formDecode(value)
		if !okName || !okValue {
			return pullQuery{}, badRequest("the query has a malformed escape")
		}
		switch name {
		case "after":
			after = append(after, value)
		case "wait":
			wait = append(wait, value)
		}
	}
	var q pullQuery
	var ok bool
	if len(after) > 0 {
		if q.after, ok = parseCursor(after[0]); !ok || len(after) > 1 {
			return pullQuery{}, badRequest(`the parameter "after" is not a cursor`)
		}
	}
	if len(wait) > 0 {
		if q.wait, ok = parseWait(wait[0]); !ok || len(wait) > 1 {
			return pullQuery{}, badRequest(`the parameter "wait" must be 0 to 25`)
		}
	}

	return q, nil
}

// parseWait reads one or two ASCII digits, 0 to maxPullWait.
func parseWait(s string) (time.Duration, bool) {
	if s == "" || len(s) > 2 {
		return 0, false
	}
	n := 0
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
		n = n*10 + int(s[i]-'0')
	}

	return time.Duration(n) * time.Second, n <= maxPullWait
}

// formDecode decodes a name or a value of a query.
func formDecode(s string) (string, bool) {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '%':
			if i+2 >= len(s) {
				return "", false
			}
			high, okHigh := unhex(s[i+1])
			low, okLow := unhex(s[i+2])
			if !okHigh || !okLow {
				return "", false
			}
			out = append(out, high<<4|low)
			i += 2
		case '+':
			out = append(out, ' ')
		default:
			out = append(out, s[i])
		}
	}

	return string(out), utf8.Valid(out)
}

func unhex(c byte) (byte, bool) {
	switch {
	case '0' <= c && c <= '9':
		return c - '0', true
	case 'a' <= c && c <= 'f':
		return c - 'a' + 10, true
	case 'A' <= c && c <= 'F':
		return c - 'A' + 10, true
	default:
		return 0, false
	}
}

const (
	pathEvents = "/relay/v1/events/next"
	// cursorHeader is the cursor of the event in the answer or, without
	// one, the cursor for the next pull.
	cursorHeader = "X-Mono-Relay-Cursor"
	// pullGrace is how long after its wait a pull has to write its answer.
	pullGrace = time.Second
)

var (
	errOnlyKeysPull = &apiError{status: http.StatusForbidden, code: "FORBIDDEN", text: "only a relay key can pull events"}
	errInProgress   = &apiError{
		status: http.StatusConflict, code: "PULL_IN_PROGRESS",
		text: "the key already has a pull waiting", retryAfter: time.Second,
	}
)

// pull answers GET /relay/v1/events/next.
func (r *Relay) pull(w http.ResponseWriter, req *http.Request, cred credential) {
	if cred.kind != credKey {
		writeError(w, errOnlyKeysPull)

		return
	}
	q, aerr := readPullQuery(req.URL.RawQuery)
	if aerr != nil {
		writeError(w, aerr)

		return
	}
	extendDeadlines(w, req, q.wait+pullGrace)
	// The key's turn is over before the answer is written: the next pull
	// may come as soon as the client has it, and a slow client does not
	// keep the turn.
	got, lost, aerr := r.nextEvent(req.Context(), cred.key.ID, q)
	if aerr != nil {
		writeError(w, aerr)
	} else {
		writePulled(w, got)
	}
	if len(lost) > 0 {
		// OnError may be slow: by now the turn is free, and the client gets
		// its answer first, before the write deadline.
		_ = http.NewResponseController(w).Flush()
		r.reportLosses(lost)
	}
}

// writePulled writes a pullEvent or a pullEmpty.
func writePulled(w http.ResponseWriter, got pulled) {
	h := w.Header()
	h.Set(cursorHeader, got.cursor.String())
	if got.kind == pullEmpty {
		w.WriteHeader(http.StatusNoContent)

		return
	}
	h.Set("Content-Type", "application/json")
	h.Set("Content-Length", strconv.Itoa(len(got.fwd.body)))
	h.Set("X-Sign", got.fwd.sign)
	if got.fwd.keyID != "" {
		h.Set("X-Key-Id", got.fwd.keyID)
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(got.fwd.body)
}

// nextEvent finds the next event of the key, waiting for one as long as q
// asks. The result is a pullEvent or a pullEmpty. What the mailboxes
// dropped meanwhile is for the caller to report, whatever the result:
// OnError must not run while the key's turn is taken.
func (r *Relay) nextEvent(ctx context.Context, key string, q pullQuery) (_ pulled, lost []mailLoss, _ *apiError) {
	// Set before the first look, so that the wait counts from here.
	end := time.NewTimer(q.wait)
	defer end.Stop()
	turn, lost, aerr := r.beginPull(key)
	if aerr != nil {
		return pulled{}, lost, aerr
	}
	defer turn.end()
	for last := false; ; {
		got, skipped := r.api.pullStep(turn, q.after)
		lost = append(lost, skipped...)
		switch got.kind {
		case pullEvent:
			return got, lost, nil
		case pullAhead:
			return pulled{}, lost, badRequest("the cursor is ahead of the relay")
		case pullGone:
			return pulled{}, lost, errForbidden
		case pullStopped:
			return pulled{}, lost, errShuttingDown
		case pullEmpty:
			if last {
				return got, lost, nil
			}
		}
		select {
		case <-turn.wake():
		case <-end.C:
			last = true
		case <-ctx.Done():
			// The client has gone, or the server gives the request no more
			// time: then this is the end of the wait.
			last = true
		}
	}
}

// beginPull takes the key's turn. The key is looked up under the same hold
// of api.mu as its mailbox is made: a revocation, which removes the
// mailbox, comes before both or after both. The losses, of any key, are for
// the caller to report also when there is no turn.
func (r *Relay) beginPull(key string) (*pullTurn, []mailLoss, *apiError) {
	a := r.api
	now := time.Now()
	a.mu.RLock()
	k := a.keys[key]
	if k == nil || k.expired(now) {
		a.mu.RUnlock()

		return nil, nil, errForbidden
	}
	turn, lost, err := a.mail.begin(key, now, newTargetID)
	a.mu.RUnlock()
	switch {
	case errors.Is(err, errPullBusy):
		return nil, lost, errInProgress
	case err != nil:
		return nil, lost, errShuttingDown
	}

	return turn, lost, nil
}

// pullStep checks access and reads the mailbox under the same lock, so a
// revocation cannot begin in between. While the revocation of the key is
// being saved a pull that has looked before finds nothing: it waits on, and
// gets the events if the save fails. One that has not is refused.
func (a *api) pullStep(turn *pullTurn, after cursor) (pulled, []mailLoss) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.stopping() {
		return pulled{kind: pullStopped}, nil
	}
	now := time.Now()
	k := a.queueKey(turn.key)
	if k == nil || k.expired(now) {
		return pulled{kind: pullGone}, nil
	}
	if a.keys[turn.key] == nil {
		return turn.withhold(now), nil
	}

	return turn.step(after, now, func(f *forward) bool { return k.meta.scope.matches(&f.event) })
}

// pullKeys returns the keys whose mailbox gets e. a.mu is held.
func (a *api) pullKeys(e *event, now time.Time) []string {
	return slices.DeleteFunc(a.mail.keys(), func(id string) bool {
		k := a.queueKey(id)

		return k == nil || k.expired(now) || !k.meta.scope.matches(e)
	})
}

// isPulled reports whether a mailbox gets e.
func (r *Relay) isPulled(e *event) bool {
	a := r.api
	if a == nil {
		return false
	}
	a.mu.RLock()
	defer a.mu.RUnlock()

	return len(a.pullKeys(e, time.Now())) > 0
}

// pushMail puts f in the mailboxes that get it, and reports whether there
// was one. Relay.gate and a.mu are held.
func (a *api) pushMail(f *forward, now time.Time) (taken bool, lost []mailLoss) {
	// First, so that a mailbox about to be removed does not count.
	lost = a.mail.dropIdle(now)
	keys := a.pullKeys(&f.event, now)

	return len(keys) > 0, append(lost, a.mail.push(keys, f, now)...)
}

func (r *Relay) reportLosses(lost []mailLoss) {
	for _, l := range lost {
		r.reportError(l.err())
	}
}

// extendDeadlines sets the deadlines of req anew, d from now but not
// shorter than the server's own ReadTimeout and WriteTimeout. The read
// deadline counts too: net/http reads on during a request, to see the client
// leave, and a timeout there ends the request's context. A deadline is set
// only where the server has a timeout, because over HTTP/1.1 it would
// otherwise apply where there was none. One that middleware has set cannot
// be read: it is replaced then, whether it was longer or shorter.
func extendDeadlines(w http.ResponseWriter, req *http.Request, d time.Duration) {
	srv, _ := req.Context().Value(http.ServerContextKey).(*http.Server)
	if srv == nil {
		return
	}
	// A ResponseWriter that cannot do it keeps the server's deadlines.
	c := http.NewResponseController(w)
	now := time.Now()
	if srv.ReadTimeout > 0 {
		_ = c.SetReadDeadline(now.Add(max(srv.ReadTimeout, d)))
	}
	if srv.WriteTimeout > 0 {
		_ = c.SetWriteDeadline(now.Add(max(srv.WriteTimeout, d)))
	}
}

// CheckMaxBody returns an error when [APIOptions.MaxPullBytes] is less than
// n, the largest body a webhook.Handler lets through. webhook.NewHandler
// calls it; its first parameter keeps it for this module.
func (r *Relay) CheckMaxBody(_ relayseal.Seal, n int64) error {
	if r == nil || r.api == nil || n <= r.api.mail.maxBytes {
		return nil
	}

	return fmt.Errorf("%w: MaxPullBytes is less than the MaxBodyBytes of the webhook.Handler", ErrInvalidAPIOptions)
}
