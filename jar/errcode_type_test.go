package jar_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
)

// endpoints runs fn for both methods. idField is a field that counts as
// a jar for the method, so a body built with it reaches the errCode
// check as a jar and not as "no jar fields". call reports whether the
// method returned a jar.
func endpoints(t *testing.T, fn func(t *testing.T, idField string, call func(c *jar.Client) (bool, error))) {
	t.Helper()
	t.Run("ByLongID", func(t *testing.T) {
		fn(t, "jarId", func(c *jar.Client) (bool, error) {
			info, err := c.ByLongID(context.Background(), "abc123")
			return info != nil, err
		})
	})
	t.Run("ByShortID", func(t *testing.T) {
		fn(t, "extJarId", func(c *jar.Client) (bool, error) {
			info, err := c.ByShortID(context.Background(), "abc123")
			return info != nil, err
		})
	})
}

// A 200 whose errCode is present but is not a string is a failure of
// an unknown code, not a jar: the probe for errCode used to fail on the
// type and the body went on to decode as a success.
func TestErrCodeNotString(t *testing.T) {
	const (
		notString = "jar: errCode is not a string: jar: 200"
		withText  = notString + ": not found"
	)
	for _, tc := range []struct{ name, body, want string }{
		{"repeated key", `{"errCode":"TMR","errCode":1,%q:"x"}`, notString},
		{"repeated key, string last", `{"errCode":1,"errCode":"TMR",%q:"x"}`, notString},
		{"repeated key in another case", `{"errCode":"TMR","ERRCODE":1,%q:"x"}`, notString},
		{"number", `{"errCode":1,%q:"x"}`, notString},
		{"fraction", `{"errCode":404.5,%q:"x"}`, notString},
		{"boolean", `{"errCode":true,%q:"x"}`, notString},
		{"object", `{"errCode":{"code":"TMR"},%q:"x"}`, notString},
		{"array", `{"errCode":["TMR"],%q:"x"}`, notString},
		{"key in another case", `{"ErrCode":1,%q:"x"}`, notString},
		{"number with errText", `{"errCode":404,"errText":"not found",%q:"x"}`, withText},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endpoints(t, func(t *testing.T, idField string, call func(*jar.Client) (bool, error)) {
				body := fmt.Sprintf(tc.body, idField)
				found, err := call(clientFor(t, body))
				assert.False(t, found, "a jar is returned with the error")
				require.Error(t, err)
				assert.Equal(t, tc.want, err.Error())
				var apiErr *jar.APIError
				require.ErrorAs(t, err, &apiErr)
				assert.Equal(t, http.StatusOK, apiErr.StatusCode)
				// The code is unknown: not the one a repeated key began with.
				assert.Empty(t, apiErr.ErrCode)
				assert.Equal(t, body, string(apiErr.Body))
				// ErrNotFound needs a 400, so it is checked with the 400 below.
				assert.NotErrorIs(t, err, jar.ErrRateLimited)
			})
		})
	}
}

// A null errCode is no code, as an empty one is: the package already
// takes "errCode":"" in a success, and null is the other way to leave a
// field out. Only a body with no jar fields besides it is an error.
func TestErrCodeNullIsNoCode(t *testing.T) {
	endpoints(t, func(t *testing.T, idField string, call func(*jar.Client) (bool, error)) {
		found, err := call(clientFor(t, fmt.Sprintf(`{"errCode":null,%q:"x","amount":1,"currency":980}`, idField)))
		require.NoError(t, err)
		assert.True(t, found)

		found, err = call(clientFor(t, `{"errCode":null}`))
		assert.False(t, found)
		require.Error(t, err)
		assert.Equal(t, "jar: response has no jar fields: jar: 200", err.Error())
	})
}

// A normal body, with no errCode at all, decodes as before, and only
// the top level of the body is looked at.
func TestErrCodeAbsentOrNested(t *testing.T) {
	c := clientFor(t, `{"jarId":"x","title":"Збір","amount":1,"currency":980,"meta":{"errCode":1}}`)
	info, err := c.ByLongID(context.Background(), "abc123")
	require.NoError(t, err)
	assert.Equal(t, &jar.Info{JarID: "x", Title: "Збір", Amount: 1, Currency: 980}, info)

	c = clientFor(t, `{"extJarId":"x","name":"Збір","meta":{"errCode":1}}`)
	sendInfo, err := c.ByShortID(context.Background(), "abc123")
	require.NoError(t, err)
	assert.Equal(t, &jar.SendInfo{Name: "Збір", LongJarID: "x"}, sendInfo)
}

// A non-string errCode is an unknown code with any status: a repeated
// key must not leave the code it began with, or the answer would be
// taken for a limit or a missing jar the bank did not report. A 429 is
// a limit by its status, whatever the body says.
func TestErrCodeNotStringWithErrorStatus(t *testing.T) {
	const (
		invalidAlias = `{"errCode":"DEFAULT_ERROR","errCode":1,"errText":"invalid alias"}`
		repeatedTMR  = `{"errCode":"TMR","errCode":1,"errText":"x"}`
	)
	for _, tc := range []struct {
		name         string
		status       int
		body         string
		wantText     string
		wantLimited  bool
		wantNotFound bool
	}{
		{"repeated TMR with 400", http.StatusBadRequest, repeatedTMR, "x", false, false},
		{"repeated TMR with 500", http.StatusInternalServerError, repeatedTMR, "x", false, false},
		{"repeated TMR with 429", http.StatusTooManyRequests, repeatedTMR, "x", true, false},
		{"repeated invalid alias with 400", http.StatusBadRequest, invalidAlias, "invalid alias", false, false},
		// The same answer with a string code, so that the case above
		// can fail: it is the one that is a missing jar.
		{"invalid alias with 400", http.StatusBadRequest, invalidAliasBody, "invalid alias", false, true},
	} {
		for name, call := range map[string]func(*jar.Client) error{"ByLongID": byLongID, "ByShortID": byShortID} {
			t.Run(tc.name+"/"+name, func(t *testing.T) {
				err := call(clientAnswering(t, tc.status, tc.body))
				var apiErr *jar.APIError
				require.ErrorAs(t, err, &apiErr)
				assert.Equal(t, tc.status, apiErr.StatusCode)
				assert.Equal(t, tc.wantText, apiErr.ErrText)
				if tc.wantNotFound {
					assert.Equal(t, "DEFAULT_ERROR", apiErr.ErrCode)
				} else {
					assert.Empty(t, apiErr.ErrCode)
				}
				assert.Equal(t, tc.wantLimited, errors.Is(err, jar.ErrRateLimited))
				assert.Equal(t, tc.wantNotFound, errors.Is(err, jar.ErrNotFound))
			})
		}
	}
}

// A body that is not an object has no errCode to speak of: it fails to
// decode as a jar, with that error and not with the errCode one.
func TestErrCodeBodyNotObject(t *testing.T) {
	for _, body := range []string{`[1]`, `[{"errCode":1}]`, `"x"`, `{"errCode":1`} {
		t.Run(body, func(t *testing.T) {
			c := clientFor(t, body)
			_, err := c.ByLongID(context.Background(), "abc123")
			require.Error(t, err)
			assert.NotContains(t, err.Error(), "errCode is not a string")
			_, err = c.ByShortID(context.Background(), "abc123")
			require.Error(t, err)
			assert.NotContains(t, err.Error(), "errCode is not a string")
		})
	}
}
