package acquiring_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
)

func apiErr(status int, body string) *monobank.APIError {
	return &monobank.APIError{StatusCode: status, Body: []byte(body)}
}

func TestAsAPIError_parsesErrCode(t *testing.T) {
	e, ok := acquiring.AsAPIError(apiErr(404, `{"errCode":"NOT_FOUND","errText":"invalid 'invoiceId'"}`))
	require.True(t, ok)
	assert.Equal(t, acquiring.CodeNotFound, e.Code)
	assert.Equal(t, "invalid 'invoiceId'", e.Text)
	assert.Equal(t, 404, e.StatusCode)
}

func TestAsAPIError_nonAPIError(t *testing.T) {
	_, ok := acquiring.AsAPIError(errors.New("boom"))
	assert.False(t, ok)
	_, ok = acquiring.AsAPIError(nil)
	assert.False(t, ok)
	_, ok = acquiring.AsAPIError(context.Canceled)
	assert.False(t, ok)
}

func TestAsAPIError_wrappedChain(t *testing.T) {
	wrapped := errors.Join(errors.New("ctx"), apiErr(429, `{"errCode":"TMR","errText":"too many requests"}`))
	e, ok := acquiring.AsAPIError(wrapped)
	require.True(t, ok)
	assert.Equal(t, acquiring.CodeTooManyRequests, e.Code)
}

func TestPredicates(t *testing.T) {
	assert.True(t, acquiring.IsNotFound(apiErr(404, `{"errCode":"NOT_FOUND"}`)))
	assert.True(t, acquiring.IsTooManyRequests(apiErr(429, `{"errCode":"TMR"}`)))
	assert.True(t, acquiring.IsBadRequest(apiErr(400, `{"errCode":"BAD_REQUEST"}`)))
	assert.True(t, acquiring.IsForbidden(apiErr(403, `{"errCode":"FORBIDDEN"}`)))
	assert.True(t, acquiring.IsInternalError(apiErr(500, `{"errCode":"INTERNAL_ERROR"}`)))

	assert.False(t, acquiring.IsNotFound(apiErr(429, `{"errCode":"TMR"}`)))
	assert.False(t, acquiring.IsNotFound(errors.New("nope")))
}

func TestPredicates_fallBackToStatus(t *testing.T) {
	// Тіло без errCode (наприклад HTML 404 від проксі) — падаємо на статус.
	assert.True(t, acquiring.IsNotFound(apiErr(404, `<html>not found</html>`)))
	assert.True(t, acquiring.IsTooManyRequests(apiErr(http.StatusTooManyRequests, ``)))
}

func TestAPIError_unwrapKeepsSentinels(t *testing.T) {
	e, ok := acquiring.AsAPIError(apiErr(404, `{"errCode":"NOT_FOUND"}`))
	require.True(t, ok)
	// Стандартні sentinel-и monobank досі матчаться крізь Unwrap.
	assert.True(t, errors.Is(e, monobank.ErrNotFound))
}

func TestCode_helper(t *testing.T) {
	assert.Equal(t, acquiring.CodeBadRequest, acquiring.Code(apiErr(400, `{"errCode":"BAD_REQUEST"}`)))
	assert.Equal(t, acquiring.ErrCode(""), acquiring.Code(errors.New("x")))
}

// The text is what the caller reads, so an errCode of a type the SDK
// does not expect must not cost the caller the text, and the other way
// round. The spec types both as strings; the table pins what happens
// when the body does not keep to it.
func TestAsAPIError_fieldTypes(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		wantCode acquiring.ErrCode
		wantText string
	}{
		{"strings", `{"errCode":"NOT_FOUND","errText":"bad"}`, acquiring.CodeNotFound, "bad"},
		{"string of digits", `{"errCode":"1001","errText":"bad"}`, "1001", "bad"},
		{"empty string", `{"errCode":"","errText":"bad"}`, "", "bad"},
		{"string with an escaped digit", `{"errCode":"\u0031001","errText":"bad"}`, "1001", "bad"},
		{"text with an escaped quote", `{"errCode":"X","errText":"a\"b"}`, "X", `a"b`},
		{"integer", `{"errCode":1001,"errText":"bad"}`, "1001", "bad"},
		{"negative integer", `{"errCode":-5,"errText":"bad"}`, "-5", "bad"},
		{"zero", `{"errCode":0,"errText":"bad"}`, "0", "bad"},
		{"integer starting with 9", `{"errCode":9,"errText":"bad"}`, "9", "bad"},
		{"float", `{"errCode":1001.5,"errText":"bad"}`, "1001.5", "bad"},
		{"float with a zero fraction", `{"errCode":1001.0,"errText":"bad"}`, "1001.0", "bad"},
		{"exponent", `{"errCode":1e3,"errText":"bad"}`, "1e3", "bad"},
		{"number after the text", `{"errText":"bad","errCode":1001}`, "1001", "bad"},
		{"number among other fields", `{"x":[1],"errCode":42,"errText":"bad","y":{"z":1}}`, "42", "bad"},
		{"number with spaces around it", "{\"errCode\": 1001 ,\"errText\":\"bad\"}", "1001", "bad"},
		{"null", `{"errText":"bad","errCode":null}`, "", "bad"},
		{"object", `{"errText":"bad","errCode":{"id":1}}`, "", "bad"},
		{"empty object", `{"errText":"bad","errCode":{}}`, "", "bad"},
		{"array", `{"errText":"bad","errCode":[1,2]}`, "", "bad"},
		{"empty array", `{"errText":"bad","errCode":[]}`, "", "bad"},
		{"true", `{"errText":"bad","errCode":true}`, "", "bad"},
		{"false", `{"errText":"bad","errCode":false}`, "", "bad"},
		{"object before the text", `{"errCode":{"id":1},"errText":"bad"}`, "", "bad"},
		{"array before the text", `{"errCode":[1],"errText":"bad"}`, "", "bad"},
		{"number without a text", `{"errCode":1001}`, "1001", ""},
		{"string without a text", `{"errCode":"NOT_FOUND"}`, acquiring.CodeNotFound, ""},
		{"another type without a text", `{"errCode":true}`, "", ""},
		{"text a number keeps the code", `{"errCode":"NOT_FOUND","errText":5}`, acquiring.CodeNotFound, ""},
		{"text a number keeps the digits code", `{"errCode":"1001","errText":5}`, "1001", ""},
		{"text a number keeps a number code", `{"errCode":1001,"errText":5}`, "1001", ""},
		{"text null keeps the code", `{"errCode":"X","errText":null}`, "X", ""},
		{"text an object keeps the code", `{"errCode":"X","errText":{"a":1}}`, "X", ""},
		{"text an array keeps the code", `{"errCode":"X","errText":["a"]}`, "X", ""},
		{"text a boolean keeps the code", `{"errCode":"X","errText":false}`, "X", ""},
		{"text of another type before the code", `{"errText":5,"errCode":"X"}`, "X", ""},
		{"both of another type", `{"errCode":[1],"errText":[2]}`, "", ""},
		{"later value of another type clears the code", `{"errCode":"A","errCode":[1],"errText":"bad"}`, "", "bad"},
		{"later string replaces the code", `{"errCode":[1],"errCode":"A","errText":"bad"}`, "A", "bad"},
		{"null after a string keeps the code", `{"errCode":"A","errCode":null,"errText":"bad"}`, "A", "bad"},
		{"string after null sets the code", `{"errCode":null,"errCode":"A","errText":"bad"}`, "A", "bad"},
		{"field names in another case", `{"ERRCODE":1001,"ERRTEXT":"bad"}`, "1001", "bad"},
		{"neither field", `{"traceId":"abc"}`, "", ""},
		{"text with a quote and a number-like text", `{"errCode":7,"errText":"code 1001 \"x\""}`, "7", `code 1001 "x"`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e, ok := acquiring.AsAPIError(apiErr(400, tc.body))
			require.True(t, ok)
			assert.Equal(t, tc.wantCode, e.Code, "code")
			assert.Equal(t, tc.wantText, e.Text, "text")
			assert.Equal(t, 400, e.StatusCode)
			// The status stays the signal whatever the body held.
			assert.True(t, acquiring.IsBadRequest(apiErr(400, tc.body)))
		})
	}
}

// A body that is not one complete JSON object gives no code and no
// text, but the status and the sentinels still come through.
func TestAsAPIError_notAnObject(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{"empty", ``},
		{"html", `<html>error</html>`},
		{"truncated after a number", `{"errText":"bad","errCode":10`},
		{"truncated after a string", `{"errText":"bad","errCode":"X`},
		{"truncated in the text", `{"errCode":1001,"errText":"ba`},
		{"truncated before the closing brace", `{"errText":"bad","errCode":1001`},
		{"trailing text", `{"errText":"bad","errCode":1001} tail`},
		{"two objects", `{"errText":"bad"}{"errCode":1}`},
		{"array of objects", `[{"errText":"bad","errCode":1001}]`},
		{"string", `"bad"`},
		{"number", `1001`},
		{"null", `null`},
		{"true", `true`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e, ok := acquiring.AsAPIError(apiErr(404, tc.body))
			require.True(t, ok)
			assert.Empty(t, e.Code, "code")
			assert.Empty(t, e.Text, "text")
			assert.Equal(t, 404, e.StatusCode)
			assert.ErrorIs(t, e, monobank.ErrNotFound)
		})
	}
}

// The text the base parser lifted from a personal-style body is still
// the fallback, and a number code beside it is kept.
func TestAsAPIError_textFallsBackToBase(t *testing.T) {
	base := &monobank.APIError{
		StatusCode:       400,
		ErrorDescription: "from the base",
		Body:             []byte(`{"errCode":1001,"errText":5}`),
	}
	e, ok := acquiring.AsAPIError(base)
	require.True(t, ok)
	assert.Equal(t, acquiring.CodeBadRequest1001, e.Code)
	assert.Equal(t, "from the base", e.Text)
}

// A documented code on an unexpected status matches the Is* predicates
// whether the bank wrote it as a string or as a number.
func TestPredicates_numberCodeOnAnotherStatus(t *testing.T) {
	assert.True(t, acquiring.IsNotFound(apiErr(500, `{"errCode":"1004","errText":"x"}`)))
	assert.True(t, acquiring.IsNotFound(apiErr(500, `{"errCode":1004,"errText":"x"}`)))
	assert.True(t, acquiring.IsBadRequest(apiErr(500, `{"errCode":1001}`)))

	assert.False(t, acquiring.IsNotFound(apiErr(500, `{"errCode":1005}`)))
	assert.False(t, acquiring.IsNotFound(apiErr(500, `{"errCode":[1004]}`)))
	assert.False(t, acquiring.IsBadRequest(apiErr(500, `{"errCode":1004}`)))
}

// What the caller gets through a real call: a number code is the
// documented 1001 for the predicates, the code and the error text.
func TestAsAPIError_numberCodeThroughClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"errCode":1001,"errText":"bad"}`))
	}))
	defer srv.Close()

	c := monobank.New(monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()))
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "/x", http.NoBody)
	require.NoError(t, err)
	doErr := c.Do(req, nil)
	require.Error(t, doErr)

	e, ok := acquiring.AsAPIError(doErr)
	require.True(t, ok)
	assert.Equal(t, acquiring.CodeBadRequest1001, e.Code)
	assert.Equal(t, "bad", e.Text)
	assert.Equal(t, acquiring.CodeBadRequest1001, acquiring.Code(doErr))
	assert.True(t, acquiring.IsBadRequest(doErr))
	assert.Equal(t, "acquiring: HTTP 400 1001: bad", e.Error())
}

// The shared client reads errCode into its own ErrorCode. AsAPIError reads the
// body itself, so its result does not depend on that field.
func TestAsAPIError_sharedErrorCode(t *testing.T) {
	const body = `{"errCode":"NOT_FOUND","errText":"invalid 'invoiceId'"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	c := acquiring.New("token", monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()))
	defer c.Close()
	_, err := c.MerchantDetails(context.Background())
	var base *monobank.APIError
	require.ErrorAs(t, err, &base)
	assert.Equal(t, "NOT_FOUND", base.ErrorCode)
	assert.Equal(t, "invalid 'invoiceId'", base.ErrorDescription)
	assert.Contains(t, base.Error(), "NOT_FOUND: invalid 'invoiceId'")
	e, ok := acquiring.AsAPIError(err)
	require.True(t, ok)
	assert.Equal(t, acquiring.CodeNotFound, e.Code)
	assert.Equal(t, "invalid 'invoiceId'", e.Text)
	assert.EqualError(t, e, "acquiring: HTTP 404 NOT_FOUND: invalid 'invoiceId'")

	for _, tc := range []struct{ body, code, text string }{
		{`{"errCode":"NOT_FOUND","errText":"t"}`, "NOT_FOUND", "t"},
		{`{"errText":"t"}`, "", "t"},
		{`{"errorCode":"OTHER"}`, "", ""},
		{`{"errCode":" ","errText":"t"}`, "", "t"},
		{`<html>`, "", ""},
	} {
		for _, shared := range []string{"", "NOT_FOUND", "OTHER"} {
			in := apiErr(http.StatusConflict, tc.body)
			in.ErrorCode = shared
			e, ok := acquiring.AsAPIError(in)
			require.True(t, ok)
			assert.Equal(t, acquiring.ErrCode(tc.code), e.Code, "%s with ErrorCode %q", tc.body, shared)
			assert.Equal(t, tc.text, e.Text)
			assert.Equal(t, tc.code == "NOT_FOUND", acquiring.IsNotFound(in))
		}
	}
}

// A body with errorDescription instead of errText gives it as the text, with
// or without a code.
func TestAsAPIError_descriptionAsText(t *testing.T) {
	for body, code := range map[string]acquiring.ErrCode{
		`{"errCode":"NOT_FOUND","errorDescription":"d"}`: acquiring.CodeNotFound,
		`{"errorDescription":"d"}`:                       "",
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(body))
		}))
		c := acquiring.New("token", monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()))
		_, err := c.MerchantDetails(context.Background())
		_ = c.Close()
		srv.Close()
		e, ok := acquiring.AsAPIError(err)
		require.True(t, ok)
		assert.Equal(t, code, e.Code, body)
		assert.Equal(t, "d", e.Text, body)
	}
}
