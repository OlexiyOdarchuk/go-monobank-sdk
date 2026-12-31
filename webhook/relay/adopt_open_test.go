package relay

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/refusedtest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

const (
	unknownText = "the result is unknown, call AdoptExisting again: "
	// lostAnswer in a list of answers: the connection breaks once the
	// request was read.
	lostAnswer = 0
)

// sayUnknown checks that the text of an error of AdoptExisting and
// MayHaveBeenDone say the same, alone, wrapped and joined.
func sayUnknown(t *testing.T, err error, want bool) {
	t.Helper()
	require.Error(t, err)
	if want {
		assert.Contains(t, err.Error(), unknownText)
	} else {
		assert.NotContains(t, err.Error(), "unknown")
	}
	for _, e := range []error{
		err, fmt.Errorf("mine: %w", err), errors.Join(errState, err), errors.Join(err, errState),
	} {
		assert.Equal(t, want, monobank.MayHaveBeenDone(e), "%v", e)
	}
}

// answering returns a server that gives each answer in turn.
func answering(t *testing.T, answers []int) string {
	t.Helper()
	var sent atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _ = io.Copy(io.Discard, req.Body)
		status := answers[int(sent.Add(1))-1]
		if status == lostAnswer {
			panic(http.ErrAbortHandler)
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)

	return srv.URL
}

// The result is unknown when the client says so of the same answers.
func TestAdoptionMayHaveBeenDone(t *testing.T) {
	const (
		undone  = "the target is undone"
		kept    = "the target stays, the result is known"
		unknown = "the target stays, the result is unknown"
	)
	for name, tt := range map[string]struct {
		answers []int
		unsafe  bool  // WithUnsafeRetries
		dials   int32 // the connections made before one is refused, 0 for all
		refused bool  // no connection at all
		want    string
	}{
		"400":                     {answers: []int{400}, want: undone},
		"403":                     {answers: []int{403}, want: undone},
		"408":                     {answers: []int{408}, want: unknown},
		"429":                     {answers: []int{429}, want: kept},
		"500":                     {answers: []int{500}, want: unknown},
		"503":                     {answers: []int{503}, want: unknown},
		"201":                     {answers: []int{201}, want: unknown},
		"302":                     {answers: []int{302}, want: unknown},
		"lost":                    {answers: []int{lostAnswer}, want: unknown},
		"no connection":           {refused: true, want: kept},
		"429 to every attempt":    {answers: []int{429, 429, 429}, unsafe: true, want: kept},
		"429, 400":                {answers: []int{429, 400}, unsafe: true, want: kept},
		"500, 400":                {answers: []int{500, 400}, unsafe: true, want: unknown},
		"500, 429, 429":           {answers: []int{500, 429, 429}, unsafe: true, want: unknown},
		"429, 500, 400":           {answers: []int{429, 500, 400}, unsafe: true, want: unknown},
		"429, lost":               {answers: []int{429, lostAnswer}, unsafe: true, want: unknown},
		"500, then no connection": {answers: []int{500}, unsafe: true, dials: 1, want: unknown},
	} {
		t.Run(name, func(t *testing.T) {
			opts := func(func()) []monobank.Option {
				out := []monobank.Option{
					monobank.WithBaseURL(answering(t, tt.answers)), monobank.WithUnsafeRetries(tt.unsafe),
					monobank.WithRetry(3, time.Millisecond, time.Millisecond),
				}
				if tt.refused || tt.dials > 0 {
					out = append(out, monobank.WithHTTPClient(refusedtest.After(tt.dials)))
				}

				return out
			}
			c := personal.New("token", opts(nil)...)
			defer c.Close()
			assert.Equal(t, tt.want == unknown, monobank.MayHaveBeenDone(c.SetWebHook(t.Context(), adoptedInto)), "the client itself")
			adoptThrough(t, adoptedInto, "token", opts, func(t *testing.T, r *Relay, before []storedTarget, err error) {
				t.Helper()
				sayUnknown(t, err, tt.want == unknown)
				assert.NotContains(t, err.Error(), "nothing was sent")
				if tt.want == undone {
					assert.NotContains(t, err.Error(), "again")
					assert.Equal(t, before, adoptedTargets(r))

					return
				}
				assert.Contains(t, err.Error(), "call AdoptExisting again: ")
				after := adoptedTargets(r)
				require.Len(t, after, 1)
				assert.False(t, after[0].Paused, "adopted, whatever it was before")
			})
		})
	}
}

// A client of the user's own may make several calls and return the error of
// any, or not pass the ctx on: what may have been done stays unknown.
func TestAdoptionMayHaveBeenDoneThroughAnotherClient(t *testing.T) {
	own := errors.New("own request: reset")
	first := func(errs []error) error { return errs[0] }
	last := func(errs []error) error { return errs[len(errs)-1] }
	for name, tt := range map[string]struct {
		answers []int // one for each call
		noCtx   bool
		give    func(errs []error) error
		unknown bool
	}{
		"429 twice":                       {answers: []int{429, 429}, give: last},
		"lost, then 429":                  {answers: []int{lostAnswer, 429}, give: last, unknown: true},
		"429, then lost, the 429 is told": {answers: []int{429, lostAnswer}, give: first, unknown: true},
		"429, then a request of its own":  {answers: []int{429}, give: func([]error) error { return own }, unknown: true},
		"500 without the ctx":             {answers: []int{500}, noCtx: true, give: last, unknown: true},
		"429 without the ctx":             {answers: []int{429}, noCtx: true, give: last, unknown: true},
	} {
		t.Run(name, func(t *testing.T) {
			c := personal.New("token", monobank.WithBaseURL(answering(t, tt.answers)))
			defer c.Close()
			r := newAPIRelay(t, APIOptions{StateFile: filepath.Join(t.TempDir(), "relay.json")})
			fakeTargets(t, r)
			err := r.AdoptExisting(t.Context(), &customBank{adoptionBank{url: adoptedURL}, func(ctx context.Context, uri string) error {
				if tt.noCtx {
					ctx = context.Background()
				}
				var errs []error
				for range tt.answers {
					errs = append(errs, c.SetWebHook(ctx, uri))
				}

				return tt.give(errs)
			}})
			sayUnknown(t, err, tt.unknown)
			assert.Len(t, r.Targets(), 1)
		})
	}

	// The client's word goes before the status: the first attempt may have
	// taken effect, though the relay was not told of it.
	t.Run("500, 400 without the ctx", func(t *testing.T) {
		c := personal.New("token", monobank.WithBaseURL(answering(t, []int{500, 400})),
			monobank.WithUnsafeRetries(true), monobank.WithRetry(2, time.Millisecond, time.Millisecond))
		defer c.Close()
		r := newAPIRelay(t, APIOptions{StateFile: filepath.Join(t.TempDir(), "relay.json")})
		fakeTargets(t, r)
		err := r.AdoptExisting(t.Context(), &customBank{adoptionBank{url: adoptedURL}, func(_ context.Context, uri string) error {
			return c.SetWebHook(context.Background(), uri)
		}})
		sayUnknown(t, err, true)
		assert.Len(t, r.Targets(), 1)
	})
}

// failingInfo cannot read the bank's webhook.
type failingInfo struct {
	adoptionBank
	cause error
}

func (b *failingInfo) ClientInfo(context.Context) (*bank.ClientInfo, error) { return nil, b.cause }

// Before the call that sets the webhook nothing can have been done, whatever
// the error of the step says of a call of its own.
func TestAdoptionThatDidNotGetToSetTheWebhook(t *testing.T) {
	c := personal.New("token", monobank.WithBaseURL(answering(t, []int{500})))
	defer c.Close()
	cause := c.SetWebHook(t.Context(), adoptedInto)
	require.True(t, monobank.MayHaveBeenDone(cause))
	r := newAPIRelay(t, APIOptions{})
	sayUnknown(t, r.AdoptExisting(t.Context(), &failingInfo{cause: cause}), false)

	limited := personal.New("token", monobank.WithBaseURL("https://bank.example"),
		monobank.WithRateLimiter(limiterFunc(func(context.Context) error { return errState })))
	defer limited.Close()
	err := r.AdoptExisting(t.Context(), &settingBank{adoptionBank{}, limited})
	assert.ErrorContains(t, err, "nothing was sent")
	sayUnknown(t, err, false)
}

// secretError is a cause that shows an address, a value so that %#v shows it.
type secretError struct{ URL string }

func (e secretError) Error() string { return "post " + e.URL }

// The mark does not open the way to the cause.
func TestAdoptionWithAnUnknownResultHidesItsCause(t *testing.T) {
	cause := secretError{adoptedURL}
	c := personal.New("token", monobank.WithBaseURL("https://bank.example"),
		monobank.WithRoundTripper(roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, &net.OpError{Op: "write", Net: "tcp", Err: cause}
		})))
	defer c.Close()
	r := newAPIRelay(t, APIOptions{})
	fakeTargets(t, r)
	err := r.AdoptExisting(t.Context(), &settingBank{adoptionBank{}, c})
	sayUnknown(t, err, true)
	require.ErrorIs(t, err, cause, "Is still sees it")
	assert.False(t, errors.As(err, new(secretError)))
	assert.False(t, errors.As(err, new(*net.OpError)))
	assert.False(t, errors.As(err, new(*url.Error)))
	assert.False(t, errors.As(err, new(*monobank.APIError)))
}

// No verb and no logger shows more than the text.
func TestAdoptionWithAnUnknownResultShowsItsTextOnly(t *testing.T) {
	r := newAPIRelay(t, APIOptions{})
	err := r.AdoptExisting(t.Context(), &adoptionBank{err: secretError{adoptedURL}})
	const text = "relay: set the bank's webhook: " + unknownText + "the call failed"
	for _, format := range []string{"%v", "%+v", "%s"} {
		assert.Equal(t, text, fmt.Sprintf(format, err))
	}
	for e := err; e != nil; e = errors.Unwrap(e) {
		assert.NotContains(t, fmt.Sprintf("%#v", e), "s3cret")
		assert.NotContains(t, fmt.Sprintf("%#v", struct{ E error }{e}), "s3cret")
	}
	var out bytes.Buffer
	slog.New(slog.NewTextHandler(&out, nil)).Error("x", "err", err)
	slog.New(slog.NewJSONHandler(&out, nil)).Error("x", "err", err)
	assert.NotContains(t, out.String(), "s3cret")
	assert.Contains(t, out.String(), text)
}
