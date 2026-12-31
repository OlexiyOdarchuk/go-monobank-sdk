package acquiring_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
)

// typed is the acquiring error for a 400 with these fields in the body.
func typed(t *testing.T, code, text string) *acquiring.APIError {
	t.Helper()
	body, err := json.Marshal(map[string]string{"errCode": code, "errText": text})
	require.NoError(t, err)
	e, ok := acquiring.AsAPIError(apiErr(400, string(body)))
	require.True(t, ok)

	return e
}

func TestAPIErrorTextEscapes(t *testing.T) {
	for _, tc := range []struct{ name, sent, want string }{
		{"Ukrainian", "Рахунок не знайдено — п’ять", "Рахунок не знайдено — п’ять"},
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
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := typed(t, "BAD_REQUEST", tc.sent)
			assert.Equal(t, "acquiring: HTTP 400 BAD_REQUEST: "+tc.want, e.Error())
			assert.Equal(t, tc.sent, e.Text)

			e = typed(t, tc.sent, "text")
			assert.Equal(t, "acquiring: HTTP 400 "+tc.want+": text", e.Error())
			assert.Equal(t, acquiring.ErrCode(tc.sent), e.Code)

			assert.Equal(t, "acquiring: HTTP 400 "+tc.want, typed(t, tc.sent, "").Error())
		})
	}
}

func TestAPIErrorTextCut(t *testing.T) {
	assert.Equal(t, "acquiring: HTTP 400 A: "+strings.Repeat("ї", 512), typed(t, "A", strings.Repeat("ї", 512)).Error())
	long := strings.Repeat("ї", 511) + "\n!"
	e := typed(t, "A", long)
	assert.Equal(t, "acquiring: HTTP 400 A: "+strings.Repeat("ї", 511)+`\n…`, e.Error())
	assert.Equal(t, long, e.Text, "the field keeps the whole text")
}

// Without a code the text is that of the shared client's error.
func TestAPIErrorTextWithoutCodeEscapes(t *testing.T) {
	base := &monobank.APIError{StatusCode: 502, ErrorDescription: "a\nb"}
	e, ok := acquiring.AsAPIError(base)
	require.True(t, ok)
	assert.Equal(t, base.Error(), e.Error())
	assert.True(t, strings.HasSuffix(e.Error(), `: a\nb`), e.Error())
	assert.ErrorIs(t, typedNotFound(t), monobank.ErrNotFound)
}

func typedNotFound(t *testing.T) error {
	t.Helper()
	e, ok := acquiring.AsAPIError(apiErr(404, "{\"errCode\":\"NOT_FOUND\",\"errText\":\"a\\nb\"}"))
	require.True(t, ok)

	return e
}
