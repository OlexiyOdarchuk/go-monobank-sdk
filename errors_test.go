package monobank

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseErrorBody(t *testing.T) {
	tests := []struct {
		name string
		body string
		want string
	}{
		{"valid", `{"errorDescription":"Unknown 'X-Token'"}`, "Unknown 'X-Token'"},
		{"with extra fields", `{"errorDescription":"oops","traceId":"abc"}`, "oops"},
		{"missing field", `{"foo":"bar"}`, ""},
		{"not json", `<html>error</html>`, ""},
		{"empty", ``, ""},
		{"empty errorDescription", `{"errorDescription":""}`, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, parseErrorBody([]byte(tc.body)).ErrorDescription)
		})
	}
}

// corp-api documents an errorCode next to errorDescription.
func TestParseErrorBody_errorCode(t *testing.T) {
	got := parseErrorBody([]byte(`{"errorCode":"INVALID_IBAN","errorDescription":"bad iban"}`))
	assert.Equal(t, "INVALID_IBAN", got.ErrorCode)
	assert.Equal(t, "bad iban", got.ErrorDescription)
	assert.Empty(t, parseErrorBody([]byte(`{"errorDescription":"x"}`)).ErrorCode)
}

// The description is the text the caller reads, so a code of a type the
// SDK does not expect must not cost the caller the description.
func TestParseErrorBody_errorCodeTypes(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		wantDesc string
		wantCode string
	}{
		{"string", `{"errorDescription":"bad","errorCode":"INVALID_IBAN"}`, "bad", "INVALID_IBAN"},
		{"string of digits", `{"errorDescription":"bad","errorCode":"1001"}`, "bad", "1001"},
		{"empty string", `{"errorDescription":"bad","errorCode":""}`, "bad", ""},
		{"integer", `{"errorDescription":"bad","errorCode":1001}`, "bad", "1001"},
		{"negative integer", `{"errorDescription":"bad","errorCode":-5}`, "bad", "-5"},
		{"zero", `{"errorDescription":"bad","errorCode":0}`, "bad", "0"},
		{"float", `{"errorDescription":"bad","errorCode":1001.5}`, "bad", "1001.5"},
		{"float with a zero fraction", `{"errorDescription":"bad","errorCode":1001.0}`, "bad", "1001.0"},
		{"exponent", `{"errorDescription":"bad","errorCode":1e3}`, "bad", "1e3"},
		{"number after the description", `{"errorCode":1001,"errorDescription":"bad"}`, "bad", "1001"},
		{"number among other fields", `{"traceId":"abc","errorCode":42,"errorDescription":"bad","x":[1]}`, "bad", "42"},
		{"number with spaces around it", "{\"errorDescription\":\"bad\",\"errorCode\": 1001 }", "bad", "1001"},
		{"null", `{"errorDescription":"bad","errorCode":null}`, "bad", ""},
		{"object", `{"errorDescription":"bad","errorCode":{"id":1}}`, "bad", ""},
		{"empty object", `{"errorDescription":"bad","errorCode":{}}`, "bad", ""},
		{"array", `{"errorDescription":"bad","errorCode":[1,2]}`, "bad", ""},
		{"empty array", `{"errorDescription":"bad","errorCode":[]}`, "bad", ""},
		{"true", `{"errorDescription":"bad","errorCode":true}`, "bad", ""},
		{"false", `{"errorDescription":"bad","errorCode":false}`, "bad", ""},
		{"object before the description", `{"errorCode":{"id":1},"errorDescription":"bad"}`, "bad", ""},
		{"array before the description", `{"errorCode":[1],"errorDescription":"bad"}`, "bad", ""},
		{"code without a description", `{"errorCode":1001}`, "", "1001"},
		{"another type without a description", `{"errorCode":true}`, "", ""},
		{"description of another type keeps the code", `{"errorDescription":42,"errorCode":"X"}`, "", "X"},
		{"description null keeps the code", `{"errorDescription":null,"errorCode":"X"}`, "", "X"},
		{"later value of another type clears the code", `{"errorCode":"A","errorCode":[1],"errorDescription":"bad"}`, "bad", ""},
		{"later string replaces the code", `{"errorCode":[1],"errorCode":"A","errorDescription":"bad"}`, "bad", "A"},
		{"null after a string clears the code", `{"errorCode":"A","errorCode":null,"errorDescription":"bad"}`, "bad", ""},
		{"string after null sets the code", `{"errorCode":null,"errorCode":"A","errorDescription":"bad"}`, "bad", "A"},
		{"field names in another case", `{"ERRORDESCRIPTION":"bad","ERRORCODE":1001}`, "bad", "1001"},
		{"neither field", `{"traceId":"abc"}`, "", ""},
		{"description in a string with a quote and a number-like text", `{"errorDescription":"code 1001 \"x\"","errorCode":7}`, `code 1001 "x"`, "7"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := parseErrorBody([]byte(tc.body))
			assert.Equal(t, tc.wantDesc, got.ErrorDescription, "description")
			assert.Equal(t, tc.wantCode, got.ErrorCode, "code")
		})
	}
}

// A relay and acquiring send the code as errCode, next to errText. It is
// read when errorCode gives no code; errText is not the description, so
// Error() keeps showing the body with both.
func TestParseErrorBody_errCode(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		wantDesc string
		wantCode string
	}{
		{"relay", `{"errCode":"BAD_FILTER","errText":"unknown field"}`, "", "BAD_FILTER"},
		{"next to a description", `{"errCode":"X","errorDescription":"bad"}`, "bad", "X"},
		{"text alone", `{"errText":"bad"}`, "", ""},
		{"integer", `{"errCode":1001,"errText":"bad"}`, "", "1001"},
		{"exponent", `{"errCode":1e3,"errText":"bad"}`, "", "1e3"},
		{"empty string", `{"errCode":"","errorDescription":"bad"}`, "bad", ""},
		{"null", `{"errCode":null,"errorDescription":"bad"}`, "bad", ""},
		{"object", `{"errCode":{"id":1},"errorDescription":"bad"}`, "bad", ""},
		{"array", `{"errCode":[1],"errorDescription":"bad"}`, "bad", ""},
		{"true", `{"errCode":true,"errorDescription":"bad"}`, "bad", ""},
		{"description of another type keeps the code", `{"errorDescription":42,"errCode":"X"}`, "", "X"},
		{"later value of another type clears the code", `{"errCode":"A","errCode":[1]}`, "", ""},
		{"later string replaces the code", `{"errCode":[1],"errCode":"A"}`, "", "A"},
		{"null after a string clears the code", `{"errCode":"A","errCode":null}`, "", ""},

		{"both, errorCode first", `{"errorCode":"A","errCode":"B"}`, "", "A"},
		{"both, errCode first", `{"errCode":"B","errorCode":"A"}`, "", "A"},
		{"both, errorCode a number", `{"errorCode":0,"errCode":"B"}`, "", "0"},
		{"both, errCode of another type", `{"errorCode":"A","errCode":{}}`, "", "A"},
		{"errorCode empty", `{"errorCode":"","errCode":"B"}`, "", "B"},
		{"errorCode null", `{"errorCode":null,"errCode":"B"}`, "", "B"},
		{"errorCode an object", `{"errorCode":{"id":1},"errCode":"B"}`, "", "B"},
		{"errorCode cleared by its last value", `{"errorCode":"A","errCode":"B","errorCode":null}`, "", "B"},
		{"errorCode blank", `{"errorCode":" ","errCode":"B"}`, "", " "},
		{"name in upper case", `{"ERRCODE":"a"}`, "", "a"},
		{"name in lower case", `{"errcode":"a"}`, "", "a"},
		{"both of another type", `{"errorCode":[],"errCode":false,"errorDescription":"bad"}`, "bad", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := parseErrorBody([]byte(tc.body))
			assert.Equal(t, tc.wantDesc, got.ErrorDescription, "description")
			assert.Equal(t, tc.wantCode, got.ErrorCode, "code")
		})
	}
}

// The code is cut to its first 512 characters, as in monobank-rs. The
// limit counts characters, not bytes, and never splits one.
func TestParseErrorBody_codeLength(t *testing.T) {
	quoted := func(s string) string { return `"` + s + `"` }
	tests := []struct {
		name, value, want string
	}{
		{"511", quoted(strings.Repeat("a", 511)), strings.Repeat("a", 511)},
		{"512", quoted(strings.Repeat("a", 512)), strings.Repeat("a", 512)},
		{"513", quoted(strings.Repeat("a", 512) + "b"), strings.Repeat("a", 512)},
		{"512 of two bytes", quoted(strings.Repeat("ї", 512)), strings.Repeat("ї", 512)},
		{"513 of two bytes", quoted(strings.Repeat("ї", 513)), strings.Repeat("ї", 512)},
		{"513 of four bytes", quoted(strings.Repeat("🐈", 513)), strings.Repeat("🐈", 512)},
		{"last one of four bytes", quoted(strings.Repeat("a", 511) + "🐈b"), strings.Repeat("a", 511) + "🐈"},
		{"escapes are one character each", quoted(strings.Repeat(`\u0457`, 513)), strings.Repeat("ї", 512)},
		{"surrogate pairs are one character each", quoted(strings.Repeat(`\ud83d\udc08`, 513)), strings.Repeat("🐈", 512)},
		{"number of 512 digits", strings.Repeat("7", 512), strings.Repeat("7", 512)},
		{"number of 513 digits", strings.Repeat("7", 513), strings.Repeat("7", 512)},
		{"tens of KiB", quoted(strings.Repeat("a", 60<<10)), strings.Repeat("a", 512)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for _, field := range []string{"errorCode", "errCode"} {
				got := parseErrorBody([]byte(`{"` + field + `":` + tc.value + `,"errorDescription":"bad"}`))
				assert.Equal(t, tc.want, got.ErrorCode, field)
				assert.Equal(t, "bad", got.ErrorDescription, field)
			}
		})
	}
	// The limit is for the code alone.
	long := strings.Repeat("a", 513)
	assert.Equal(t, long, parseErrorBody([]byte(`{"errorDescription":"`+long+`"}`)).ErrorDescription)
}

// The godoc of [APIError.Body] promises the first 64 KiB.
func TestAPIError_bodyLimit(t *testing.T) {
	for _, tc := range []struct{ sent, kept int }{{65535, 65535}, {65536, 65536}, {65537, 65536}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(strings.Repeat("a", tc.sent)))
		}))
		c := New(WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "/x", http.NoBody)
		err := c.Do(req, nil)
		srv.Close()
		var apiErr *APIError
		require.ErrorAs(t, err, &apiErr)
		assert.Len(t, apiErr.Body, tc.kept)
	}
}

// The rate limit goes by the status: the specs give the code TMR only
// under 429, and the code at another status changes nothing.
func TestAPIError_codeTMRAtOtherStatus(t *testing.T) {
	for _, field := range []string{"errorCode", "errCode"} {
		for _, status := range []int{
			http.StatusAccepted, http.StatusBadRequest, http.StatusForbidden, http.StatusTooManyRequests,
			http.StatusInternalServerError, http.StatusServiceUnavailable,
		} {
			t.Run(fmt.Sprint(field, " ", status), func(t *testing.T) {
				calls := 0
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					calls++
					w.WriteHeader(status)
					_, _ = w.Write([]byte(`{"` + field + `":"TMR","errText":"Too many requests"}`))
				}))
				defer srv.Close()

				c := New(WithBaseURL(srv.URL), WithHTTPClient(srv.Client()), WithRetry(2, time.Millisecond, time.Millisecond))
				req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "/x", http.NoBody)
				err := c.Do(req, nil)
				var apiErr *APIError
				require.ErrorAs(t, err, &apiErr)
				assert.Equal(t, "TMR", apiErr.ErrorCode)
				assert.Equal(t, status == http.StatusTooManyRequests, errors.Is(err, ErrTooManyRequests))
				wantCalls := 1
				if status == http.StatusTooManyRequests || status >= 500 {
					wantCalls = 2
				}
				assert.Equal(t, wantCalls, calls, "retries go by the status")
			})
		}
	}
}

// Error() does not read ErrorCode. If it ever does, control characters
// of the code have to be escaped there, as monobank-rs does.
func TestAPIError_ErrorLeavesOutTheCode(t *testing.T) {
	with := &APIError{Method: "GET", URL: "https://example.com/x", StatusCode: 400, ErrorDescription: "bad", ErrorCode: "zq\nzq"}
	without := *with
	without.ErrorCode = ""
	assert.Equal(t, without.Error(), with.Error())
	with.ErrorDescription, without.ErrorDescription = "", ""
	assert.Equal(t, without.Error(), with.Error())
}

// The code of a relay's answer is in the field, and the text of the error is
// still the body, with the code and the message.
func TestAPIError_ErrCodeThroughClient(t *testing.T) {
	const body = `{"errCode":"OUT_OF_SCOPE","errText":"not in the scope"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	c := New(WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/x", http.NoBody)
	err := c.Do(req, nil)
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	require.ErrorIs(t, err, ErrForbidden)
	assert.Equal(t, "OUT_OF_SCOPE", apiErr.ErrorCode)
	assert.Empty(t, apiErr.ErrorDescription)
	assert.Equal(t, body, string(apiErr.Body))
	assert.EqualError(t, apiErr, "GET "+srv.URL+"/x: HTTP 403 (expected [200]): "+body)
}

// A body that is not one complete JSON object gives nothing, whichever
// fields it started with.
func TestParseErrorBody_notAnObject(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{"empty", ``},
		{"html", `<html>error</html>`},
		{"truncated after a number", `{"errorDescription":"bad","errorCode":10`},
		{"truncated after a string", `{"errorDescription":"bad","errorCode":"X`},
		{"truncated in the description", `{"errorCode":1001,"errorDescription":"ba`},
		{"truncated before the closing brace", `{"errorDescription":"bad","errorCode":1001`},
		{"truncated after errCode", `{"errCode":"X","errText":"ba`},
		{"array of objects with errCode", `[{"errCode":"X"}]`},
		{"trailing text", `{"errorDescription":"bad","errorCode":1001} tail`},
		{"two objects", `{"errorDescription":"bad"}{"errorCode":1}`},
		{"array of objects", `[{"errorDescription":"bad","errorCode":1001}]`},
		{"string", `"bad"`},
		{"number", `1001`},
		{"null", `null`},
		{"true", `true`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := parseErrorBody([]byte(tc.body))
			assert.Empty(t, got.ErrorDescription, "description")
			assert.Empty(t, got.ErrorCode, "code")
		})
	}
}

// What the caller gets through [Client.Do]: the description is in the
// error text, and the code is in the field, whatever the code's type.
func TestAPIError_NumericErrorCode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"errorDescription":"bad","errorCode":1001}`))
	}))
	defer srv.Close()

	c := New(WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/x", http.NoBody)
	var apiErr *APIError
	require.ErrorAs(t, c.Do(req, nil), &apiErr)
	assert.Equal(t, "bad", apiErr.ErrorDescription)
	assert.Equal(t, "1001", apiErr.ErrorCode)
	assert.Contains(t, apiErr.Error(), ": bad")
	assert.NotContains(t, apiErr.Error(), "errorCode")
	assert.Contains(t, string(apiErr.Body), "1001")
}

func TestAPIError_PopulatesErrorDescription(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"errorDescription":"Unknown 'X-Token'"}`))
	}))
	defer srv.Close()

	c := New(WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/x", http.NoBody)
	err := c.Do(req, nil)

	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, "Unknown 'X-Token'", apiErr.ErrorDescription)
	// Raw body remains accessible.
	assert.Contains(t, string(apiErr.Body), "errorDescription")
}

func TestAPIError_ErrorPrefersDescription(t *testing.T) {
	e := &APIError{
		Method:           http.MethodGet,
		URL:              "https://api.monobank.ua/personal/client-info",
		StatusCode:       http.StatusForbidden,
		ErrorDescription: "Unknown 'X-Token'",
		Body:             []byte(`{"errorDescription":"Unknown 'X-Token'"}`),
	}
	s := e.Error()
	assert.Contains(t, s, "Unknown 'X-Token'")
	// JSON wrapper should NOT appear when description is set — message stays clean.
	assert.NotContains(t, s, `{"errorDescription"`)
}

func TestAPIError_ErrorFallsBackToBodyWhenNoDescription(t *testing.T) {
	e := &APIError{
		Method:     http.MethodGet,
		URL:        "https://api.monobank.ua/x",
		StatusCode: http.StatusBadGateway,
		Body:       []byte(`<html>upstream timeout</html>`),
	}
	assert.Contains(t, e.Error(), "upstream timeout")
}

func TestAPIError_NonJSONBodyLeavesDescriptionEmpty(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`<!doctype html><body>nginx</body>`))
	}))
	defer srv.Close()

	c := New(WithBaseURL(srv.URL), WithHTTPClient(srv.Client()), WithRetry(1, 0, 0))
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/x", http.NoBody)
	var apiErr *APIError
	require.ErrorAs(t, c.Do(req, nil), &apiErr)
	assert.Empty(t, apiErr.ErrorDescription)
	assert.Contains(t, string(apiErr.Body), "nginx")
}
