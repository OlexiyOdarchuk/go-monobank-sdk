package installment_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
)

// failingBody returns the first part of a body, then fails with err.
type failingBody struct {
	r   io.Reader
	err error
}

func (b *failingBody) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if err == io.EOF {
		return n, b.err
	}

	return n, err
}

// An error while reading the body shows the base URL by its scheme and
// host only, as the other request errors do, and the causes stay
// reachable.
func TestReadBodyErrorMasksBaseURL(t *testing.T) {
	base := "http://inst.example/" + basePrefix
	// A transport of its own, a proxy for example, may name another URL.
	nested := "https://" + baseUser + ":" + basePass + "@proxy.example/" + basePrefix
	cases := []struct {
		name       string
		status     int
		incomplete bool
		call       func(c *installment.Client) error
	}{
		{"error status", http.StatusInternalServerError, false, func(c *installment.Client) error {
			_, err := c.OrderState(context.Background(), "order-1")

			return err
		}},
		{"JSON body", http.StatusOK, true, func(c *installment.Client) error {
			_, err := c.OrderState(context.Background(), "order-1")

			return err
		}},
		{"body not decoded", http.StatusCreated, true, func(c *installment.Client) error {
			return c.CreateQRCart(context.Background(), validCart()) //nolint:staticcheck // its own read path
		}},
		{"PDF error status", http.StatusInternalServerError, false, func(c *installment.Client) error {
			_, err := c.GuaranteeLetterPDF(context.Background(), &installment.OrderDataRequest{OrderID: "order-1"})

			return err
		}},
		{"PDF body", http.StatusOK, true, func(c *installment.Client) error {
			_, err := c.GuaranteeLetterPDF(context.Background(), &installment.OrderDataRequest{OrderID: "order-1"})

			return err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				readErr := &url.Error{Op: "read", URL: nested, Err: io.ErrUnexpectedEOF}
				body := &failingBody{r: strings.NewReader(`{"a":`), err: fmt.Errorf("stream for %s: %w", r.URL, readErr)}

				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(body), Request: r, Header: http.Header{}}, nil
			})
			c, err := installment.New(testStoreID, testSecret, installment.WithRetry(1, 0, 0), installment.WithBaseURL(base),
				installment.WithInsecureBaseURL(true), installment.WithHTTPClient(&http.Client{Transport: rt}))
			require.NoError(t, err)

			err = tc.call(c)
			assertBaseURLMasked(t, err)
			assert.ErrorIs(t, err, io.ErrUnexpectedEOF)
			assert.Equal(t, tc.incomplete, errors.Is(err, installment.ErrIncompleteResponse))
		})
	}
}
