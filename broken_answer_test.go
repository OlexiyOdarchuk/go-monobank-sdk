package monobank

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/notsent"
)

const mayBeDoneNote = "; the operation may have been done"

// cutAnswer answers with status and body and then drops the connection. With
// length the answer has a Content-Length, one byte more than what comes;
// without it the answer is chunked and has no end.
func cutAnswer(w http.ResponseWriter, status int, body string, length bool) {
	if length {
		w.Header().Set("Content-Length", strconv.Itoa(len(body)+1))
	}
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
	_ = http.NewResponseController(w).Flush()
	panic(http.ErrAbortHandler)
}

// brokenBank cuts the first n answers and then answers whole.
func brokenBank(t *testing.T, n int32, cut string, length bool) (Option, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if calls.Add(1) <= n {
			cutAnswer(w, http.StatusOK, cut, length)
		}
		_, _ = io.WriteString(w, `{"a":2}`)
	}))
	t.Cleanup(srv.Close)

	return WithBaseURL(srv.URL), &calls
}

func (cc callClass) write() bool { return !readOnly(cc.method) && !cc.read }

// An answer that breaks off is repeated for the calls that a failure of the
// network is, and the error of a write says that it may have been done.
func TestBrokenAnswer_perClass(t *testing.T) {
	for _, cc := range callClasses {
		if cc.method == http.MethodHead {
			continue // its answer has no body
		}
		t.Run(cc.name, func(t *testing.T) {
			for _, length := range []bool{true, false} {
				for _, body := range []string{"", `{"a":`} {
					for name, out := range map[string]any{"decoded": &struct{ A int }{}, "bytes": new([]byte)} {
						base, calls := brokenBank(t, 100, body, length)
						c := cc.client(base)
						err := c.Do(cc.request(t, t.Context()), out)
						require.ErrorIs(t, err, io.ErrUnexpectedEOF, name)
						assert.EqualValues(t, cc.afterNetwork, calls.Load(), name)
						assert.Equal(t, cc.write(), strings.Contains(err.Error(), mayBeDoneNote), err.Error())
						assert.LessOrEqual(t, strings.Count(err.Error(), "may have been"), 1)
						assert.False(t, NotSent(err))
					}
				}
			}
			if cc.afterNetwork > 1 {
				base, calls := brokenBank(t, 2, `{"a":1`, true)
				var out struct{ A int }
				c := cc.client(base)
				require.NoError(t, c.Do(cc.request(t, t.Context()), &out))
				assert.Equal(t, 2, out.A)
				assert.EqualValues(t, 3, calls.Load())
			}
		})
	}
}

// A write whose method has no body in its answer succeeds only if the answer
// ended: the part that did not come could have held an error.
func TestBrokenAnswer_writeWithoutABody(t *testing.T) {
	post := callClass{method: http.MethodPost, body: true}
	for _, length := range []bool{true, false} {
		for _, body := range []string{"", `{"a":`} {
			base, calls := brokenBank(t, 1, body, length)
			c := post.client(base)
			err := c.Do(post.request(t, t.Context()), nil)
			require.ErrorIs(t, err, io.ErrUnexpectedEOF)
			assert.True(t, strings.Contains(err.Error(), mayBeDoneNote), err.Error())
			assert.EqualValues(t, 1, calls.Load())
		}
		// Whole JSON came before the break.
		base, _ := brokenBank(t, 1, `{"a":1}`, length)
		c := post.client(base)
		require.NoError(t, c.Do(post.request(t, t.Context()), nil))
	}
	for name, answer := range map[string]http.HandlerFunc{
		"no content":     func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) },
		"length 0":       func(w http.ResponseWriter, _ *http.Request) { w.Header().Set("Content-Length", "0") },
		"chunked, empty": func(w http.ResponseWriter, _ *http.Request) { _ = http.NewResponseController(w).Flush() },
		"text":           func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "OK") },
	} {
		srv := httptest.NewServer(answer)
		c := post.client(WithBaseURL(srv.URL))
		assert.NoError(t, c.Do(post.request(t, t.Context()), nil, http.StatusOK, http.StatusNoContent), name)
		srv.Close()
	}
	// A read that asks for no body does not need it.
	get := callClass{method: http.MethodGet}
	base, calls := brokenBank(t, 1, "", true)
	c := get.client(base)
	require.NoError(t, c.Do(get.request(t, t.Context()), nil))
	assert.EqualValues(t, 1, calls.Load())
}

// The data of a write that arrived whole is returned.
func TestBrokenAnswer_wholeJSONBeforeTheBreak(t *testing.T) {
	post := callClass{method: http.MethodPost, body: true, marked: true}
	for _, length := range []bool{true, false} {
		base, _ := brokenBank(t, 1, ` {"a":1} `, length)
		c := post.client(base)
		var out struct{ A int }
		require.NoError(t, c.Do(post.request(t, t.Context()), &out))
		assert.Equal(t, 1, out.A)

		base, _ = brokenBank(t, 1, ` {"a":1} `, length)
		c = post.client(base)
		var raw []byte
		require.NoError(t, c.Do(post.request(t, t.Context()), &raw))
		assert.JSONEq(t, `{"a":1}`, string(raw))
	}

	// A read is asked for again: bytes may be more than their JSON.
	base, calls := brokenBank(t, 1, `{"a":1}`, true)
	get := callClass{method: http.MethodGet}
	c := get.client(base)
	var raw []byte
	require.NoError(t, c.Do(get.request(t, t.Context()), &raw))
	assert.JSONEq(t, `{"a":2}`, string(raw))
	assert.EqualValues(t, 2, calls.Load())
}

// Only an object, a list and a string have an end of their own: a number may
// have lost digits, and true, false and null are no answer.
func TestBrokenAnswer_whichJSONIsWhole(t *testing.T) {
	post := callClass{method: http.MethodPost, body: true, marked: true}
	for body, whole := range map[string]bool{
		`{}`: true, ` [1] `: true, `"id"`: true, "\n{\"a\":1}": true,
		`1`: false, `12 `: false, `true`: false, `false `: false, `null`: false, ` null `: false, ``: false, ` `: false,
		`{"a":1`: false, `[1`: false, `"i`: false, `{}{`: false, `<html>`: false,
	} {
		for _, length := range []bool{true, false} {
			for name, out := range map[string]any{"none": nil, "bytes": new([]byte), "decoded": new(any), "raw": new(json.RawMessage)} {
				base, _ := brokenBank(t, 1, body, length)
				c := post.client(base)
				err := c.Do(post.request(t, t.Context()), out)
				if whole {
					assert.NoError(t, err, "%q %s", body, name)

					continue
				}
				require.ErrorIs(t, err, io.ErrUnexpectedEOF, "%q %s", body, name)
				assert.True(t, strings.Contains(err.Error(), mayBeDoneNote), err.Error())
			}
		}
	}
}

// After an attempt that may have been carried out a 4xx on a later one does not
// say that nothing was done. The key makes one more call safe.
func TestIdempotencyKey_refusalAfterAnAttempt(t *testing.T) {
	const note = "; the operation may have been done by an earlier attempt: repeat it only with the same Idempotency-Key"
	keyed := callClass{method: http.MethodPost, body: true, key: true}
	for _, tc := range []struct {
		class    callClass
		statuses []int
		noted    bool
	}{
		{keyed, []int{502, 403}, true},
		{keyed, []int{0, 400}, true}, // 0 is an answer that broke off
		{keyed, []int{503, 429, 409}, true},
		{keyed, []int{502, 429, 429}, true},
		{keyed, []int{403}, false},
		{keyed, []int{408}, false},
		{keyed, []int{429, 403}, false},
		{keyed, []int{429, 502, 502}, false}, // says itself that it is open
		{callClass{method: http.MethodGet}, []int{502, 404}, false},
		{callClass{method: http.MethodDelete}, []int{502, 404}, false}, // has no key to repeat it with
	} {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			status := tc.statuses[calls.Add(1)-1]
			if status == 0 {
				cutAnswer(w, http.StatusOK, `{`, true)
			}
			w.WriteHeader(status)
		}))
		c := tc.class.client(WithBaseURL(srv.URL))
		err := c.Do(tc.class.request(t, t.Context()), &struct{}{})
		srv.Close()
		var answer *APIError
		require.ErrorAs(t, err, &answer, "%v", tc.statuses)
		assert.Equal(t, tc.statuses[len(tc.statuses)-1], answer.StatusCode)
		assert.EqualValues(t, len(tc.statuses), calls.Load())
		assert.Equal(t, tc.noted, strings.HasSuffix(err.Error(), note), err.Error())
	}
}

// A success status that was not expected says of a write only that the
// operation may have been done, with the same key if it has one.
func TestDo_unexpectedSuccess(t *testing.T) {
	const sameKey = mayBeDoneNote + ": repeat it only with the same Idempotency-Key"
	for _, tc := range []struct {
		class callClass
		note  string
	}{
		{callClass{method: http.MethodGet}, ""},
		{callClass{method: http.MethodPost, body: true}, mayBeDoneNote},
		{callClass{method: http.MethodDelete}, mayBeDoneNote},
		{callClass{method: http.MethodPost, body: true, key: true}, sameKey},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusAccepted)
		}))
		err := tc.class.client(WithBaseURL(srv.URL)).Do(tc.class.request(t, t.Context()), &struct{}{}, http.StatusOK)
		srv.Close()
		var answer *APIError
		require.ErrorAs(t, err, &answer)
		assert.Equal(t, http.StatusAccepted, answer.StatusCode)
		assert.Equal(t, answer.Error()+tc.note, err.Error())
	}
}

// An answer over the limit is not asked for again: it would be as long.
func TestBrokenAnswer_tooLarge(t *testing.T) {
	for _, cc := range callClasses {
		if cc.method == http.MethodHead {
			continue
		}
		outs := []any{&struct{}{}, new([]byte)}
		if cc.write() {
			outs = append(outs, nil)
		}
		for _, out := range outs {
			calls := 0
			c := cc.client(WithMaxResponseSize(4), WithHTTPDoer(doerFunc(func(*http.Request) (*http.Response, error) {
				calls++

				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"a":1}`))}, nil
			})))
			err := c.Do(cc.request(t, t.Context()), out)
			require.ErrorIs(t, err, ErrResponseTooLarge, cc.name)
			assert.Equal(t, 1, calls, cc.name)
			assert.Equal(t, cc.write(), strings.Contains(err.Error(), mayBeDoneNote), err.Error())
		}
	}
}

// Any other answer to a write that cannot be used says the same.
func TestUnusableAnswer_ofAWrite(t *testing.T) {
	for _, body := range []string{"", "null", "<html>", `{"a":"x"}`, `{"a":1}{`} {
		for _, cc := range []callClass{
			{method: http.MethodGet, afterNetwork: 1}, {method: http.MethodPost, body: true}, {method: http.MethodDelete},
			{method: http.MethodPost, read: true},
		} {
			c := cc.client(WithHTTPDoer(doerFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
			})))
			err := c.Do(cc.request(t, t.Context()), &struct{ A int }{})
			require.Error(t, err)
			assert.Equal(t, cc.write(), strings.Contains(err.Error(), mayBeDoneNote), err.Error())
		}
	}
}

// onlyWriter is a writer that cannot take back what it got.
type onlyWriter struct{ b bytes.Buffer }

func (w *onlyWriter) Write(p []byte) (int, error) { return w.b.Write(p) }

// A writer gets the answer of the last attempt alone. One that cannot forget
// what it got is repeated only while it got nothing.
func TestBrokenAnswer_writer(t *testing.T) {
	get := callClass{method: http.MethodGet}
	buf := bytes.NewBufferString("mine ")
	base, calls := brokenBank(t, 2, `{"a":1`, true)
	c := get.client(base)
	require.NoError(t, c.Do(get.request(t, t.Context()), buf))
	assert.Equal(t, `mine {"a":2}`, buf.String())
	assert.EqualValues(t, 3, calls.Load())

	w := &onlyWriter{}
	base, calls = brokenBank(t, 2, "", true)
	c = get.client(base)
	require.NoError(t, c.Do(get.request(t, t.Context()), w))
	assert.Equal(t, `{"a":2}`, w.b.String())
	assert.EqualValues(t, 3, calls.Load())

	w = &onlyWriter{}
	base, calls = brokenBank(t, 2, `{"a":1`, true)
	c = get.client(base)
	require.ErrorIs(t, c.Do(get.request(t, t.Context()), w), io.ErrUnexpectedEOF)
	assert.Equal(t, `{"a":1`, w.b.String())
	assert.EqualValues(t, 1, calls.Load())

	// What the last attempt brought stays, and the note is the caller's to
	// make: it sees what came.
	post := callClass{method: http.MethodPost, body: true}
	buf.Reset()
	base, _ = brokenBank(t, 1, `{"a":1`, true)
	c = post.client(base)
	err := c.Do(post.request(t, t.Context()), buf)
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	assert.NotContains(t, err.Error(), "may have been")
	assert.Equal(t, `{"a":1`, buf.String())
}

// The caller's context that ended while the answer came ends the call.
func TestBrokenAnswer_contextEnds(t *testing.T) {
	stop := make(chan struct{})
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, `{"a":`)
		_ = http.NewResponseController(w).Flush()
		<-stop
	}))
	defer srv.Close()
	defer close(stop)
	for _, cc := range []callClass{{method: http.MethodGet}, {method: http.MethodPost, body: true}} {
		calls.Store(0)
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		c := cc.client(WithBaseURL(srv.URL))
		err := c.Do(cc.request(t, ctx), &json.RawMessage{})
		cancel()
		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.NotContains(t, err.Error(), "while waiting to retry")
		assert.EqualValues(t, 1, calls.Load())
		assert.Equal(t, cc.write(), strings.Contains(err.Error(), mayBeDoneNote), err.Error())
	}
}

// RFC 9110: 408 is of a server that gave up waiting, so whether it acted is not
// said; another 4xx is a refusal, and so is 429 here.
func TestMayBeDone(t *testing.T) {
	for status, want := range map[int]bool{
		200: true, 202: true, 204: true, 302: true, 400: false, 403: false, 404: false, 408: true, 409: false, 429: false, 500: true, 502: true, 504: true,
	} {
		assert.Equal(t, want, mayBeDone(status), status)
	}
}

// What the tracker says of the attempts before the last one: a refusal, 429
// included, did nothing; a failed connection sent nothing.
func TestTracker_earlierAttempt(t *testing.T) {
	del := callClass{method: http.MethodDelete}
	for name, tc := range map[string]struct {
		first int // a status
		want  bool
	}{"429": {429, false}, "500": {500, true}, "502": {502, true}, "503": {503, true}, "504": {504, true}} {
		var n atomic.Int32
		c := del.client(WithHTTPDoer(doerFunc(func(*http.Request) (*http.Response, error) {
			status := http.StatusNotFound
			if n.Add(1) == 1 {
				status = tc.first
			}

			return &http.Response{StatusCode: status, Header: http.Header{}, Body: http.NoBody}, nil
		})))
		ctx, call := notsent.Track(t.Context())
		require.ErrorIs(t, c.Do(del.request(t, ctx), nil), ErrNotFound, name)
		assert.Equal(t, tc.want, call.EarlierMayBeDone(), name)
		assert.False(t, call.ErrorBodyCut())
	}
}
