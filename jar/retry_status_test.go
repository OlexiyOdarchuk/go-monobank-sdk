package jar_test

import (
	"strconv"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
)

// 501 and 505 say that the server does not support the request, so a repeat
// would get the same answer.
func TestRetry_statusThatEndsIt(t *testing.T) {
	for status, want := range map[int]int{500: 3, 501: 1, 502: 3, 503: 3, 504: 3, 505: 1, 506: 3, 599: 3} {
		for name, call := range map[string]func(*testing.T, *jar.Client) error{
			"long":  func(t *testing.T, c *jar.Client) error { _, err := lookUp(t.Context(), c); return err },
			"short": func(t *testing.T, c *jar.Client) error { _, err := lookUpShort(t.Context(), c); return err },
		} {
			t.Run(name+" "+strconv.Itoa(status), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					s := &scriptedBank{steps: []bankStep{{status: status}}}
					var apiErr *jar.APIError
					require.ErrorAs(t, call(t, clientOver(t, s)), &apiErr)
					assert.Equal(t, status, apiErr.StatusCode)
					assert.Equal(t, want, s.count())
				})
			})
		}
	}
}
