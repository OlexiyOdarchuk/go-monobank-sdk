package laravelmonobank

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
)

// noKey stands in for the bank: the CSRF check answers before the handler
// asks for the key, and if it did not, the test must not reach the network.
type noKey struct{}

func (noKey) ServerKey(context.Context) (*bank.ServerKey, error) {
	return nil, errors.New("no bank in this test")
}

// The control for the 401s of the webhook tests: the package's own handler,
// mounted in the web group, never checks the signature, because the CSRF
// check answers the bank's cross-site POST 403 first. So a 401 from the
// package's route shows that the route is outside CSRF.
func TestInTheWebGroupTheSameDeliveryWouldBe403(t *testing.T) {
	var runs atomic.Int32
	m := New(func(cfg *Config) {
		cfg.PersonalWebhookPathSecret = "0123456789abcdef0123456789abcdef"
		cfg.PersonalWebhook.Keys = noKey{}
		cfg.PersonalWebhook.OnEvent = func(context.Context, *webhook.Response) error {
			runs.Add(1)
			return nil
		}
	})
	client := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{m},
		Routes: laravel.Routes{Web: func(route *routing.Router, _ *config.Config) {
			route.Handle("POST /web/monobank", m.personalWebhook)
		}},
	}, laraveltest.Env(map[string]string{
		// Only what the test sets in code, whatever the developer's own
		// environment has.
		envPersonalToken: "", envAcquiringToken: "", envAcquiringTestToken: "", envBusinessToken: "",
		envInstallmentStoreID: "", envInstallmentSecret: "", envPersonalWebhookSecret: "", envAcquiringWebhookSecret: "",
	}))

	body := `{"type":"StatementItem","data":{"account":"GdIXP9tJybhRwW4yl457iw","statementItem":{"id":"XfHmJ0KH0p1jVAw58w","time":1778612175,"description":"Поповнення «Донатики🥰»","mcc":4829,"originalMcc":4829,"amount":-20000,"operationAmount":-20000,"currencyCode":980,"commissionRate":0,"cashbackAmount":0,"balance":62360,"hold":true,"receiptId":"ACAB-X504-7TP3-143T"}}}`
	req := httptest.NewRequest(http.MethodPost, "/web/monobank", strings.NewReader(body))
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Key-Id", "2626ff34473bb66260b930af946fa9641a06bcd4")
	req.Header.Set("X-Sign", "hqiXbiDWs4lCkg/i9cZaqWBHgvio2PhGNnzkBiU7MBJxnODkMf8RYKsaLke8gbm+1XSvZgmMHPYFw3XswwL7Qw==")

	client.Do(req).AssertStatus(http.StatusForbidden)
	if got := runs.Load(); got != 0 {
		t.Errorf("OnEvent ran %d times, want 0", got)
	}
}
