package acquiring_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
)

// Code is cut like the ErrorCode of the shared client: to 512 characters,
// not bytes, never splitting one. The text is not cut.
func TestAsAPIError_codeLength(t *testing.T) {
	long := strings.Repeat("ї", 600)
	for _, tc := range []struct{ name, value, want string }{
		{"511", `"` + strings.Repeat("a", 511) + `"`, strings.Repeat("a", 511)},
		{"512", `"` + strings.Repeat("a", 512) + `"`, strings.Repeat("a", 512)},
		{"513", `"` + strings.Repeat("a", 512) + `b"`, strings.Repeat("a", 512)},
		{"512 of two bytes", `"` + strings.Repeat("ї", 512) + `"`, strings.Repeat("ї", 512)},
		{"513 of two bytes", `"` + strings.Repeat("ї", 513) + `"`, strings.Repeat("ї", 512)},
		{"last one of four bytes", `"` + strings.Repeat("a", 511) + `🐈b"`, strings.Repeat("a", 511) + "🐈"},
		{"number of 513 digits", strings.Repeat("7", 513), strings.Repeat("7", 512)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := apiErr(400, `{"errCode":`+tc.value+`,"errText":"`+long+`"}`)
			e, ok := acquiring.AsAPIError(err)
			require.True(t, ok)
			assert.Equal(t, acquiring.ErrCode(tc.want), e.Code)
			assert.Equal(t, acquiring.ErrCode(tc.want), acquiring.Code(err))
			assert.Equal(t, long, e.Text)
		})
	}
}

// The field name matches in any letter case and a number keeps its
// spelling, as in the shared client.
func TestAsAPIError_codeSpelling(t *testing.T) {
	assert.Equal(t, acquiring.CodeNotFound, acquiring.Code(apiErr(404, `{"ERRCODE":"NOT_FOUND"}`)))
	assert.Equal(t, acquiring.ErrCode("1e3"), acquiring.Code(apiErr(400, `{"errCode":1e3}`)))
	assert.Equal(t, acquiring.CodeBadRequest1001, acquiring.Code(apiErr(400, `{"errCode":1001}`)))
}

// The code TMR is the rate limit signal at any status, and a 429 is one
// whatever its code. Only the exact code counts. The sentinel of the
// shared client goes by the status alone.
func TestIsTooManyRequests(t *testing.T) {
	for _, status := range []int{200, 400, 403, 429, 500, 503} {
		for _, tc := range []struct {
			body string
			tmr  bool
		}{
			{`{"errCode":"TMR","errText":"Too many requests"}`, true},
			{`{"ERRCODE":"TMR"}`, true},
			{`{"errCode":"tmr"}`, false},
			{`{"errCode":"TMR "}`, false},
			{`{"errCode":"BAD_REQUEST","errText":"TMR"}`, false},
			{`{"errCode":429}`, false},
			{`{"errCode":true}`, false},
			{`{"errCode":["TMR"]}`, false},
			{`{"errCode":""}`, false},
			{`TMR`, false},
			{``, false},
		} {
			t.Run(fmt.Sprint(status, " ", tc.body), func(t *testing.T) {
				err := fmt.Errorf("call: %w", apiErr(status, tc.body))
				assert.Equal(t, tc.tmr || status == 429, acquiring.IsTooManyRequests(err))
				assert.Equal(t, status == 429, errors.Is(err, monobank.ErrTooManyRequests))
			})
		}
	}
	assert.False(t, acquiring.IsTooManyRequests(nil))
	assert.False(t, acquiring.IsTooManyRequests(errors.New("TMR")))
}
