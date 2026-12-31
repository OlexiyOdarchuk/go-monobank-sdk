package monobank

import (
	"net/http"
	"net/http/cookiejar"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
)

type anyRoundTripper struct{ values []int }

func (anyRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, http.ErrNotSupported
}

// A default client must have no changed setting, or no webhook report would
// ever be sent.
func TestUndocopt_Changed(t *testing.T) {
	jar, _ := cookiejar.New(nil)
	for name, tt := range map[string]struct {
		opts []Option
		want undoc.Options
	}{
		"default":           {nil, 0},
		"other options":     {[]Option{WithRetry(1, 0, 0), WithUserAgentPrefix("x/1")}, 0},
		"same base URL":     {[]Option{WithBaseURL("https://api.monobank.ua")}, undoc.OptBaseURL},
		"base URL":          {[]Option{WithBaseURL("https://example.com")}, undoc.OptBaseURL},
		"path of it":        {[]Option{WithBaseURL("https://api.monobank.ua/x")}, undoc.OptBaseURL},
		"insecure base URL": {[]Option{WithInsecureBaseURL(true), WithBaseURL("http://example.com")}, undoc.OptBaseURL | undoc.OptInsecureBaseURL},
		"client":            {[]Option{WithHTTPClient(&http.Client{})}, undoc.OptHTTPClient},
		"timeout":           {[]Option{WithHTTPClient(&http.Client{Timeout: time.Second})}, undoc.OptHTTPClient},
		"cookies":           {[]Option{WithHTTPClient(&http.Client{Timeout: 60 * time.Second, Jar: jar})}, undoc.OptHTTPClient},
		"transport":         {[]Option{WithRoundTripper(anyRoundTripper{[]int{1}})}, undoc.OptHTTPClient},
		"doer":              {[]Option{WithHTTPDoer(doerFunc(nil))}, undoc.OptHTTPClient},
	} {
		c := New(tt.opts...)
		assert.Equal(t, tt.want, undocopt.Changed(&c, "https://api.monobank.ua"), name)
	}
	assert.Equal(t, undoc.OptBaseURL|undoc.OptHTTPClient, undocopt.Changed(&Client{}, "https://api.monobank.ua"))

	was := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = was })
	http.DefaultTransport = anyRoundTripper{}
	c := New()
	assert.Equal(t, undoc.OptHTTPClient, undocopt.Changed(&c, "https://api.monobank.ua"))
}
