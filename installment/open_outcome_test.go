package installment_test

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
)

// A write says that it may have been done after a lost answer, and not if no
// connection was made; a read never does (#633).
func TestLostAnswer_saysWhatIsOpen(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))
	defer srv.Close()
	for _, refused := range []bool{false, true} {
		transport := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if refused {
				return nil, syscall.ECONNREFUSED
			}

			return new(net.Dialer).DialContext(ctx, network, addr)
		}}
		c, err := installment.New(testStoreID, testSecret, installment.WithRetry(3, 1, 1),
			installment.WithBaseURL(srv.URL), installment.WithHTTPClient(&http.Client{Transport: transport}))
		require.NoError(t, err)

		_, confirm := c.ConfirmOrder(t.Context(), "o")
		_, read := c.OrderState(t.Context(), "o")
		notes := map[string]error{
			"the operation may have been done":    c.CancelQRCart(t.Context(), "q"),
			"the bank may have confirmed the ord": confirm,
			"may have":                            read,
		}
		for note, err := range notes {
			var failure *url.Error
			require.ErrorAs(t, err, &failure)
			assert.Equal(t, refused, monobank.NotSent(err))
			assert.Equal(t, !refused && note != "may have", monobank.MayHaveBeenDone(err))
			if refused || note == "may have" {
				assert.NotContains(t, err.Error(), "may have")
			} else {
				assert.ErrorContains(t, err, note)
			}
		}
	}
}
