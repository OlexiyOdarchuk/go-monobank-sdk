package jar_test

import (
	"context"
	"encoding/json"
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

// A number in errCode is a code like a string, kept as the text it was
// written with, as in acquiring and the shared client: a 200 that carries
// one is a failure with that code, not a jar. When the key is repeated, in
// any letter case, the last one decides, as encoding/json does for a string.
func TestErrCodeNumber(t *testing.T) {
	for _, tc := range []struct {
		name, body, code, want string
		limited                bool
	}{
		{"integer", `{"errCode":1,%q:"x"}`, "1", "jar: 200 1", false},
		{"negative integer", `{"errCode":-7,%q:"x"}`, "-7", "jar: 200 -7", false},
		{"zero", `{"errCode":0,%q:"x"}`, "0", "jar: 200 0", false},
		{"integer starting with 9", `{"errCode":9001,%q:"x"}`, "9001", "jar: 200 9001", false},
		{"fraction", `{"errCode":404.5,%q:"x"}`, "404.5", "jar: 200 404.5", false},
		{"zero fraction", `{"errCode":5.0,%q:"x"}`, "5.0", "jar: 200 5.0", false},
		{"beyond uint64", `{"errCode":18446744073709551617,%q:"x"}`, "18446744073709551617", "jar: 200 18446744073709551617", false},
		{"exponent", `{"errCode":1e3,%q:"x"}`, "1e3", "jar: 200 1e3", false},
		{"key in another case", `{"ErrCode":7014,%q:"x"}`, "7014", "jar: 200 7014", false},
		{"string in lower case", `{"errCode":"try_later",%q:"x"}`, "try_later", "jar: 200 try_later", false},
		{"with errText", `{"errCode":404,"errText":"not found",%q:"x"}`, "404", "jar: 200 404: not found", false},
		{"repeated key, number last", `{"errCode":"TMR","errCode":1,%q:"x"}`, "1", "jar: 200 1", false},
		{"repeated key in another case, number last", `{"errCode":"TMR","ERRCODE":1,%q:"x"}`, "1", "jar: 200 1", false},
		{"repeated key, string last", `{"errCode":1,"errCode":"TMR",%q:"x"}`, "TMR", "jar: rate limited: jar: 200 TMR", true},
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
				assert.Equal(t, tc.code, apiErr.ErrCode)
				assert.Equal(t, body, string(apiErr.Body))
				assert.Equal(t, tc.limited, errors.Is(err, jar.ErrRateLimited))
			})
		})
	}
}

// A 200 whose errCode is present as a boolean, an object or an array
// holds no code: it is a failure of an unknown code, not a jar. As for a
// code, the last occurrence of a repeated key decides.
func TestErrCodeOfNoCodeType(t *testing.T) {
	const unreadable = "jar: errCode is neither a string nor a number: jar: 200"
	for _, tc := range []struct{ name, body string }{
		{"boolean", `{"errCode":true,%q:"x"}`},
		{"object", `{"errCode":{"code":"TMR"},%q:"x"}`},
		{"array", `{"errCode":["TMR"],%q:"x"}`},
		{"key in another case", `{"ErrCode":true,%q:"x"}`},
		{"repeated key, boolean last", `{"errCode":"TMR","errCode":true,%q:"x"}`},
		{"repeated key, array last", `{"errCode":1,"ERRCODE":[1],%q:"x"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endpoints(t, func(t *testing.T, idField string, call func(*jar.Client) (bool, error)) {
				body := fmt.Sprintf(tc.body, idField)
				found, err := call(clientFor(t, body))
				assert.False(t, found, "a jar is returned with the error")
				require.Error(t, err)
				assert.Equal(t, unreadable, err.Error())
				var apiErr *jar.APIError
				require.ErrorAs(t, err, &apiErr)
				assert.Equal(t, http.StatusOK, apiErr.StatusCode)
				assert.Empty(t, apiErr.ErrCode)
				assert.Equal(t, body, string(apiErr.Body))
				// ErrNotFound needs a 400, so it is checked with the 400 below.
				assert.NotErrorIs(t, err, jar.ErrRateLimited)
			})
		})
	}
	// A boolean that an earlier key held does not count once a string
	// follows it.
	endpoints(t, func(t *testing.T, idField string, call func(*jar.Client) (bool, error)) {
		_, err := call(clientFor(t, fmt.Sprintf(`{"errCode":true,"errCode":"TMR",%q:"x"}`, idField)))
		require.ErrorIs(t, err, jar.ErrRateLimited)
	})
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

		// The null beside a code does not hide it.
		found, err = call(clientFor(t, fmt.Sprintf(`{"errCode":"TMR","errCode":null,%q:"x","amount":1,"currency":980}`, idField)))
		require.EqualError(t, err, "jar: rate limited: jar: 200 TMR")
		assert.False(t, found)

		_, err = call(clientFor(t, fmt.Sprintf(`{"errCode":"","errCode":null,%q:"x","amount":1,"currency":980}`, idField)))
		require.EqualError(t, err, `jar: decode response: field "errCode" is repeated: jar: 200`)

		_, err = call(clientFor(t, fmt.Sprintf(`{"errCode":null,"errCode":7014,%q:"x"}`, idField)))
		require.EqualError(t, err, "jar: 200 7014")
	})
}

// A numeric code is shown as any other: the text in fmt, a string in JSON.
func TestErrCodeNumberViews(t *testing.T) {
	var e *jar.APIError
	require.ErrorAs(t, answerWith(t, http.StatusOK, `{"errCode":7014,"errText":"x"}`), &e)
	assert.Equal(t, "jar: 200 7014: x", fmt.Sprintf("%+v", e))
	out, err := json.Marshal(e)
	require.NoError(t, err)
	assert.JSONEq(t, `{"StatusCode":200,"errCode":"7014","errText":"x","errorDescription":""}`, string(out))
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

// With an error status, errCode is read the same way: a number is a
// code, a repeated key gives the last one, and a type that holds no code
// gives none. A 429 is a limit by its status, whatever the body says.
func TestErrCodeTypesWithErrorStatus(t *testing.T) {
	const (
		invalidAlias = `{"errCode":"DEFAULT_ERROR","errCode":1,"errText":"invalid alias"}`
		repeatedTMR  = `{"errCode":"TMR","errCode":1,"errText":"x"}`
	)
	for _, tc := range []struct {
		name         string
		status       int
		body         string
		wantCode     string
		wantText     string
		wantLimited  bool
		wantNotFound bool
	}{
		{"number with 400", http.StatusBadRequest, `{"errCode":400,"errText":"x"}`, "400", "x", false, false},
		{"boolean with 500", http.StatusInternalServerError, `{"errCode":true,"errText":"x"}`, "", "x", false, false},
		{"repeated TMR with 400", http.StatusBadRequest, repeatedTMR, "1", "x", false, false},
		{"repeated TMR with 500", http.StatusInternalServerError, repeatedTMR, "1", "x", false, false},
		{"repeated TMR with 429", http.StatusTooManyRequests, repeatedTMR, "1", "x", true, false},
		{"number then TMR with 400", http.StatusBadRequest, `{"errCode":1,"errCode":"TMR","errText":"x"}`, "TMR", "x", true, false},
		{"repeated invalid alias with 400", http.StatusBadRequest, invalidAlias, "1", "invalid alias", false, false},
		// The same answer with a string code, so that the case above
		// can fail: it is the one that is a missing jar.
		{"invalid alias with 400", http.StatusBadRequest, invalidAliasBody, "DEFAULT_ERROR", "invalid alias", false, true},
	} {
		for name, call := range map[string]func(*jar.Client) error{"ByLongID": byLongID, "ByShortID": byShortID} {
			t.Run(tc.name+"/"+name, func(t *testing.T) {
				err := call(clientAnswering(t, tc.status, tc.body))
				var apiErr *jar.APIError
				require.ErrorAs(t, err, &apiErr)
				assert.Equal(t, tc.status, apiErr.StatusCode)
				assert.Equal(t, tc.wantText, apiErr.ErrText)
				assert.Equal(t, tc.wantCode, apiErr.ErrCode)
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
			assert.NotContains(t, err.Error(), "errCode is neither")
			_, err = c.ByShortID(context.Background(), "abc123")
			require.Error(t, err)
			assert.NotContains(t, err.Error(), "errCode is neither")
		})
	}
}
