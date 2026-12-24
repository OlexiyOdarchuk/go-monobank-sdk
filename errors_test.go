package monobank

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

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
