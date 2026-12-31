package installment_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
)

// The text of the error is that of the other packages (see
// internal/banktext, which has the full table), and the fields hold what
// the bank sent.
var escapes = []struct{ name, sent, want string }{
	{"Ukrainian", "Заявку не знайдено — п’ять", "Заявку не знайдено — п’ять"},
	{"line break", "a\nb", `a\nb`},
	{"carriage return", "a\rb", `a\rb`},
	{"tab", "a\tb", `a\tb`},
	{"NUL", "a\x00b", `a\u{0}b`},
	{"escape", "a\x1b[2J", `a\u{1b}[2J`},
	{"DEL", "a\x7fb", `a\u{7f}b`},
	{"next line", "a\u0085b", `a\u{85}b`},
	{"line separator", "a\u2028b", `a\u{2028}b`},
	{"paragraph separator", "a\u2029b", `a\u{2029}b`},
	{"zero-width space", "a\u200bb", `a\u{200b}b`},
	{"bidirectional override", "a\u202eb", `a\u{202e}b`},
	{"interlinear annotation", "a\ufff9b\ufffac\ufffb", `a\u{fff9}b\u{fffa}c\u{fffb}`},
	{"object replacement character", "a\ufffcb", "a\ufffcb"},
	{"backslash", `a\nb`, `a\\nb`},
}

func TestAPIErrorTextEscapesMessage(t *testing.T) {
	for _, tc := range escapes {
		t.Run(tc.name, func(t *testing.T) {
			body, err := json.Marshal(map[string]string{"message": tc.sent})
			require.NoError(t, err)
			e := apiErrorFor(t, http.StatusBadRequest, string(body))
			assert.Equal(t, "installment: 400: "+tc.want+" (trace=tr-9)", e.Error())
			assert.Equal(t, tc.sent, e.Message)
			assert.Equal(t, "tr-9", e.TraceID)
		})
	}
}

// net/http refuses ASCII control characters in a header, except a tab;
// U+0085, U+2028 and U+202E pass.
func TestAPIErrorTextEscapesTraceID(t *testing.T) {
	for _, tc := range escapes {
		t.Run(tc.name, func(t *testing.T) {
			e := &installment.APIError{StatusCode: 500, TraceID: tc.sent}
			assert.Equal(t, "installment: 500 (trace="+tc.want+")", e.Error())
			assert.Equal(t, tc.sent, e.TraceID)
		})
	}
}

// A header may hold bytes that are not UTF-8, and a caller may build an
// APIError; the text is valid UTF-8 all the same.
func TestAPIErrorTextInvalidUTF8(t *testing.T) {
	e := &installment.APIError{StatusCode: 500, Message: "a\xffb", TraceID: "\xd0\n"}
	assert.Equal(t, "installment: 500: a\ufffdb (trace=\ufffd"+`\n)`, e.Error())
}

func TestAPIErrorTextCut(t *testing.T) {
	for _, tc := range []struct{ name, sent, want string }{
		{"511", strings.Repeat("ї", 511), strings.Repeat("ї", 511)},
		{"512", strings.Repeat("ї", 512), strings.Repeat("ї", 512)},
		{"513", strings.Repeat("ї", 513), strings.Repeat("ї", 512) + "…"},
		{"an escape counts as one character", strings.Repeat("ї", 511) + "\n!", strings.Repeat("ї", 511) + `\n…`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, "installment: 400: "+tc.want, (&installment.APIError{StatusCode: 400, Message: tc.sent}).Error())
			assert.Equal(t, "installment: 400 (trace="+tc.want+")", (&installment.APIError{StatusCode: 400, TraceID: tc.sent}).Error())
		})
	}
}

func TestAPIErrorMessageKeepsControlCharacters(t *testing.T) {
	for _, n := range []int{1023, 1024, 1025} {
		msg := "ї\n\t" + strings.Repeat("y", n-4)
		body, err := json.Marshal(map[string]string{"message": msg})
		require.NoError(t, err)
		e := apiErrorFor(t, http.StatusBadRequest, string(body))
		assert.Equal(t, msg, e.Message, n)
		assert.Equal(t, `installment: 400: ї\n\t`+strings.Repeat("y", 509)+"… (trace=tr-9)", e.Error(), n)
	}
	msg := strings.Repeat("🐈", 300)
	e := apiErrorFor(t, http.StatusBadRequest, `{"message":"`+msg+`"}`)
	assert.Equal(t, msg, e.Message)
	assert.Equal(t, "installment: 400: "+msg+" (trace=tr-9)", e.Error())
}
