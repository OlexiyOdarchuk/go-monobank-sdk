package monobank

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
)

// The rules are those of installment.New (#600): a scheme, a host and a port
// in 1..65535; no user info, query or fragment.
func TestWithBaseURL_checked(t *testing.T) {
	for uri, ok := range map[string]bool{
		"https://bank.example":             true,
		"https://bank.example/":            true,
		"https://bank.example/mono":        true,
		"https://bank.example:1":           true,
		"https://bank.example:65535/mono/": true,
		"HTTPS://bank.example":             true,
		"http://127.0.0.1:8080":            true,
		"http://[::1]:8080":                true,
		"":                                 false,
		" ":                                false,
		"bank.example":                     false,
		"/mono":                            false,
		"//bank.example":                   false,
		"https:":                           false,
		"https://":                         false,
		"https:/bank.example":              false,
		"https:bank.example":               false,
		"https://:443":                     false,
		"https://bank.example:0":           false,
		"https://bank.example:65536":       false,
		"https://bank.example:99999":       false,
		"https://s3cret@bank.example":      false,
		"https://user:s3cret@bank.example": false,
		"https://@bank.example":            false,
		"https://bank.example?x=s3cret":    false,
		"https://bank.example?":            false,
		"https://bank.example/mono?s3cret": false,
		"https://bank.example#s3cret":      false,
		"https://bank.example#":            false,
		"https://bank.example:s3cret":      false,
		"https://bank.example/%zz-s3cret":  false,
	} {
		t.Run(uri, func(t *testing.T) {
			for name, build := range map[string]func(Option) Client{
				"option": func(o Option) Client { return New(WithBaseURL(uri), o) },
				"setter": func(o Option) Client {
					c := New(o)
					c.SetBaseURL(uri)

					return c
				},
			} {
				sent := 0
				c := build(WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) {
					sent++

					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("{}")), Request: r}, nil
				})))
				req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "/x", http.NoBody)
				require.NoError(t, err)
				err = c.Do(req, nil)
				if ok {
					require.NoError(t, err, name)
					assert.Equal(t, 1, sent, name)

					continue
				}
				require.ErrorIs(t, err, ErrInvalidURL, name)
				assert.NotContains(t, err.Error(), "s3cret", name)
				assert.Zero(t, sent, name)
			}
		})
	}
}

// A request target is a path on the base URL.
func TestDo_targetWithItsOwnHost(t *testing.T) {
	for target, ok := range map[string]bool{
		"/personal/client-info":        true,
		"personal/client-info":         true,
		"/personal//client-info":       true,
		"//other.example/x-s3cret":     false,
		"//s3cret@other.example/x":     false,
		"https://other.example/s3cret": false,
		"mailto:s3cret":                false,
		"//u@/x":                       false,
	} {
		t.Run(target, func(t *testing.T) {
			var host string
			c := New(WithBaseURL("https://bank.example"), WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) {
				host = r.URL.Host

				return &http.Response{StatusCode: 200, Body: http.NoBody, Request: r}, nil
			})))
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, target, http.NoBody)
			require.NoError(t, err)
			err = c.Do(req, nil)
			if ok {
				require.NoError(t, err)
				assert.Equal(t, "bank.example", host)

				return
			}
			require.ErrorIs(t, err, ErrInvalidURL)
			assert.NotContains(t, err.Error(), "s3cret")
			assert.Empty(t, host)
		})
	}
}

func answerOf(status int, header http.Header, body string) Client {
	return New(WithRetry(1, 0, 0), WithBaseURL("https://bank.example"), WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) {
		if header == nil {
			header = http.Header{}
		}

		return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})))
}

func getInto(t *testing.T, c Client, path string, v any) error {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, path, http.NoBody)
	require.NoError(t, err)

	return c.Do(req, v)
}

// RFC 8259: a JSON text is one value with whitespace around it.
func TestDo_answerIsOneValue(t *testing.T) {
	type model struct{ A int }
	for body, want := range map[string]string{
		`{"a":1}`:           "",
		" {\"a\":1}\r\n\t ": "",
		`{"a":1}s3cret`:     "data after the JSON value",
		`{"a":1}{"a":2}`:    "data after the JSON value",
		`{"a":1} null`:      "data after the JSON value",
		`{"a":1}]`:          "data after the JSON value",
		`{"a":1} {"s3cret`:  "data after the JSON value",
		`null`:              "null",
		" null\n":           "null",
	} {
		t.Run(body, func(t *testing.T) {
			var m model
			err := getInto(t, answerOf(200, nil, body), "/x", &m)
			if want == "" {
				require.NoError(t, err)
				assert.Equal(t, 1, m.A)

				return
			}
			require.ErrorContains(t, err, want)
			assert.NotContains(t, err.Error(), "s3cret")
			assert.Equal(t, want == "null", errors.Is(err, ErrEmptyResponse))
		})
	}
	// A connection that breaks after the whole value takes nothing back.
	for _, body := range []string{`{"a":1}`, `{"a":1} `} {
		c := New(WithRetry(1, 0, 0), WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) {
			cut := io.MultiReader(strings.NewReader(body), iotest.ErrReader(io.ErrUnexpectedEOF))

			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(cut), Request: r}, nil
		})))
		var m model
		require.NoError(t, getInto(t, c, "/x", &m))
		assert.Equal(t, 1, m.A)
	}
	// The caller who takes the JSON itself gets the null.
	var raw json.RawMessage
	require.NoError(t, getInto(t, answerOf(200, nil, "null"), "/x", &raw))
	assert.Equal(t, "null", string(raw))
	req, err := http.NewRequestWithContext(t.Context(), http.MethodDelete, "/x", http.NoBody)
	require.NoError(t, err)
	require.NoError(t, new(answerOf(204, nil, "")).Do(req, &model{}, 204), "204 has no body by definition")
}

func TestDo_headersOfARequest(t *testing.T) {
	for name, tc := range map[string]struct {
		method, body, accept    string
		wantAccept, contentType string
	}{
		"GET":            {method: http.MethodGet, wantAccept: "application/json"},
		"POST, no body":  {method: http.MethodPost, wantAccept: "application/json"},
		"POST":           {method: http.MethodPost, body: "{}", wantAccept: "application/json", contentType: "application/json"},
		"its own Accept": {method: http.MethodGet, accept: "application/pdf", wantAccept: "application/pdf"},
	} {
		t.Run(name, func(t *testing.T) {
			var got http.Header
			srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = r.Header }))
			defer srv.Close()
			var body io.Reader = http.NoBody
			if tc.body != "" {
				body = strings.NewReader(tc.body)
			}
			req, err := http.NewRequestWithContext(t.Context(), tc.method, "/x", body)
			require.NoError(t, err)
			if tc.accept != "" {
				req.Header.Set("Accept", tc.accept)
			}
			require.NoError(t, New(WithBaseURL(srv.URL)).Do(req, nil))
			assert.Equal(t, []string{tc.wantAccept}, got["Accept"])
			assert.Equal(t, tc.contentType, got.Get("Content-Type"))
		})
	}
}

// The text is the status, the method, the route without its values, and the
// code and the description of the bank.
func TestAPIError_textAndDescription(t *testing.T) {
	const route = "GET https://bank.example/personal/statement/{account}/{from}: HTTP 400 (expected [200])"
	for _, tc := range []struct{ name, body, code, description, text string }{
		{"description", `{"errorDescription":"d"}`, "", "d", ": d"},
		{"code and description", `{"errorCode":"C1","errorDescription":"d"}`, "C1", "d", ": C1: d"},
		{"code alone", `{"errCode":"C1"}`, "C1", "", ": C1"},
		{"errText", `{"errCode":"C1","errText":"t"}`, "C1", "t", ": C1: t"},
		{"message", `{"message":"m"}`, "", "m", ": m"},
		{"errorDescription first", `{"message":"m","errText":"t","errorDescription":"d"}`, "", "d", ": d"},
		{"errText before message", `{"message":"m","errText":"t"}`, "", "t", ": t"},
		{"empty ones are skipped", `{"errorDescription":"","errText":"","message":"m"}`, "", "m", ": m"},
		{"another type is skipped", `{"errorDescription":{"a":1},"errText":7,"message":"m"}`, "", "m", ": m"},
		{"another type alone", `{"message":["s3cret"]}`, "", "", ": no readable message"},
		{"a code that cannot be shown", `{"errorCode":["s3cret"]}`, "", "", ": the answer has errorCode"},
		{"a page", `<html>s3cret</html>`, "", "", ": no readable message"},
		{"nothing", ``, "", "", ": no readable message"},
		{"escaped code", `{"errorCode":"A\nB","errorDescription":"d"}`, "A\nB", "d", `: A\nB: d`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := getInto(t, answerOf(400, nil, tc.body), "/personal/statement/s3cret/1700000000", nil)
			var e *APIError
			require.ErrorAs(t, err, &e)
			assert.Equal(t, tc.code, e.ErrorCode)
			assert.Equal(t, tc.description, e.ErrorDescription)
			assert.Equal(t, tc.body, string(e.Body))
			assert.Equal(t, route+tc.text, err.Error())
		})
	}
}

func TestAPIError_traceID(t *testing.T) {
	var e *APIError
	require.ErrorAs(t, getInto(t, answerOf(500, http.Header{"Trace-Id": {"trace-1"}}, "{}"), "/x", nil), &e)
	assert.Equal(t, "trace-1", e.TraceID)
	assert.NotContains(t, e.Error(), "trace-1")
	require.ErrorAs(t, getInto(t, answerOf(500, nil, "{}"), "/x", nil), &e)
	assert.Empty(t, e.TraceID)
}

// The table is the rule agreed for both SDKs (#295): a 403 whose type is
// text/html, or whose body is neither blank nor JSON, is a page of the edge.
func TestAPIError_IsEdgeBlock(t *testing.T) {
	const jsonType, html = "application/json", "text/html"
	for _, tc := range []struct {
		status            int
		contentType, body string
		want              bool
	}{
		{403, html, "", true},
		{403, "Text/HTML; charset=UTF-8", "", true},
		{403, " text/html;charset=utf-8", "x", true},
		{403, html, `{"errorDescription":"no"}`, true},
		{403, "text/plain", "Forbidden", true},
		{403, "", "Forbidden", true},
		{403, jsonType, "<html>403</html>", true},
		{403, jsonType, `{"errorDescription":"no"}`, false},
		{403, "", ` {"errText":"no"} `, false},
		{403, "", "null", false},
		{403, "", "", false},
		{403, "text/plain", " \r\n\t", false},
		{403, "text/htmlx", "", false},
		{401, html, "<html>401</html>", false},
		{401, "", "Unauthorized", false},
		{500, html, "<html>500</html>", false},
	} {
		t.Run(fmt.Sprint(tc.status, tc.contentType, tc.body), func(t *testing.T) {
			var e *APIError
			require.ErrorAs(t, getInto(t, answerOf(tc.status, http.Header{"Content-Type": {tc.contentType}}, tc.body), "/x", nil), &e)
			assert.Equal(t, tc.want, e.IsEdgeBlock())
		})
	}
}

// HTTP 400 with VPN_BLOCKED, as the code or as the description.
func TestAPIError_IsVPNBlocked(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		want   bool
	}{
		{400, `{"errorDescription":"VPN_BLOCKED"}`, true},
		{400, `{"errCode":"VPN_BLOCKED","errText":"t"}`, true},
		{400, `{"errText":"VPN_BLOCKED"}`, true},
		{403, `{"errorDescription":"VPN_BLOCKED"}`, false},
		{400, `{"errorDescription":"not VPN_BLOCKED"}`, false},
		{400, `VPN_BLOCKED`, false},
	} {
		var e *APIError
		require.ErrorAs(t, getInto(t, answerOf(tc.status, nil, tc.body), "/x", nil), &e)
		assert.Equal(t, tc.want, e.IsVPNBlocked(), tc.body)
	}
}

// Every way of printing keeps to the masked view; the fields do not change.
func TestAPIError_printed(t *testing.T) {
	const path = "/personal/statement/acc-s3cret/1700000000"
	var e *APIError
	require.ErrorAs(t, getInto(t, answerOf(400, http.Header{"Trace-Id": {"trace-s3cret"}},
		`{"errorCode":"C1","errorDescription":"d","extra":"s3cret"}`), path, nil), &e)
	var log strings.Builder
	slog.New(slog.NewJSONHandler(&log, nil)).Info("m", "ptr", e, "value", *e)
	asJSON, err := json.Marshal(map[string]any{"ptr": e, "value": *e})
	require.NoError(t, err)

	out := map[string]string{"slog": log.String(), "json": string(asJSON)}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
		out["ptr "+verb] = fmt.Sprintf(verb, e)
		out["value "+verb] = fmt.Sprintf(verb, *e)
		out["nested "+verb] = fmt.Sprintf(verb, struct{ E *APIError }{e})
	}
	for name, s := range out {
		assert.NotContains(t, s, "s3cret", name)
		assert.NotContains(t, s, "1700000000", name)
		if !strings.HasPrefix(name, "nested") {
			assert.Contains(t, s, "C1", name)
		}
	}
	assert.Equal(t, e.Error(), fmt.Sprintf("%v", e))
	assert.Contains(t, e.URL, path)
	assert.Contains(t, string(e.Body), "s3cret")

	var back struct{ Ptr map[string]any }
	require.NoError(t, json.Unmarshal(asJSON, &back))
	assert.EqualValues(t, 400, back.Ptr["StatusCode"])
	assert.Equal(t, "https://bank.example/personal/statement/{account}/{from}", back.Ptr["URL"])
}

// A decoding error names the method, the route, the status and the field.
func TestDo_decodingErrorSaysWhere(t *testing.T) {
	const where = "decode response of GET https://bank.example/personal/statement/{account}/{from} (HTTP 200): "
	for body, want := range map[string]string{
		`{"A":"s3cret"}`: where + `field "A" is not a whole number`,
		`null`:           where,
		``:               where,
		`<html>s3cret`:   where,
		`{"A":1`:         where,
		`{"A":1} s3cret`: where,
	} {
		err := getInto(t, answerOf(200, nil, body), "/personal/statement/s3cret/1700000000", &struct{ A int }{})
		require.ErrorContains(t, err, want, body)
		assert.NotContains(t, err.Error(), "s3cret", body)
	}
}

// encoding/json cuts what the bank wrote as the text does.
func TestAPIError_longDescriptionInJSON(t *testing.T) {
	for n, want := range map[int]string{512: strings.Repeat("ї", 512), 513: strings.Repeat("ї", 512) + "…"} {
		e := &APIError{Method: "GET", URL: "https://bank.example/x", StatusCode: 400, ErrorDescription: strings.Repeat("ї", n)}
		b, err := json.Marshal(e)
		require.NoError(t, err)
		var got struct{ ErrorDescription string }
		require.NoError(t, json.Unmarshal(b, &got))
		assert.Equal(t, want, got.ErrorDescription)
		assert.Contains(t, e.Error(), want)
		assert.Contains(t, e.LogValue().String(), want)
	}
}

// A request made without a constructor may have no Header.
func TestDo_tokenOnARequestWithoutHeader(t *testing.T) {
	var got string
	c := New(WithAuth(auth.NewPersonal("token")), WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) {
		got = r.Header.Get("X-Token")

		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: http.NoBody, Request: r}, nil
	})))
	require.NoError(t, c.Do(&http.Request{Method: http.MethodGet, URL: &url.URL{Path: "/x"}}, nil))
	assert.Equal(t, "token", got)
}
