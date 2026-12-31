package undoc_test

import (
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/relaycode"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

// refusedWebHook is what SetWebHook gives for an answer: the text of the error,
// and how many warns and reports there were.
func refusedWebHook(t *testing.T, status int, body string, opts ...monobank.Option) (text string, warns, reports int) {
	t.Helper()
	undoc.ResetForTests()
	stop, ok := undoc.Capture(func(*undoc.Report) { reports++ })
	require.True(t, ok)
	defer stop()
	var log strings.Builder
	h := &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}},
			Body: io.NopCloser(strings.NewReader(body)), Request: r,
		}, nil
	})}
	opts = append(opts, monobank.WithHTTPClient(h), monobank.WithLogger(slog.New(slog.NewTextHandler(&log, nil))))
	err := personal.New("token", opts...).SetWebHook(t.Context(), "https://example.com/hook")
	require.Error(t, err)

	return err.Error(), strings.Count(log.String(), "undocumented API behaviour"), reports
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// The errors of relay/1 are documented, so one from a base URL that the
// application chose is not reported (#715). Anything else is, and so is the
// same body from the bank's own address.
func TestClientCalls_RelayErrors(t *testing.T) {
	relay := monobank.WithBaseURL("https://relay.example")
	for _, code := range relaycode.All {
		for _, status := range []int{404, 409, 422} {
			body := `{"errCode":"` + code + `","errText":"why"}`
			text, warns, reports := refusedWebHook(t, status, body, relay)
			assert.Zero(t, warns, "%s %d", code, status)
			assert.Zero(t, reports, "%s %d", code, status)
			assert.Contains(t, text, code+": why")

			own, warns, reports := refusedWebHook(t, status, body)
			assert.Equal(t, 1, warns, "%s %d", code, status)
			assert.Equal(t, 1, reports, "%s %d", code, status)
			assert.Equal(t, text, strings.Replace(own, "api.monobank.ua", "relay.example", 1))
		}
	}
	for name, tt := range map[string]struct {
		body string
		want int
	}{
		"unknown code":         {`{"errCode":"SOMETHING_ELSE","errText":"why"}`, 1},
		"another letter case":  {`{"errCode":"not_found"}`, 1},
		"spaces around":        {`{"errCode":" NOT_FOUND "}`, 1},
		"another name":         {`{"errorCode":"NOT_FOUND"}`, 1},
		"code in a list":       {`{"errCode":["NOT_FOUND"]}`, 1},
		"code in an object":    {`{"errCode":{"errCode":"NOT_FOUND"}}`, 1},
		"code deeper":          {`{"error":{"errCode":"NOT_FOUND"}}`, 1},
		"number":               {`{"errCode":404}`, 1},
		"null":                 {`{"errCode":null}`, 1},
		"empty":                {`{"errCode":""}`, 1},
		"no code":              {`{"errText":"NOT_FOUND"}`, 1},
		"a list of errors":     {`[{"errCode":"NOT_FOUND"}]`, 1},
		"text":                 {`"NOT_FOUND"`, 1},
		"cut, as from the API": {`{"errCode":"NOT_FOUND","errText":"wh`, 0}, // no JSON is never reported
	} {
		for _, opts := range [][]monobank.Option{{relay}, nil} {
			_, warns, reports := refusedWebHook(t, 422, tt.body, opts...)
			assert.Equal(t, tt.want, warns, "%s, %d options", name, len(opts))
			assert.Equal(t, tt.want, reports, "%s, %d options", name, len(opts))
		}
	}
}
