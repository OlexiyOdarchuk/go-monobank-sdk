package relay

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
)

// The application's name goes to the bank only: a target gets the relay's
// own User-Agent, with the check of its URL and with an event.
func TestTargetsGetTheRelaysOwnUserAgent(t *testing.T) {
	var mu sync.Mutex
	got := map[string]string{}
	record := func(who string, next http.RoundTripper) http.RoundTripper {
		return roundTripFunc(func(req *http.Request) (*http.Response, error) {
			mu.Lock()
			got[who+" "+req.Method] = req.Header.Get("User-Agent")
			mu.Unlock()

			return next.RoundTrip(req)
		})
	}
	r, err := New(Options{AnyAccount: true, API: &APIOptions{
		IngressURL: "https://relay.example/mono/hook",
		AccountCheck: &AccountCheck{ClientID: ownerID, Options: []monobank.Option{
			monobank.WithHTTPClient(&http.Client{Transport: record("bank", &fakeBank{})}),
			monobank.WithUserAgentPrefix("acme/1.2.3"),
		}},
	}})
	require.NoError(t, err)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	})
	r.api.strictClient = &http.Client{Transport: record("target", roundTripFunc(func(*http.Request) (*http.Response, error) {
		return answer(http.StatusOK, "", nil), nil
	}))}
	r.api.privilegedClient = r.api.strictClient
	require.Equal(t, http.StatusOK, call(t, r.APIHandler(), http.MethodPost, pathWebhook, ownerToken, hookBody).Code)

	h, err := webhook.NewHandler(t.Context(), webhook.Options{
		Keys:         bankKeys{},
		OnEvent:      func(context.Context, *webhook.Response) error { return nil },
		DedupContext: memoryRecord{webhook.NewMemoryDeduper(64)},
		Relay:        r,
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, serveBank(h, fromBank(t, stmt("acc", "tx1", -100))))
	eventually(t, func() bool { return r.Targets()[0].Delivered == 1 })

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, map[string]string{
		"bank GET":    "acme/1.2.3 " + monobank.UserAgent(),
		"target GET":  userAgent(),
		"target POST": userAgent(),
	}, got)
	assert.Regexp(t, `^monobank-relay/\S+$`, userAgent())
}
