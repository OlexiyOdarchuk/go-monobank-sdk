package personal

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// #404: the body is the one of SetWebHook plus "filter", with the filter as
// the caller wrote it. The SDK does not read the filter, so any JSON value
// that is not empty or null goes out, a wrong one is for a relay to refuse.
func TestSetWebHookWithFilter_body(t *testing.T) {
	const uri = "https://example.com/hook/s3cret"
	for name, filter := range map[string]string{
		"object":             `{"direction":"credit","minAmount":10000}`,
		"zero filter":        `{}`,
		"nested":             `{"mcc":[5411,[5811,5814]],"accounts":["a","b"],"hold":false}`,
		"spaces and newline": " {\n \"direction\" : \"debit\" \n} ",
		"not an object":      `[1,2]`,
		"a string":           `"credit"`,
		"a number":           `0`,
		"false":              `false`,
		"empty string":       `""`,
		"unicode":            `{"accounts":["рахунок"]}`,
		"html characters":    `{"accounts":["a<b>&c"]}`,
	} {
		t.Run(name, func(t *testing.T) {
			var calls int
			c := newTestClient(t, func(_ http.ResponseWriter, r *http.Request) {
				calls++
				assert.Equal(t, http.MethodPost, r.Method)
				assert.Equal(t, "/personal/webhook", r.URL.Path)
				assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
				assert.Equal(t, "test-token", r.Header.Get("X-Token"))
				body, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				// Raw members, so that a wrong name or a changed value
				// cannot cancel out.
				var members map[string]json.RawMessage
				require.NoError(t, json.Unmarshal(body, &members))
				require.Len(t, members, 2, string(body))
				assert.JSONEq(t, `"`+uri+`"`, string(members["webHookUrl"]))
				assert.JSONEq(t, filter, string(members["filter"]))
			})

			require.NoError(t, c.SetWebHookWithFilter(context.Background(), uri, json.RawMessage(filter)))
			assert.Equal(t, 1, calls)
		})
	}
}

// The member is the filter's own bytes: a number that a float64 cannot hold,
// one that overflows it, and a key that repeats are sent as written, so the
// relay, which refuses a repeated key, sees what the caller wrote. JSONEq
// above compares decoded values and would not tell.
func TestSetWebHookWithFilter_filterBytesUnchanged(t *testing.T) {
	for _, filter := range []string{
		`{"minAmount":9223372036854775807}`,
		`{"minAmount":1e400}`,
		`{"hold":true,"hold":false}`,
		`{"minAmount":100,"direction":"credit","accounts":["a","b"]}`,
		`{"mcc":[5411,[5811,5814]]}`,
	} {
		t.Run(filter, func(t *testing.T) {
			var member string
			c := newTestClient(t, func(_ http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				var members map[string]json.RawMessage
				require.NoError(t, json.Unmarshal(body, &members))
				member = string(members["filter"])
			})
			require.NoError(t, c.SetWebHookWithFilter(context.Background(), "https://example.com/hook",
				json.RawMessage(filter)))
			assert.Equal(t, filter, member)
		})
	}
}

// A request without a filter does not grow a "filter" member.
func TestSetWebHook_hasNoFilterMember(t *testing.T) {
	var bodies []string
	c := newTestClient(t, func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
	})
	require.NoError(t, c.SetWebHook(context.Background(), "https://example.com/hook"))
	require.NoError(t, c.DeleteWebHook(context.Background()))
	assert.Equal(t, []string{`{"webHookUrl":"https://example.com/hook"}`, `{"webHookUrl":""}`}, bodies)
}

// Everything SetWebHook checks about the address, SetWebHookWithFilter
// checks the same way: the same sentinel, no request, and no address in the
// text. Every uri below goes through both methods.
func TestSetWebHookWithFilter_addressLikeSetWebHook(t *testing.T) {
	for name, uri := range map[string]string{
		"https":               "https://example.com/s3cret",
		"http on loopback":    "http://127.0.0.1:8080/s3cret",
		"http on localhost":   "http://localhost/s3cret",
		"empty":               "",
		"spaces only":         "   ",
		"http on a public":    "http://example.com/s3cret",
		"http on private":     "http://192.168.1.10/s3cret",
		"no scheme":           "example.com/s3cret",
		"other scheme":        "ftp://example.com/s3cret",
		"no host":             "https:///s3cret",
		"user":                "https://user:s3cret@example.com/hook",
		"fragment":            "https://example.com/hook#s3cret",
		"control character":   "https://example.com/s3cret\n",
		"leading space":       " https://example.com/s3cret",
		"bad escape":          "https://example.com/s3cret%zz",
		"port without a host": "https://:8443/s3cret",
	} {
		t.Run(name, func(t *testing.T) {
			var plain, filtered atomic.Int32
			c := newTestClient(t, func(_ http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				if strings.Contains(string(b), `"filter"`) {
					filtered.Add(1)
				} else {
					plain.Add(1)
				}
			})
			want := c.SetWebHook(context.Background(), uri)
			got := c.SetWebHookWithFilter(context.Background(), uri, json.RawMessage(`{"direction":"credit"}`))

			assert.Equal(t, want == nil, got == nil, "plain: %v, filtered: %v", want, got)
			assert.Equal(t, errors.Is(want, ErrInvalidWebHook), errors.Is(got, ErrInvalidWebHook))
			assert.Equal(t, errors.Is(want, ErrInsecureWebHook), errors.Is(got, ErrInsecureWebHook))
			assert.Equal(t, plain.Load(), filtered.Load(), "both send, or neither does")
			if got != nil {
				assert.NotContains(t, got.Error(), "s3cret")
			}
		})
	}
}

// An empty or null filter is refused: the caller wants SetWebHook, which
// sends none. So is text that is not JSON, which cannot be put in a body.
// The text of the error says which of the three it is, and holds neither
// the address nor the filter.
func TestSetWebHookWithFilter_refusedFilter(t *testing.T) {
	// None of them says that SetWebHook clears a filter: for the same
	// address it keeps the one the relay has.
	const (
		empty   = "the filter is empty (SetWebHook sends no filter)"
		null    = "the filter is null (SetWebHook sends no filter)"
		notJSON = "the filter is not valid JSON"
	)
	for name, tc := range map[string]struct {
		filter json.RawMessage
		text   string
	}{
		"nil":                {nil, empty},
		"empty":              {json.RawMessage{}, empty},
		"empty text":         {json.RawMessage(""), empty},
		"spaces":             {json.RawMessage("   "), empty},
		"tabs and newlines":  {json.RawMessage("\t\r\n "), empty},
		"null":               {json.RawMessage("null"), null},
		"null with spaces":   {json.RawMessage(" \n null\t"), null},
		"not json":           {json.RawMessage("s3cret filter"), notJSON},
		"cut object":         {json.RawMessage(`{"accounts":["s3cret"`), notJSON},
		"two values":         {json.RawMessage(`{} {}`), notJSON},
		"trailing comma":     {json.RawMessage(`{"accounts":["s3cret"],}`), notJSON},
		"single quotes":      {json.RawMessage(`{'accounts':['s3cret']}`), notJSON},
		"truncated null":     {json.RawMessage("nul"), notJSON},
		"null and more text": {json.RawMessage("null s3cret"), notJSON},
		// bytes.TrimSpace would strip these; JSON whitespace is only
		// space, tab, newline and carriage return.
		"no-break space before": {json.RawMessage("\u00a0{\"accounts\":[\"s3cret\"]}"), notJSON},
		"no-break space only":   {json.RawMessage("\u00a0"), notJSON},
		"next line before":      {json.RawMessage("\u0085{}"), notJSON},
		"vertical tab after":    {json.RawMessage("{}\v"), notJSON},
		"form feed before":      {json.RawMessage("\f{}"), notJSON},
		"no-break space null":   {json.RawMessage("\u00a0null"), notJSON},
		"vertical tab only":     {json.RawMessage("\v"), notJSON},
		"form feed null":        {json.RawMessage("null\f"), notJSON},
	} {
		t.Run(name, func(t *testing.T) {
			c := newTestClient(t, func(http.ResponseWriter, *http.Request) {
				t.Error("a refused filter must not be sent")
			})
			err := c.SetWebHookWithFilter(context.Background(), "https://example.com/hook/uri-s3cret", tc.filter)
			require.ErrorIs(t, err, ErrInvalidWebHook)
			assert.NotErrorIs(t, err, ErrInsecureWebHook)
			assert.ErrorContains(t, err, tc.text)
			assert.NotContains(t, err.Error(), "s3cret")
		})
	}
}

// The address is checked first, so a bad address gets the same error as
// without a filter, whatever the filter is.
func TestSetWebHookWithFilter_addressBeforeFilter(t *testing.T) {
	c := newTestClient(t, func(http.ResponseWriter, *http.Request) {
		t.Error("nothing must reach the server")
	})
	err := c.SetWebHookWithFilter(context.Background(), "http://example.com/hook", nil)
	require.ErrorIs(t, err, ErrInsecureWebHook)
	assert.NotContains(t, err.Error(), "filter")

	err = c.SetWebHookWithFilter(context.Background(), "", json.RawMessage("null"))
	require.ErrorIs(t, err, ErrInvalidWebHook)
	assert.Contains(t, err.Error(), "DeleteWebHook", "an empty address is told apart from an empty filter")
}

// A relay refuses a filter it does not accept with the bank's error
// shape ({"errCode", "errText"}). The call returns a *monobank.APIError
// with the status and the code; the body it keeps has both members.
func TestSetWebHookWithFilter_relayRefusals(t *testing.T) {
	for _, tc := range []struct {
		status int
		code   string
		is     error
	}{
		{http.StatusBadRequest, "BAD_FILTER", nil},
		{http.StatusForbidden, "OUT_OF_SCOPE", monobank.ErrForbidden},
	} {
		t.Run(tc.code, func(t *testing.T) {
			c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, `{"errCode":"`+tc.code+`","errText":"the filter is refused"}`)
			})
			err := c.SetWebHookWithFilter(context.Background(), "https://example.com/hook",
				json.RawMessage(`{"direction":"sideways"}`))

			var api *monobank.APIError
			require.ErrorAs(t, err, &api)
			assert.Equal(t, tc.status, api.StatusCode)
			assert.Equal(t, http.MethodPost, api.Method)
			assert.Equal(t, tc.code, api.ErrorCode)
			assert.Empty(t, api.ErrorDescription, "errText is not copied")
			var body struct{ ErrCode, ErrText string }
			require.NoError(t, json.Unmarshal(api.Body, &body))
			assert.Equal(t, tc.code, body.ErrCode)
			assert.Contains(t, err.Error(), tc.code)
			if tc.is != nil {
				assert.ErrorIs(t, err, tc.is)
			}
		})
	}
}

// Retries are those of SetWebHook: a POST with no idempotency key is sent
// once, and again only with WithUnsafeRetries.
func TestSetWebHookWithFilter_retriesLikeSetWebHook(t *testing.T) {
	for _, tc := range []struct {
		name   string
		opts   []monobank.Option
		window int32 // requests of each method
	}{
		{"default", nil, 1},
		{"unsafe retries", []monobank.Option{monobank.WithUnsafeRetries(true)}, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			t.Cleanup(srv.Close)
			opts := append([]monobank.Option{
				monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()),
				monobank.WithRetry(3, time.Millisecond, time.Millisecond),
			}, tc.opts...)
			c := New("test-token", opts...)
			t.Cleanup(func() { _ = c.Close() })

			require.Error(t, c.SetWebHook(context.Background(), "https://example.com/hook"))
			assert.Equal(t, tc.window, calls.Load(), "SetWebHook")

			calls.Store(0)
			require.Error(t, c.SetWebHookWithFilter(context.Background(), "https://example.com/hook",
				json.RawMessage(`{}`)))
			assert.Equal(t, tc.window, calls.Load(), "SetWebHookWithFilter")
		})
	}
}

// The method is part of the interface, so a caller's mock has to have it.
func TestAPIHasSetWebHookWithFilter(t *testing.T) {
	var api API = New("test-token")
	assert.NotNil(t, api.SetWebHookWithFilter)
}
