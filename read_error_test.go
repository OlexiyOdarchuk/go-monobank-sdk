package monobank

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// failingBody returns the first part of a body, then fails with err.
type failingBody struct {
	r   io.Reader
	err error
}

func (b *failingBody) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if err == io.EOF {
		return n, b.err
	}

	return n, err
}

// An error while reading or decoding the body shows the request URL as
// a transport error does, and the causes stay reachable.
func TestDo_bodyErrorOmitsRequestValues(t *testing.T) {
	answer := func(body io.Reader) Option {
		return WithRoundTripper(roundTripperFunc(func(r *http.Request) (*http.Response, error) {
			if body == nil {
				readErr := &url.Error{Op: "read", URL: r.URL.String(), Err: io.ErrUnexpectedEOF}
				body = &failingBody{r: strings.NewReader(`{"a":`), err: fmt.Errorf("stream for %s: %w", r.URL.Path, readErr)}
			}

			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(body), Request: r}, nil
		}))
	}
	modes := map[string]func() any{
		"bytes":  func() any { return new([]byte) },
		"writer": func() any { return new(bytes.Buffer) },
		"decode": func() any { return new(map[string]any) },
	}
	for name, out := range modes {
		t.Run(name, func(t *testing.T) {
			c := New(WithBaseURL("http://127.0.0.1:1"), WithRetry(1, time.Millisecond, time.Millisecond), answer(nil))
			req, _ := http.NewRequest(http.MethodGet, markPath, http.NoBody)
			err := c.Do(req, out())
			require.Error(t, err)
			walkChain(err, func(e error) {
				assertNoMarks(t, e.Error())
				if ue, ok := e.(*url.Error); ok { //nolint:errorlint // each level is checked
					assertNoMarks(t, ue.URL)
				}
			})
			assert.ErrorIs(t, err, io.ErrUnexpectedEOF)
			var ue *url.Error
			assert.ErrorAs(t, err, &ue)
		})
	}

	t.Run("syntax error", func(t *testing.T) {
		c := New(WithBaseURL("http://127.0.0.1:1"), answer(strings.NewReader(`{x`)))
		req, _ := http.NewRequest(http.MethodGet, markPath, http.NoBody)
		var out map[string]any
		err := c.Do(req, &out)
		var se *json.SyntaxError
		assert.ErrorAs(t, err, &se, "an error without request values is kept as it is")
	})
	t.Run("too large", func(t *testing.T) {
		c := New(WithBaseURL("http://127.0.0.1:1"), WithMaxResponseSize(2), answer(strings.NewReader(`"abcdef"`)))
		req, _ := http.NewRequest(http.MethodGet, markPath, http.NoBody)
		var out []byte
		assert.ErrorIs(t, c.Do(req, &out), ErrResponseTooLarge)
	})
	t.Run("empty", func(t *testing.T) {
		c := New(WithBaseURL("http://127.0.0.1:1"), answer(strings.NewReader("")))
		req, _ := http.NewRequest(http.MethodGet, markPath, http.NoBody)
		var out map[string]any
		assert.ErrorIs(t, c.Do(req, &out), ErrEmptyResponse)
	})
}
