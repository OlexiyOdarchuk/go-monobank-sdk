package jar_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
)

// Bodies as the live API sent them on 2026-12-17 for a jar that does
// not exist. Only the first one is reported as jar.ErrNotFound.
const (
	invalidAliasBody = `{"errCode":"DEFAULT_ERROR","errText":"invalid alias"}`
	errCode7014Body  = `{"errCode":"7014","errText":"Вибачте, виникла непередбачена помилка. Спробуйте повторити операцію пізніше."}`
)

// clientAnswering returns a client whose two endpoints answer status
// with body. It makes one attempt: these tests are about how an answer is
// read, and a 429 or a 5xx would otherwise be asked for again after a real
// pause (retries have their own tests in retry_test.go).
func clientAnswering(t *testing.T, status int, body string) *jar.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	c, err := jar.New(jar.WithAPIBaseURL(srv.URL), jar.WithSendBaseURL(srv.URL), jar.WithRetry(1, 0, 0))
	require.NoError(t, err)

	return c
}

func byLongID(c *jar.Client) error {
	_, err := c.ByLongID(context.Background(), "abc123")
	return err
}

func byShortID(c *jar.Client) error {
	_, err := c.ByShortID(context.Background(), "abc123")
	return err
}

func TestNotFoundAnswers(t *testing.T) {
	for _, tc := range []struct {
		name     string
		call     func(*jar.Client) error
		status   int
		body     string
		notFound bool
	}{
		{"ByLongID invalid alias", byLongID, http.StatusBadRequest, invalidAliasBody, true},
		{"ByLongID other DEFAULT_ERROR", byLongID, http.StatusBadRequest, `{"errCode":"DEFAULT_ERROR","errText":"bad request"}`, false},
		{"ByLongID other 400", byLongID, http.StatusBadRequest, `{"errCode":"OTHER","errText":"invalid alias"}`, false},
		{"ByLongID invalid alias with 500", byLongID, http.StatusInternalServerError, invalidAliasBody, false},
		// Generic "try again later" text: may be a temporary failure.
		{"ByShortID errCode 7014", byShortID, http.StatusOK, errCode7014Body, false},
		{"ByShortID other errCode", byShortID, http.StatusOK, `{"errCode":"7015","errText":"x"}`, false},
		{"ByShortID 7014 with 400", byShortID, http.StatusBadRequest, errCode7014Body, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.call(clientAnswering(t, tc.status, tc.body))
			require.Error(t, err)
			assert.Equal(t, tc.notFound, errors.Is(err, jar.ErrNotFound))

			// The bank's answer stays reachable either way.
			var apiErr *jar.APIError
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, tc.status, apiErr.StatusCode)
			assert.Equal(t, tc.body, string(apiErr.Body))
		})
	}
}

func TestNotFoundErrorText(t *testing.T) {
	err := byLongID(clientAnswering(t, http.StatusBadRequest, invalidAliasBody))
	assert.EqualError(t, err, "jar: not found: jar: 400 DEFAULT_ERROR: invalid alias")
}
