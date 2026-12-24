package jar_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
)

// The errCode is the bank's; the text is made up.
const tmrBody = `{"errCode":"TMR","errText":"Too many requests"}`

func TestRateLimitedAnswers(t *testing.T) {
	for _, tc := range []struct {
		name    string
		call    func(*jar.Client) error
		status  int
		body    string
		limited bool
	}{
		{"ByLongID TMR", byLongID, http.StatusOK, tmrBody, true},
		{"ByShortID TMR", byShortID, http.StatusOK, tmrBody, true},
		{"ByLongID TMR without text", byLongID, http.StatusOK, `{"errCode":"TMR"}`, true},
		{"ByLongID TMR with jar fields", byLongID, http.StatusOK, `{"errCode":"TMR","jarId":"abc123","amount":1}`, true},
		{"ByShortID TMR with jar fields", byShortID, http.StatusOK, `{"errCode":"TMR","extJarId":"ext","jarAmount":1}`, true},
		{"ByLongID TMR with 429", byLongID, http.StatusTooManyRequests, tmrBody, true},
		{"ByShortID TMR with 429", byShortID, http.StatusTooManyRequests, tmrBody, true},
		// Any 429 is a limit, with no errCode too: a proxy sends none.
		{"ByLongID 429 without errCode", byLongID, http.StatusTooManyRequests, `{"errorDescription":"Too many requests"}`, true},
		{"ByShortID 429 with an empty body", byShortID, http.StatusTooManyRequests, ``, true},
		{"ByLongID 429 with an HTML body", byLongID, http.StatusTooManyRequests, `<html>429</html>`, true},
		// The code decides with any status.
		{"ByLongID TMR with 500", byLongID, http.StatusInternalServerError, tmrBody, true},

		{"ByLongID other errCode", byLongID, http.StatusOK, `{"errCode":"7015","errText":"x"}`, false},
		{"ByShortID errCode 7014", byShortID, http.StatusOK, errCode7014Body, false},
		{"ByLongID TMR in another case", byLongID, http.StatusOK, `{"errCode":"tmr","errText":"x"}`, false},
		{"ByLongID longer code", byLongID, http.StatusOK, `{"errCode":"TMR2","errText":"x"}`, false},
		{"ByLongID invalid alias", byLongID, http.StatusBadRequest, invalidAliasBody, false},
		// Nothing but a 429 or the code marks a limit.
		{"ByLongID errorDescription with 200", byLongID, http.StatusOK, `{"errorDescription":"Too many requests"}`, false},
		{"ByLongID 503", byLongID, http.StatusServiceUnavailable, `{"errorDescription":"Too many requests"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.call(clientAnswering(t, tc.status, tc.body))
			require.Error(t, err)
			assert.Equal(t, tc.limited, errors.Is(err, jar.ErrRateLimited))

			// The bank's answer stays reachable either way.
			var apiErr *jar.APIError
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, tc.status, apiErr.StatusCode)
			assert.Equal(t, tc.body, string(apiErr.Body))
		})
	}
}

// The sentinel adds to the *APIError, it does not replace it.
func TestRateLimitedKeepsAPIError(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusTooManyRequests} {
		err := byLongID(clientAnswering(t, status, tmrBody))
		require.ErrorIs(t, err, jar.ErrRateLimited)
		var apiErr *jar.APIError
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, status, apiErr.StatusCode)
		assert.Equal(t, "TMR", apiErr.ErrCode)
		assert.Equal(t, "Too many requests", apiErr.ErrText)
	}
}

// A 200 answer with errCode TMR is an error, not a jar, even when the
// body has the fields of one.
func TestRateLimitedReturnsNoJar(t *testing.T) {
	const withJarID = `{"errCode":"TMR","jarId":"abc123","title":"Збір","amount":4242,"goal":100000,"currency":980}`
	info, err := clientFor(t, withJarID).ByLongID(context.Background(), "abc123")
	assert.Nil(t, info)
	assert.ErrorIs(t, err, jar.ErrRateLimited)

	const withExtJarID = `{"errCode":"TMR","extJarId":"extABC123","jarAmount":4242,"jarGoal":100000,"name":"Збір"}`
	short, err := clientFor(t, withExtJarID).ByShortID(context.Background(), "shortXY")
	assert.Nil(t, short)
	assert.ErrorIs(t, err, jar.ErrRateLimited)
}

func TestRateLimitedErrorText(t *testing.T) {
	err := byLongID(clientAnswering(t, http.StatusOK, tmrBody))
	assert.EqualError(t, err, "jar: rate limited: jar: 200 TMR: Too many requests")
}

// The text holds the status, the code and the errText the bank sent,
// and nothing from the request (its URL, the jar id, the client id) or
// from the rest of the body.
func TestRateLimitedErrorTextHasOnlyStatusCodeAndText(t *testing.T) {
	const (
		clientID = "Xk3mPq9Zr"
		link     = "https://send.monobank.ua/jar/" + longJarID
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"errCode":"TMR","errText":"Too many requests","jarUrl":"` + link + `"}`))
	}))
	t.Cleanup(srv.Close)
	c, err := jar.New(jar.WithAPIBaseURL(srv.URL), jar.WithSendBaseURL(srv.URL))
	require.NoError(t, err)

	_, err = c.ByLongID(context.Background(), longJarID)
	_, errShort := c.ByShortID(context.Background(), clientID)
	for name, err := range map[string]error{"ByLongID": err, "ByShortID": errShort} {
		require.ErrorIs(t, err, jar.ErrRateLimited, name)
		assert.EqualError(t, err, "jar: rate limited: jar: 200 TMR: Too many requests", name)

		var apiErr *jar.APIError
		require.ErrorAs(t, err, &apiErr, name)
		assert.Contains(t, string(apiErr.Body), link, "the raw answer stays in Body")
	}
}

// The retries go by the HTTP status, so a 200 that reports a limit in its
// body is returned as it is: the sentinel does not make an answer one to
// ask for again.
func TestRateLimitedIsNotRetried(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(tmrBody))
	}))
	t.Cleanup(srv.Close)
	c, err := jar.New(jar.WithAPIBaseURL(srv.URL), jar.WithSendBaseURL(srv.URL))
	require.NoError(t, err)

	require.ErrorIs(t, byLongID(c), jar.ErrRateLimited)
	assert.EqualValues(t, 1, hits.Load())
	require.ErrorIs(t, byShortID(c), jar.ErrRateLimited)
	assert.EqualValues(t, 2, hits.Load())
}
