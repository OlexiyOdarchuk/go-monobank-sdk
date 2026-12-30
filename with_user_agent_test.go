package monobank

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/notsent"
)

const wantUserAgentError = "monobank: invalid User-Agent: it has a line break or an ASCII control character other than a tab"

// userAgentServer returns the User-Agent headers it got, one per request.
func userAgentServer(t *testing.T) (*httptest.Server, *[]string) {
	t.Helper()
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Values("User-Agent")...)
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)

	return srv, &got
}

// doTracked makes one call and returns its tracker.
func doTracked(t *testing.T, c Client, method string) (*notsent.Tracker, error) {
	t.Helper()
	ctx, tracker := notsent.Track(t.Context())
	req, err := http.NewRequestWithContext(ctx, method, "/x", strings.NewReader("{}"))
	require.NoError(t, err)

	return tracker, c.Do(req, nil)
}

func TestWithUserAgent_sent(t *testing.T) {
	sdk := UserAgent()
	for name, tc := range map[string]struct {
		opts []Option
		want string
	}{
		"no option":                     {nil, sdk},
		"empty":                         {[]Option{WithUserAgent("")}, sdk},
		"space":                         {[]Option{WithUserAgent(" ")}, sdk},
		"spaces and a tab":              {[]Option{WithUserAgent(" \t  ")}, sdk},
		"no-break space":                {[]Option{WithUserAgent("\u00a0")}, sdk},
		"line separator":                {[]Option{WithUserAgent("\u2028")}, sdk},
		"with the SDK part":             {[]Option{WithUserAgent("acme/1.2.3 " + sdk)}, "acme/1.2.3 " + sdk},
		"one character":                 {[]Option{WithUserAgent("x")}, "x"},
		"tab inside":                    {[]Option{WithUserAgent("acme\t1")}, "acme\t1"},
		"no-break space at the start":   {[]Option{WithUserAgent("\u00a0acme/1")}, "\u00a0acme/1"},
		"Ukrainian":                     {[]Option{WithUserAgent("крамниця/1")}, "крамниця/1"},
		"blank after a value":           {[]Option{WithUserAgent("acme/1"), WithUserAgent(" ")}, "acme/1"},
		"the last value wins":           {[]Option{WithUserAgent("a/1"), WithUserAgent("b/2")}, "b/2"},
		"a good value after a bad one":  {[]Option{WithUserAgent("a\n"), WithUserAgent("b/2")}, "b/2"},
		"a good value, bad ones before": {[]Option{WithUserAgent("a\n"), WithUserAgent("\x00"), WithUserAgent("b/2")}, "b/2"},
	} {
		t.Run(name, func(t *testing.T) {
			srv, got := userAgentServer(t)
			c := New(append(tc.opts, WithBaseURL(srv.URL))...)
			for _, method := range []string{http.MethodGet, http.MethodPost} {
				*got = nil
				tracker, err := doTracked(t, c, method)
				require.NoError(t, err)
				assert.Equal(t, []string{tc.want}, *got)
				_, notSent := tracker.NotSent(err)
				assert.False(t, notSent)
			}
		})
	}
}

// A value that cannot be sent fails every call in the same way, and nothing
// is said to have been sent: not the first call, not a later one.
func TestWithUserAgent_refused(t *testing.T) {
	for name, opts := range map[string][]Option{
		"LF":                       {WithUserAgent("MARK\n1")},
		"CRLF":                     {WithUserAgent("MARK/1\r\nX-Other: 1")},
		"CR":                       {WithUserAgent("MARK\r1")},
		"NUL":                      {WithUserAgent("MARK\x001")},
		"DEL":                      {WithUserAgent("MARK\x7f1")},
		"LF at the end":            {WithUserAgent("MARK/1\n")},
		"only a LF":                {WithUserAgent("\n")},
		"a bad value after a good": {WithUserAgent("acme/1"), WithUserAgent("MARK\n")},
		"a blank after a bad one":  {WithUserAgent("MARK\n"), WithUserAgent(" ")},
	} {
		t.Run(name, func(t *testing.T) {
			srv, got := userAgentServer(t)
			c := New(append(opts, WithBaseURL(srv.URL), WithUnsafeRetries(true))...)
			for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPost, http.MethodDelete} {
				tracker, err := doTracked(t, c, method)
				require.ErrorIs(t, err, ErrInvalidUserAgent)
				require.EqualError(t, err, wantUserAgentError)
				var apiErr *APIError
				require.NotErrorAs(t, err, &apiErr)
				why, notSent := tracker.NotSent(err)
				assert.True(t, notSent, "the call was not sent")
				assert.Equal(t, "the client refused the request", why)
				assert.False(t, tracker.Unsettled(), "nothing may have taken effect")
			}
			assert.Empty(t, *got)
		})
	}
}

// The refusal comes first: no limiter token, no signature and no hook are
// spent on a call that cannot be made, and a header of the request's own
// does not hide the wrong option.
func TestWithUserAgent_refusedBeforeAnythingRuns(t *testing.T) {
	var ran []string
	c := New(
		WithUserAgent("a\n"),
		WithRateLimiter(limiterFunc(func() error {
			ran = append(ran, "limiter")

			return nil
		})),
		WithAuth(authFunc(func(*http.Request) error {
			ran = append(ran, "auth")

			return nil
		})),
		WithRequestHook(func(*http.Request) { ran = append(ran, "request hook") }),
		WithResponseHook(func(*http.Response, error) { ran = append(ran, "response hook") }),
		WithHTTPDoer(doerFunc(func(*http.Request) (*http.Response, error) {
			ran = append(ran, "transport")

			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
		})),
	)
	req := postHook(t)
	require.ErrorIs(t, c.Do(req, nil), ErrInvalidUserAgent)
	req = postHook(t)
	req.Header.Set("User-Agent", "mine/1")
	require.ErrorIs(t, c.Do(req, nil), ErrInvalidUserAgent)
	assert.Empty(t, ran)
	// The nil request is looked at after the options.
	require.ErrorIs(t, c.Do(nil, nil), ErrInvalidUserAgent)

	// An unusable base URL is still reported before it.
	c = New(WithUserAgent("a\n"), WithBaseURL("http://bank.example"))
	require.ErrorIs(t, c.Do(postHook(t), nil), ErrInsecureBaseURL)
}

// net/http decides what a header may hold, so it is asked about every byte.
func TestWithUserAgent_refusesWhatNetHTTPRefuses(t *testing.T) {
	srv, _ := userAgentServer(t)
	for b := range 256 {
		ua := "a" + string([]byte{byte(b)}) + "b"
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL, http.NoBody)
		require.NoError(t, err)
		req.Header.Set("User-Agent", ua)
		resp, err := srv.Client().Do(req)
		if err == nil {
			require.NoError(t, resp.Body.Close())
		}
		_, got := doTracked(t, New(WithBaseURL(srv.URL), WithUserAgent(ua)), http.MethodGet)
		if err != nil {
			require.ErrorIs(t, got, ErrInvalidUserAgent, "byte %#x", b)
		} else {
			require.NoError(t, got, "byte %#x", b)
		}
	}
}

type userAgentBody struct {
	*strings.Reader
	closed bool
}

func (b *userAgentBody) Close() error {
	b.closed = true
	return nil
}

func TestInvalidUserAgentClosesBody(t *testing.T) {
	for _, opt := range []Option{WithUserAgent("bad\n"), WithUserAgentPrefix("bad\n")} {
		c := New(opt)
		body := &userAgentBody{Reader: strings.NewReader("data")}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "/test", body)
		require.NoError(t, err)
		require.ErrorIs(t, c.Do(req, nil), ErrInvalidUserAgent)
		assert.True(t, body.closed)
		require.ErrorIs(t, c.Do(nil, nil), ErrInvalidUserAgent)
	}
}
