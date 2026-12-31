package jar_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
)

// answerWith calls ByLongID against a server that gives this one answer.
func answerWith(t *testing.T, status int, body string) error {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	c, err := jar.New(jar.WithAPIBaseURL(srv.URL), jar.WithRetry(1, 0, 0))
	require.NoError(t, err)
	_, err = c.ByLongID(t.Context(), "abc123")
	require.Error(t, err)

	return err
}

// ErrCode is cut like the ErrorCode of the shared client: to 512
// characters, not bytes, never splitting one. The text and the body are
// not cut.
func TestErrCodeLength(t *testing.T) {
	long := strings.Repeat("ї", 600)
	for _, tc := range []struct{ name, code, want string }{
		{"511", strings.Repeat("a", 511), strings.Repeat("a", 511)},
		{"512", strings.Repeat("a", 512), strings.Repeat("a", 512)},
		{"513", strings.Repeat("a", 512) + "b", strings.Repeat("a", 512)},
		{"512 of two bytes", strings.Repeat("ї", 512), strings.Repeat("ї", 512)},
		{"513 of two bytes", strings.Repeat("ї", 513), strings.Repeat("ї", 512)},
		{"last one of four bytes", strings.Repeat("a", 511) + "🐈b", strings.Repeat("a", 511) + "🐈"},
	} {
		for _, status := range []int{http.StatusOK, http.StatusBadRequest} {
			t.Run(fmt.Sprint(tc.name, " ", status), func(t *testing.T) {
				body := `{"errCode":"` + tc.code + `","errText":"` + long + `"}`
				var e *jar.APIError
				require.ErrorAs(t, answerWith(t, status, body), &e)
				assert.Equal(t, tc.want, e.ErrCode)
				assert.Equal(t, long, e.ErrText)
				assert.Equal(t, body, string(e.Body))
			})
		}
	}
}

// Unlike in the shared client, TMR is a rate limit at any status: the
// bank has been seen to send it with a 200.
func TestErrCodeTMRAtAnyStatus(t *testing.T) {
	for _, status := range []int{200, 400, 403, 429, 503} {
		err := answerWith(t, status, `{"errCode":"TMR","errText":"Too many requests"}`)
		assert.ErrorIs(t, err, jar.ErrRateLimited, status)
		err = answerWith(t, status, `{"ERRCODE":"TMR"}`)
		assert.ErrorIs(t, err, jar.ErrRateLimited, status, "the name in another letter case")
		err = answerWith(t, status, `{"errCode":"OTHER"}`)
		assert.Equal(t, status == http.StatusTooManyRequests, errors.Is(err, jar.ErrRateLimited), status)
	}
}

// A number is cut the same way as a string: it is the code as text.
func TestErrCodeNumberLength(t *testing.T) {
	digits := strings.Repeat("7", 600)
	for _, status := range []int{http.StatusOK, http.StatusBadRequest} {
		body := `{"errCode":` + digits + `,"errText":"x"}`
		var e *jar.APIError
		require.ErrorAs(t, answerWith(t, status, body), &e)
		assert.Equal(t, digits[:512], e.ErrCode, status)
		assert.Equal(t, body, string(e.Body), status)
	}
}
