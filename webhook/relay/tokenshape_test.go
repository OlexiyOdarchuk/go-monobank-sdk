package relay

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// tokenChars is written out, apart from the code's own ranges.
const tokenChars = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_.~+/="

// allowedToken is a value of n bytes that uses only tokenChars.
func allowedToken(n int) string { return strings.Repeat(tokenChars, n/len(tokenChars)+1)[:n] }

func TestPossibleToken(t *testing.T) {
	for _, tc := range []struct {
		name, value string
		want        bool
	}{
		{"every allowed character", tokenChars, true},
		{"44 characters", allowedToken(44), true},
		{"128 bytes", allowedToken(128), true},
		{"129 bytes", allowedToken(129), false},
		{"4096 bytes", allowedToken(4096), false},
		{"65 two-byte letters", strings.Repeat("є", 65), false},
		{"a space inside", "a b", false},
		{"a tab inside", "a\tb", false},
		{"a leading space", " token", false},
		{"a trailing space", "token ", false},
		{"punctuation", "a<b", false},
		{"a comma", "a,b", false},
		{"a letter that is not ASCII", "tokеn", false}, // Cyrillic е
	} {
		assert.Equal(t, tc.want, possibleToken(tc.value), tc.name)
	}
	for b := range 0x100 {
		c := string([]byte{byte(b)})
		want := strings.Contains(tokenChars, c)
		for _, v := range []string{c, c + "token", "tok" + c + "en", "token" + c} {
			assert.Equal(t, want, possibleToken(v), "byte %#02x in %q", b, v)
		}
	}
}

func TestPossibleTokensAreCheckedWithTheBank(t *testing.T) {
	values := []string{allowedToken(128)}
	for _, c := range tokenChars {
		values = append(values, string(c))
	}
	for _, v := range values {
		// The bank refuses the value.
		e := newPauseEnv(t)
		rec := e.whoami(v)
		assert.Equal(t, http.StatusForbidden, rec.Code, "%q", v)
		assert.Equal(t, "FORBIDDEN", errCode(t, rec), "%q", v)
		assert.EqualValues(t, 1, e.bank.calls.Load(), "%q", v)
		assert.Len(t, failureTimes(e.r.api, "192.0.2.1"), 1, "%q", v)

		// The bank says it is the account's token.
		e = newPauseEnv(t)
		e.bank.page.Store(&bankPage{http.StatusOK, "application/json", `{"clientId":"` + ownerID + `"}`})
		assert.Equal(t, http.StatusOK, e.whoami(v).Code, "%q", v)
		assert.EqualValues(t, 1, e.bank.calls.Load(), "%q", v)
	}
}

// malformedTokens are values a header can carry that are no token.
func malformedTokens() []string {
	values := []string{
		allowedToken(129), strings.Repeat("a", 4096), "a b", "a\tb", " token", "token ", "a<b", "a,b", "токен",
	}
	for b := range 0x100 {
		// The control characters but the tab are not valid in a header.
		if (b < 0x20 && b != '\t') || b == 0x7f || strings.IndexByte(tokenChars, byte(b)) >= 0 {
			continue
		}
		values = append(values, "tok"+string([]byte{byte(b)})+"en")
	}

	return values
}

// checkState is what the account check holds between requests.
type checkState struct {
	cached, known         int
	lastCall, pausedUntil time.Time
}

func (e *pauseEnv) checkState() checkState {
	c := e.r.api.check
	c.mu.Lock()
	defer c.mu.Unlock()

	return checkState{len(c.cache), c.known.byAge.Len(), c.lastCall, c.pausedUntil}
}

func TestMalformedTokenIsRefusedLocally(t *testing.T) {
	for _, v := range malformedTokens() {
		t.Run(fmt.Sprintf("%.12q", v), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newPauseEnv(t)
				for i := range failureLimit {
					rec := e.whoami(v)
					require.Equal(t, http.StatusForbidden, rec.Code)
					require.Equal(t, "FORBIDDEN", errCode(t, rec))
					require.Len(t, failureTimes(e.r.api, "192.0.2.1"), i+1)
				}
				rec := e.whoami(v)
				assert.Equal(t, http.StatusTooManyRequests, rec.Code)
				assert.Equal(t, "RATE_LIMITED", errCode(t, rec))
				assert.Zero(t, e.bank.calls.Load())
				assert.Equal(t, checkState{}, e.checkState())
				assert.Empty(t, e.errs)

				time.Sleep(failureWindow)
				assert.Equal(t, http.StatusOK, e.whoami(ownerToken).Code)
				assert.EqualValues(t, 1, e.bank.calls.Load())
			})
		})
	}
}

// The answer is that of a token the bank refused, byte for byte.
func TestMalformedTokenGetsTheAnswerOfARefusedOne(t *testing.T) {
	e := newPauseEnv(t)
	malformed, refused := e.whoami("a b"), e.whoami("unknown")
	assert.EqualValues(t, 1, e.bank.calls.Load())
	assert.Equal(t, refused.Code, malformed.Code)
	assert.Equal(t, refused.Body.String(), malformed.Body.String())
	assert.Equal(t, refused.Header(), malformed.Header())
}

func TestMalformedTokenIsRefusedForClientInfo(t *testing.T) {
	e := newPauseEnv(t)
	rec := call(t, e.r.APIHandler(), http.MethodGet, "/personal/client-info", "a b", "")
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Equal(t, "FORBIDDEN", errCode(t, rec))
	assert.Zero(t, e.bank.calls.Load())
	assert.Len(t, failureTimes(e.r.api, "192.0.2.1"), 1)
}

func TestMalformedTokenLeavesTheCheckAsItIs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newPauseEnv(t)
		require.Equal(t, http.StatusOK, e.whoami(ownerToken).Code)
		time.Sleep(bankCheckInterval)
		e.block("60")
		e.unavailable("unknown", "60", 2)
		e.unblock()
		before, reports := e.checkState(), len(e.errs)

		time.Sleep(20 * time.Second)
		assert.Equal(t, http.StatusForbidden, e.whoami("a b").Code)
		assert.Equal(t, before, e.checkState())
		assert.Len(t, e.errs, reports)
		e.unavailable("new", "40", 2)
		assert.Equal(t, http.StatusOK, e.whoami(ownerToken).Code, "the answer is still kept")

		time.Sleep(40 * time.Second)
		assert.Equal(t, http.StatusForbidden, e.whoami("a b").Code)
		assert.Equal(t, http.StatusForbidden, e.whoami("new").Code, "the bank is asked at once")
		assert.EqualValues(t, 3, e.bank.calls.Load())
	})
}

func TestOtherCredentialsNeedNotLookLikeAToken(t *testing.T) {
	for name, secret := range map[string]string{
		"other characters": `admin <secret> "for" tests, пароль`,
		"over 128 bytes":   strings.Repeat("admin-secret-", 20),
	} {
		t.Run(name, func(t *testing.T) {
			require.False(t, possibleToken(secret))
			bank := &fakeBank{}
			r, err := New(Options{AnyAccount: true, API: &APIOptions{
				IngressURL:  "https://relay.example/mono/hook",
				AdminSecret: NewSecret(secret),
				AccountCheck: &AccountCheck{
					ClientID: ownerID,
					Options:  []monobank.Option{monobank.WithHTTPClient(&http.Client{Transport: bank})},
				},
			}})
			require.NoError(t, err)
			k, err := r.IssueKey(t.Context(), KeyRequest{Name: "key"})
			require.NoError(t, err)

			for _, v := range []string{secret, k.Key.Reveal()} {
				assert.Equal(t, http.StatusOK, call(t, r.APIHandler(), http.MethodGet, "/relay/v1/whoami", v, "").Code)
			}
			assert.Empty(t, failureTimes(r.api, "192.0.2.1"))
			assert.Zero(t, bank.calls.Load())
		})
	}
}
