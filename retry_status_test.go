package monobank

import (
	"net/http"
	"strconv"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 501 and 505 say that the server does not support the request, so a repeat
// would get the same answer. That holds for every request that is otherwise
// repeated.
func TestRetry_statusThatEndsIt(t *testing.T) {
	write := func(t *testing.T) *http.Request {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "/x", http.NoBody)
		require.NoError(t, err)
		req.Header.Set("Idempotency-Key", "k")

		return req
	}
	for name, request := range map[string]func(*testing.T) *http.Request{"read": getReq, "write with a key": write} {
		for status, want := range map[int]int{500: 3, 501: 1, 502: 3, 503: 3, 504: 3, 505: 1, 506: 3, 599: 3} {
			t.Run(name+" "+strconv.Itoa(status), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					d := &scripted{steps: []scriptedStep{{status: status}}}
					err := New(WithHTTPDoer(d)).Do(request(t), nil)
					var apiErr *APIError
					require.ErrorAs(t, err, &apiErr)
					assert.Equal(t, status, apiErr.StatusCode)
					assert.Len(t, d.at, want)
				})
			})
		}
	}
}
