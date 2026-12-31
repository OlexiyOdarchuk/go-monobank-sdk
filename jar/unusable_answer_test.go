package jar_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
)

// lookups calls both endpoints of a server that gives every request the same
// answer, and returns the errors.
func lookups(t *testing.T, status int, body string) map[string]error {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	c, err := jar.New(jar.WithAPIBaseURL(srv.URL), jar.WithSendBaseURL(srv.URL), jar.WithRetry(1, 0, 0))
	require.NoError(t, err)
	info, errLong := c.ByLongID(t.Context(), "abc123")
	sent, errShort := c.ByShortID(t.Context(), "abc123")
	if errLong != nil {
		assert.Nil(t, info)
	}
	if errShort != nil {
		assert.Nil(t, sent)
	}

	return map[string]error{"ByLongID": errLong, "ByShortID": errShort}
}

func TestAnswer200_notJSONHasTheStatus(t *testing.T) {
	for _, body := range []string{"<html>SECRET</html>", "", `{"jarId":"SECRET"`, `["SECRET"]`} {
		errs := lookups(t, http.StatusOK, body)
		for name, err := range errs {
			var answer *jar.APIError
			require.ErrorAs(t, err, &answer, "%s %q", name, body)
			assert.Equal(t, http.StatusOK, answer.StatusCode)
			assert.Equal(t, body, string(answer.Body))
			require.ErrorContains(t, err, "decode response")
			require.ErrorContains(t, err, "200")
			assert.NotContains(t, err.Error(), "SECRET")
		}
	}
}

func TestAnswer200_overTheLimit(t *testing.T) {
	const good = `{"jarId":"a","extJarId":"a","amount":1,"currency":980}`
	fits := good + strings.Repeat(" ", jar.MaxResponseBytes-len(good))
	errs := lookups(t, http.StatusOK, fits)
	for name, err := range errs {
		require.NoError(t, err, name)
	}
	errs = lookups(t, http.StatusOK, fits+" ")
	for name, err := range errs {
		require.ErrorIs(t, err, monobank.ErrResponseTooLarge, name)
		var answer *jar.APIError
		require.ErrorAs(t, err, &answer)
		assert.Equal(t, http.StatusOK, answer.StatusCode)
		assert.Len(t, answer.Body, jar.MaxResponseBytes)
	}
	// The status of a refusal is the answer whatever the size of its body.
	errs = lookups(t, http.StatusForbidden, fits+" ")
	for name, err := range errs {
		require.NotErrorIs(t, err, monobank.ErrResponseTooLarge, name)
		var answer *jar.APIError
		require.ErrorAs(t, err, &answer)
		assert.Len(t, answer.Body, jar.MaxResponseBytes)
	}
}

func TestByShortID_blankID(t *testing.T) {
	for _, body := range []string{
		`{"extJarId":""}`, `{"extJarId":" ","jarAmount":5}`, `{"longJarId":"","jarAmount":5,"jarGoal":6}`,
		`{"extJarId":"","longJarId":null,"jarAmount":5}`, `{"EXTJARID":"","jarAmount":5}`,
	} {
		info, err := clientFor(t, body).ByShortID(t.Context(), "abc123")
		require.Error(t, err, body)
		assert.Nil(t, info)
		assertError200(t, err, body, "jar: response has no extJarId: jar: 200")
	}
	for body, want := range map[string]string{
		`{"extJarId":"","longJarId":"l"}`: "l", `{"extJarId":"e","longJarId":" "}`: "e", `{"extJarId":null,"jarAmount":5}`: "",
	} {
		info, err := clientFor(t, body).ByShortID(t.Context(), "abc123")
		require.NoError(t, err, body)
		assert.Equal(t, want, info.LongJarID)
	}
}

func TestAPIError_sentinelsOfTheRootPackage(t *testing.T) {
	sentinels := map[int]error{
		http.StatusUnauthorized: monobank.ErrUnauthorized, http.StatusForbidden: monobank.ErrForbidden,
		http.StatusNotFound: monobank.ErrNotFound, http.StatusTooManyRequests: monobank.ErrTooManyRequests,
	}
	for status := range sentinels {
		errs := lookups(t, status, `{"errText":"x"}`)
		for name, err := range errs {
			var answer *jar.APIError
			require.ErrorAs(t, err, &answer, name)
			assert.Equal(t, status, answer.StatusCode)
			assert.Equal(t, status == http.StatusNotFound, errors.Is(err, jar.ErrNotFound))
			for other, sentinel := range sentinels {
				assert.Equal(t, status == other, errors.Is(err, sentinel), "%s: %d %v", name, status, sentinel)
			}
		}
	}
}
