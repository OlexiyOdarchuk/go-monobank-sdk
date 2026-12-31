package jar_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
)

// userAgents makes each lookup against a fake server that answers 503
// first, and returns the User-Agent of all four requests.
func userAgents(t *testing.T, opts ...jar.Option) []string {
	t.Helper()
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header["User-Agent"]...)
		if len(got)%2 == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)

			return
		}
		_, _ = w.Write([]byte(`{"jarId":"j","amount":1,"currency":980,"extJarId":"j"}`))
	}))
	defer srv.Close()
	c, err := jar.New(append([]jar.Option{
		jar.WithAPIBaseURL(srv.URL), jar.WithSendBaseURL(srv.URL), jar.WithRetry(2, 1, 1),
	}, opts...)...)
	require.NoError(t, err)
	_, err = c.ByLongID(t.Context(), "j")
	require.NoError(t, err)
	_, err = c.ByShortID(t.Context(), "s")
	require.NoError(t, err)
	require.Len(t, got, 4)

	return got
}

func assertAll(t *testing.T, want string, got []string) {
	t.Helper()
	for _, ua := range got {
		assert.Equal(t, want, ua)
	}
}

func TestUserAgent(t *testing.T) {
	sdk := monobank.UserAgent()
	assertAll(t, sdk, userAgents(t))
	assertAll(t, "acme/1.2.3 "+sdk, userAgents(t, jar.WithUserAgentPrefix("acme/1.2.3")))
	assertAll(t, "Acme Shop/2 "+sdk, userAgents(t, jar.WithUserAgentPrefix(" Acme Shop/2\t")))
	// The last one counts, a refused earlier one included.
	assertAll(t, "b/2 "+sdk, userAgents(t, jar.WithUserAgentPrefix("a\n"), jar.WithUserAgentPrefix("b/2")))
}

type setUserAgent string

func (ua setUserAgent) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("User-Agent", string(ua))

	return http.DefaultTransport.RoundTrip(r)
}

// The transport of the caller's http.Client has the last word.
func TestUserAgent_transportWins(t *testing.T) {
	got := userAgents(t, jar.WithHTTPClient(&http.Client{Transport: setUserAgent("mine/1")}), jar.WithUserAgentPrefix("acme/1"))
	assertAll(t, "mine/1", got)
}

func TestWithUserAgentPrefix_refused(t *testing.T) {
	for _, app := range []string{"", " ", "MARK\n", "MARK\r\nX: y", "MARK\x00", "MARK\t1", "MARK\x7f", "MARK\u0085", "MARK\u2028", "MARK-крамниця/1"} {
		c, err := jar.New(jar.WithUserAgentPrefix(app))
		require.ErrorIs(t, err, jar.ErrInvalidUserAgent, "%q", app)
		assert.Nil(t, c)
		assert.NotContains(t, err.Error(), "MARK")
	}
	_, err := jar.New(jar.WithUserAgentPrefix(""))
	require.EqualError(t, err, "jar: invalid User-Agent: the application part is empty")
	_, err = jar.New(jar.WithUserAgentPrefix("a\n"))
	require.EqualError(t, err, "jar: invalid User-Agent: the application part has a character other than a space and visible ASCII")
}
