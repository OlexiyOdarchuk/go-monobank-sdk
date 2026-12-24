package monobank

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The rules are those of jar.WithUserAgentPrefix and
// installment.WithUserAgentPrefix, agreed with monobank-rs: the SDK's part
// always stays, spaces and tabs around the application's part are dropped.
func TestWithUserAgentPrefix_sent(t *testing.T) {
	sdk := UserAgent()
	for name, tc := range map[string]struct {
		opts []Option
		want string
	}{
		"name and version":          {[]Option{WithUserAgentPrefix("acme/1.2.3")}, "acme/1.2.3 " + sdk},
		"with a comment":            {[]Option{WithUserAgentPrefix("acme/1.2.3 (shop 7)")}, "acme/1.2.3 (shop 7) " + sdk},
		"spaces around":             {[]Option{WithUserAgentPrefix("  acme/1.2.3 ")}, "acme/1.2.3 " + sdk},
		"a tab at the end":          {[]Option{WithUserAgentPrefix("acme/1.2.3\t")}, "acme/1.2.3 " + sdk},
		"a space inside":            {[]Option{WithUserAgentPrefix("Acme Shop/1")}, "Acme Shop/1 " + sdk},
		"the last one counts":       {[]Option{WithUserAgentPrefix("a/1"), WithUserAgentPrefix("b/2")}, "b/2 " + sdk},
		"after a refused one":       {[]Option{WithUserAgentPrefix("a\n"), WithUserAgentPrefix("b/2")}, "b/2 " + sdk},
		"after WithUserAgent":       {[]Option{WithUserAgent("a/1"), WithUserAgentPrefix("b/2")}, "b/2 " + sdk},
		"after a bad WithUserAgent": {[]Option{WithUserAgent("a\n"), WithUserAgentPrefix("b/2")}, "b/2 " + sdk},
		"before WithUserAgent":      {[]Option{WithUserAgentPrefix("a/1"), WithUserAgent("b/2")}, "b/2"},
		"refused, WithUserAgent":    {[]Option{WithUserAgentPrefix("a\n"), WithUserAgent("b/2")}, "b/2"},
		"before a blank full value": {[]Option{WithUserAgentPrefix("a/1"), WithUserAgent(" ")}, "a/1 " + sdk},
	} {
		t.Run(name, func(t *testing.T) {
			srv, got := userAgentServer(t)
			c := New(append(tc.opts, WithBaseURL(srv.URL))...)
			for _, method := range []string{http.MethodGet, http.MethodPost} {
				*got = nil
				_, err := doTracked(t, c, method)
				require.NoError(t, err)
				assert.Equal(t, []string{tc.want}, *got)
			}
		})
	}
}

func TestWithUserAgentPrefix_requestHeaderWins(t *testing.T) {
	srv, got := userAgentServer(t)
	for _, opt := range []Option{WithUserAgentPrefix("acme/1"), WithUserAgent("acme/1")} {
		*got = nil
		c := New(WithBaseURL(srv.URL), opt)
		req := postHook(t)
		req.Header.Set("User-Agent", "mine/1")
		require.NoError(t, c.Do(req, nil))
		assert.Equal(t, []string{"mine/1"}, *got)
	}
}

// New returns no error, so every call returns the refusal, and none is said
// to have been sent.
func TestWithUserAgentPrefix_refused(t *testing.T) {
	const empty = "monobank: invalid User-Agent: the application part is empty"
	const char = "monobank: invalid User-Agent: the application part has a character other than a space and visible ASCII"
	for app, want := range map[string]string{
		"": empty, " ": empty, "\t": empty,
		"\u00a0": char, "MARK-крамниця/1": char, "\n": char, "MARK\n": char, "MARK\r\nX: y": char, "MARK\x00": char, "MARK\t1": char,
		"MARK\x7f": char, "MARK\u0085": char, "MARK\u2028": char,
	} {
		for _, opts := range [][]Option{
			{WithUserAgentPrefix(app)},
			{WithUserAgentPrefix("acme/1"), WithUserAgentPrefix(app)},
			{WithUserAgentPrefix(app), WithUserAgent("")},
		} {
			srv, got := userAgentServer(t)
			c := New(append(opts, WithBaseURL(srv.URL), WithUnsafeRetries(true))...)
			for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPost} {
				tracker, err := doTracked(t, c, method)
				require.ErrorIs(t, err, ErrInvalidUserAgent, "%q", app)
				require.EqualError(t, err, want)
				_, notSent := tracker.NotSent(err)
				assert.True(t, notSent, "%q", app)
				assert.False(t, tracker.Unsettled(), "%q", app)
			}
			assert.Empty(t, *got)
		}
	}
}
