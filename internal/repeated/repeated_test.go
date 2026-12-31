package repeated_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/repeated"
)

// answer is one of the bank's: refused is no connection at all, cut is a body
// that breaks off.
type answer struct {
	status       int
	body         string
	refused, cut bool
}

// send gives a DELETE the answers in turn.
func send(t *testing.T, answers ...answer) (repeated.Outcome, error, int32) { //nolint:revive // the outcome comes first
	t.Helper()
	var at atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		a := answers[at.Add(1)-1]
		if a.cut {
			w.Header().Set("Content-Length", "1000")
		}
		w.WriteHeader(a.status)
		_, _ = io.WriteString(w, a.body)
		if a.cut {
			_ = http.NewResponseController(w).Flush()
			panic(http.ErrAbortHandler)
		}
	}))
	defer srv.Close()
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		if answers[at.Load()].refused {
			at.Add(1)

			return nil, &net.OpError{Op: "dial", Err: io.ErrClosedPipe}
		}

		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	c := monobank.New(monobank.WithBaseURL(srv.URL), monobank.WithRetry(len(answers), time.Millisecond, time.Millisecond),
		monobank.WithHTTPClient(&http.Client{Transport: &http.Transport{DialContext: dial, DisableKeepAlives: true}}))
	req, err := http.NewRequestWithContext(t.Context(), http.MethodDelete, "/x", http.NoBody)
	require.NoError(t, err)
	outcome, err := repeated.Send(req, func(r *http.Request) error { return c.Do(r, nil) })

	return outcome, err, at.Load()
}

// Every kind of first attempt with every kind of refusal of the repeat.
func TestSend(t *testing.T) {
	firsts := map[string]struct {
		answers []answer
		counts  bool // it may have been carried out
	}{
		"none":               {nil, false},
		"429":                {[]answer{{status: 429}}, false},
		"no connection":      {[]answer{{refused: true}}, false},
		"429, 429":           {[]answer{{status: 429}, {status: 429}}, false},
		"500":                {[]answer{{status: 500}}, true},
		"502":                {[]answer{{status: 502, body: "<html>"}}, true},
		"503":                {[]answer{{status: 503}}, true},
		"504":                {[]answer{{status: 504}}, true},
		"502, 429":           {[]answer{{status: 502}, {status: 429}}, true},
		"429, 502":           {[]answer{{status: 429}, {status: 502}}, true},
		"502, no connection": {[]answer{{status: 502}, {refused: true}}, true},
	}
	lasts := map[string]struct {
		answer answer
		after  repeated.Outcome // if the first counts
	}{
		"404, empty":           {answer{status: 404}, repeated.Gone},
		"404, spaces":          {answer{status: 404, body: " \n"}, repeated.Gone},
		"404, JSON object":     {answer{status: 404, body: `{"errCode":"NOT_FOUND"}`}, repeated.Gone},
		"404, mark, JSON":      {answer{status: 404, body: "\ufeff{\"errText\":\"no\"}"}, repeated.Gone},
		"404, only a mark":     {answer{status: 404, body: "\ufeff"}, repeated.Gone},
		"404, two marks":       {answer{status: 404, body: "\ufeff\ufeff{}"}, repeated.Unknown},
		"404, mark, page":      {answer{status: 404, body: "\ufeff<html>"}, repeated.Unknown},
		"404, null":            {answer{status: 404, body: "null"}, repeated.Unknown},
		"404, JSON string":     {answer{status: 404, body: `"NOT_FOUND"`}, repeated.Unknown},
		"404, JSON list":       {answer{status: 404, body: `[]`}, repeated.Unknown},
		"404, page":            {answer{status: 404, body: "<html>404</html>"}, repeated.Unknown},
		"404, text":            {answer{status: 404, body: "404 page not found"}, repeated.Unknown},
		"404, broken JSON":     {answer{status: 404, body: `{not json`}, repeated.Unknown},
		"404, cut JSON":        {answer{status: 404, body: `{"errCode":`, cut: true}, repeated.Unknown},
		"404, whole JSON, cut": {answer{status: 404, body: `{}`, cut: true}, repeated.Unknown},
		"404, nothing came":    {answer{status: 404, cut: true}, repeated.Unknown},
		"400":                  {answer{status: 400, body: `{}`}, repeated.Unknown},
		"403":                  {answer{status: 403}, repeated.Unknown},
		"409":                  {answer{status: 409, body: `{}`}, repeated.Unknown},
		"429":                  {answer{status: 429}, repeated.Unknown},
		"500":                  {answer{status: 500}, repeated.Plain},
	}
	for first, f := range firsts {
		for last, l := range lasts {
			t.Run(first+" then "+last, func(t *testing.T) {
				outcome, err, sent := send(t, append(append([]answer{}, f.answers...), l.answer)...)
				var api *monobank.APIError
				require.ErrorAs(t, err, &api)
				assert.Equal(t, l.answer.status, api.StatusCode)
				assert.EqualValues(t, len(f.answers)+1, sent)
				want := repeated.Plain
				if f.counts {
					want = l.after
				}
				assert.Equal(t, want, outcome)
			})
		}
	}
	outcome, err, _ := send(t, answer{status: 502}, answer{status: 200})
	require.NoError(t, err)
	assert.Equal(t, repeated.Plain, outcome)
}
