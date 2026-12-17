package jar_test

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
)

// errReader fails every Read with err.
type errReader struct{ err error }

func (r errReader) Read([]byte) (int, error) { return 0, r.err }

// An error while reading the response body shows the request URL as
// the other request errors do.
func TestReadBodyErrorMasksURL(t *testing.T) {
	base := "https://" + baseUser + ":" + basePass + "@jar.example"
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		readErr := fmt.Errorf("read %s: %w", r.URL, &url.Error{Op: "Read", URL: r.URL.String(), Err: io.ErrUnexpectedEOF})

		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(errReader{readErr}), Request: r}, nil
	})
	c, err := jar.New(
		jar.WithAPIBaseURL(base), jar.WithSendBaseURL(base),
		jar.WithHTTPClient(&http.Client{Transport: rt}),
	)
	require.NoError(t, err)

	for name, call := range jarCalls {
		t.Run(name, func(t *testing.T) {
			err := call(c)
			assertNoUserinfo(t, err)
			assert.ErrorIs(t, err, io.ErrUnexpectedEOF)
			assert.Contains(t, err.Error(), "https://jar.example/")
			for e := err; e != nil; e = errors.Unwrap(e) {
				assert.NotContains(t, e.Error(), basePass, "every level of the chain")
				assert.NotContains(t, e.Error(), longJarID, "every level of the chain")
			}
		})
	}
}
