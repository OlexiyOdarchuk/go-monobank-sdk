package personal

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

type doerFunc func(*http.Request) (*http.Response, error)

func (f doerFunc) Do(r *http.Request) (*http.Response, error) { return f(r) }

// A statement request the client retried is followed by the full pause
// after its last attempt: counted from the first one, the next window
// would come too early for the bank's limit.
func TestTransactionsRange_pacingCountsFromLastAttempt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var at []time.Time
		c := New("tok", monobank.WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) {
			at = append(at, time.Now())
			resp := &http.Response{
				StatusCode: http.StatusOK, Header: http.Header{},
				Body: io.NopCloser(strings.NewReader(`[]`)), Request: r,
			}
			if len(at) == 1 {
				resp.StatusCode = http.StatusTooManyRequests
				resp.Header.Set("Retry-After", "20")
			}

			return resp, nil
		})))

		from := time.Unix(1_700_000_000, 0)
		_, err := c.TransactionsRange(t.Context(), "acc", from, from.Add(40*24*time.Hour))

		require.NoError(t, err)
		require.Len(t, at, 3, "the first window twice, the second once")
		assert.Equal(t, 20*time.Second, at[1].Sub(at[0]))
		assert.Equal(t, monobank.DefaultStatementPacing, at[2].Sub(at[1]))
	})
}
