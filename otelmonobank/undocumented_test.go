package otelmonobank_test

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/otelmonobank"
	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

// The span of a call is the same whether or not its answer has something
// that the SDK reports.
func TestWithTracer_undocumentedAnswer(t *testing.T) {
	span := func(accountType string) (*recordedSpan, string) {
		tr, log := &recordingTracer{}, &bytes.Buffer{}
		c := personal.New("t", otelmonobank.WithTracer(tr), monobank.WithLogger(slog.New(slog.NewTextHandler(log, nil))),
			monobank.WithRoundTripper(roundTripFunc(func(r *http.Request) (*http.Response, error) {
				resp := okResponse(r)
				resp.Body = io.NopCloser(strings.NewReader(`{"clientId":"a","accounts":[{"id":"b","type":"` + accountType + `"}]}`))

				return resp, nil
			})))
		_, err := c.ClientInfo(t.Context())
		require.NoError(t, err)
		spans := tr.recorded()
		require.Len(t, spans, 1)
		spans[0].endAt = time.Time{}

		return spans[0], log.String()
	}
	known, quiet := span("black")
	unknown, warned := span("newKind")
	assert.Equal(t, known, unknown)
	assert.Empty(t, quiet)
	assert.Contains(t, warned, "undocumented API behaviour")
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
