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
		// The code decides, not the status.
		{"ByLongID TMR with 429", byLongID, http.StatusTooManyRequests, tmrBody, true},
		{"ByShortID TMR with 429", byShortID, http.StatusTooManyRequests, tmrBody, true},

		{"ByLongID other errCode", byLongID, http.StatusOK, `{"errCode":"7015","errText":"x"}`, false},
		{"ByShortID errCode 7014", byShortID, http.StatusOK, errCode7014Body, false},
		{"ByLongID TMR in another case", byLongID, http.StatusOK, `{"errCode":"tmr","errText":"x"}`, false},
		{"ByLongID longer code", byLongID, http.StatusOK, `{"errCode":"TMR2","errText":"x"}`, false},
		{"ByLongID invalid alias", byLongID, http.StatusBadRequest, invalidAliasBody, false},
		// Only errCode marks the answer: nothing else is known to.
		{"ByLongID 429 without errCode", byLongID, http.StatusTooManyRequests, `{"errorDescription":"Too many requests"}`, false},
		{"ByShortID 429 with an empty body", byShortID, http.StatusTooManyRequests, ``, false},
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
			if tc.limited {
				assert.Equal(t, "TMR", apiErr.ErrCode)
			}
		})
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

// The error text has the status, the code and the bank's text, not the
// request URL, the jar id or what else the body holds: error text ends
// up in logs.
func TestRateLimitedErrorTextOmitsJarLink(t *testing.T) {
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
		text := err.Error()
		assert.NotContains(t, text, longJarID, name)
		assert.NotContains(t, text, clientID, name)
		assert.NotContains(t, text, link, name)
		assert.NotContains(t, text, srv.URL, name)
		assert.NotContains(t, text, "/jar/", name)

		var apiErr *jar.APIError
		require.ErrorAs(t, err, &apiErr, name)
		assert.Contains(t, string(apiErr.Body), link, "the raw answer stays in Body")
	}
}

// The jar client has no retries, and the sentinel adds none.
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
