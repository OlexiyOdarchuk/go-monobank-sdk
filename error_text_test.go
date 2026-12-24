package monobank

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const errorTextPrefix = "GET https://example.com/x: HTTP 400 (expected [200]): "

func errorWith(description string, body []byte) *APIError {
	return &APIError{
		Method: http.MethodGet, URL: "https://example.com/x", StatusCode: 400,
		ExpectedStatusCodes: []int{200}, ErrorDescription: description, Body: body,
	}
}

func TestAPIError_ErrorEscapes(t *testing.T) {
	for _, tc := range []struct{ name, sent, want string }{
		{"Ukrainian", "Невірний рахунок — п’ять об'єктів", "Невірний рахунок — п’ять об'єктів"},
		{"line break", "a\nb", `a\nb`},
		{"carriage return", "a\rb", `a\rb`},
		{"tab", "a\tb", `a\tb`},
		{"NUL", "a\x00b", `a\u{0}b`},
		{"DEL", "a\x7fb", `a\u{7f}b`},
		{"line separator", "a\u2028b", `a\u{2028}b`},
		{"paragraph separator", "a\u2029b", `a\u{2029}b`},
		{"zero-width space", "a\u200bb", `a\u{200b}b`},
		{"bidirectional override", "a\u202eb", `a\u{202e}b`},
		{"backslash", `a\nb`, `a\\nb`},
		{"not UTF-8", "a\xff\nb", "a\ufffd" + `\nb`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, errorTextPrefix+tc.want, errorWith(tc.sent, []byte("{}")).Error(), "description")
			assert.Equal(t, errorTextPrefix+tc.want, errorWith("", []byte(tc.sent)).Error(), "body")
		})
	}
}

// A JSON body is shown with its own escapes, so their backslashes double.
func TestAPIError_ErrorOfAJSONBody(t *testing.T) {
	assert.Equal(t, errorTextPrefix+`{"errCode":"A","errText":"a\\nb"}`,
		errorWith("", []byte(`{"errCode":"A","errText":"a\nb"}`)).Error())
	assert.Equal(t, errorTextPrefix+`{\n\t"errCode": "A"\n}`,
		errorWith("", []byte("{\n\t\"errCode\": \"A\"\n}")).Error())
}

func TestAPIError_ErrorCutsTheBody(t *testing.T) {
	a := func(n int) string { return strings.Repeat("a", n) }
	for _, tc := range []struct{ name, body, want string }{
		{"255", a(255), a(255)},
		{"256", a(256), a(256)},
		{"257", a(257), a(256) + "…"},
		{"rune ends at the cut", a(254) + "їb", a(254) + "ї…"},
		{"two bytes across the cut", a(255) + "їb", a(255) + "…"},
		{"three bytes, one kept", a(255) + "€b", a(255) + "…"},
		{"three bytes, two kept", a(254) + "€b", a(254) + "…"},
		{"four bytes, one kept", a(255) + "🐈b", a(255) + "…"},
		{"four bytes, three kept", a(253) + "🐈b", a(253) + "…"},
		{"four bytes, all kept", a(252) + "🐈b", a(252) + "🐈…"},
		{"rune is the end of the body", a(255) + "ї", a(255) + "…"},
		{"escape is the last one kept", a(255) + "\nb", a(255) + `\n…`},
		{"long escape across the cut", a(255) + "\u202eb", a(255) + "…"},
		{"long escape before the cut", a(253) + "\u202eb", a(253) + `\u{202e}…`},
		{"only escapes", strings.Repeat("\x00", 300), strings.Repeat(`\u{0}`, 256) + "…"},
		{"not UTF-8 at the cut", a(255) + "\xff\xffb", a(255) + "\ufffd…"},
		{"continuation bytes only", strings.Repeat("\x80", 300), strings.Repeat("\ufffd", 256) + "…"},
		{"unfinished rune before the cut", a(254) + "\xd1ab", a(254) + "\ufffda…"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, errorTextPrefix+tc.want, errorWith("", []byte(tc.body)).Error())
		})
	}
}

// The limit is that of monobank-rs. It is for the text only: the field
// keeps the whole description.
func TestAPIError_ErrorCutsTheDescription(t *testing.T) {
	e := errorWith(strings.Repeat("ї", 512), nil)
	assert.Equal(t, errorTextPrefix+strings.Repeat("ї", 512), e.Error())
	e = errorWith(strings.Repeat("ї", 511)+"\n!", nil)
	assert.Equal(t, errorTextPrefix+strings.Repeat("ї", 511)+`\n…`, e.Error())
	assert.Equal(t, strings.Repeat("ї", 511)+"\n!", e.ErrorDescription)
}

// Only the text changes: the fields, the sentinels and errors.As see the
// answer as it was sent.
func TestAPIError_escapingThroughClient(t *testing.T) {
	sent := "перший\nдругий\u202e \\ третій"
	body, err := json.Marshal(map[string]string{"errorDescription": sent, "errorCode": "A\nB"})
	require.NoError(t, err)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "/x", http.NoBody)
	err = fmt.Errorf("lookup: %w", New(WithBaseURL(srv.URL), WithHTTPClient(srv.Client())).Do(req, nil))

	require.ErrorIs(t, err, ErrNotFound)
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, sent, apiErr.ErrorDescription)
	assert.Equal(t, "A\nB", apiErr.ErrorCode)
	assert.Equal(t, body, apiErr.Body)
	assert.True(t, strings.HasSuffix(err.Error(), `: перший\nдругий\u{202e} \\ третій`), err.Error())
}

// fmt and slog print an error through Error, so they show the same text.
func TestAPIError_escapedInFmtAndSlog(t *testing.T) {
	e := errorWith("a\nb\u202e", nil)
	const want = errorTextPrefix + `a\nb\u{202e}`
	for _, verb := range []string{"%v", "%+v", "%s"} {
		assert.Equal(t, want, fmt.Sprintf(verb, e), verb)
	}

	var out strings.Builder
	slog.New(slog.NewJSONHandler(&out, nil)).LogAttrs(context.Background(), slog.LevelInfo, "m", slog.Any("err", e))
	var record struct{ Err string }
	require.NoError(t, json.Unmarshal([]byte(out.String()), &record))
	assert.Equal(t, want, record.Err)
}
