package acquiring_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

// newSignedHandler будує webhook-handler, прив'язаний до тестового
// сервера, що віддає публічний ключ підписувача.
func newSignedHandler(t *testing.T, opts acquiring.WebhookHandlerOptions) (*acquiring.WebhookHandler, *monobanktest.AcquiringWebhookSigner) {
	t.Helper()
	signer := monobanktest.NewAcquiringWebhookSigner(t)
	srv := monobanktest.NewServer(t).WithAcquiringPubKey(signer)
	cli := acquiring.New("tok", srv.Option())
	opts.Keys = cli
	h, err := acquiring.NewWebhookHandler(context.Background(), opts)
	require.NoError(t, err)
	return h, signer
}

func TestWebhookHandler_happyPath(t *testing.T) {
	var got *acquiring.InvoiceStatusResponse
	h, signer := newSignedHandler(t, acquiring.WebhookHandlerOptions{
		OnEvent: func(_ context.Context, inv *acquiring.InvoiceStatusResponse) error {
			got = inv
			return nil
		},
	})

	body := signer.MarshalBody(t, &acquiring.InvoiceStatusResponse{
		InvoiceID: "p2_x", Status: acquiring.InvoiceSuccess, Currency: 980, ModifiedDate: "2099-01-01T00:00:00Z",
	})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, signer.Request(t, http.MethodPost, "/webhook", body))

	assert.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, got)
	assert.Equal(t, "p2_x", got.InvoiceID)
	assert.Equal(t, acquiring.InvoiceSuccess, got.Status)
}

// An "expired" webhook (sent for an unfinalized hold and for an unpaid
// saveCardData invoice) must reach OnEvent like any other status: the handler
// does not filter by status, and the 200 answer stops the bank's retries.
func TestWebhookHandler_expiredDelivered(t *testing.T) {
	var got *acquiring.InvoiceStatusResponse
	var calls int
	h, signer := newSignedHandler(t, acquiring.WebhookHandlerOptions{
		OnEvent: func(_ context.Context, inv *acquiring.InvoiceStatusResponse) error {
			calls++
			got = inv
			return nil
		},
	})

	body := signer.MarshalBody(t, &acquiring.InvoiceStatusResponse{
		InvoiceID: "p2_x", Status: acquiring.InvoiceExpired, Currency: 980, ModifiedDate: "2099-01-01T00:00:00Z",
	})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, signer.Request(t, http.MethodPost, "/webhook", body))

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, 1, calls)
	require.NotNil(t, got)
	assert.Equal(t, "p2_x", got.InvoiceID)
	assert.Equal(t, acquiring.InvoiceExpired, got.Status)
}

func TestWebhookHandler_getIsNotAllowed(t *testing.T) {
	h, _ := newSignedHandler(t, acquiring.WebhookHandlerOptions{
		OnEvent: func(context.Context, *acquiring.InvoiceStatusResponse) error { return nil },
	})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/webhook", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
}

func TestWebhookHandler_badSignature(t *testing.T) {
	called := false
	h, signer := newSignedHandler(t, acquiring.WebhookHandlerOptions{
		OnEvent: func(context.Context, *acquiring.InvoiceStatusResponse) error { called = true; return nil },
	})
	body := signer.MarshalBody(t, &acquiring.InvoiceStatusResponse{InvoiceID: "p2_x"})
	req := httptest.NewRequest(http.MethodPost, "/webhook", bytes.NewReader(body))
	req.Header.Set("X-Sign", "Zm9vYmFy") // не валідний підпис

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.False(t, called)
}

func TestWebhookHandler_dedup(t *testing.T) {
	var count int
	h, signer := newSignedHandler(t, acquiring.WebhookHandlerOptions{
		Dedup: acquiring.NewMemoryDeduper(16),
		OnEvent: func(context.Context, *acquiring.InvoiceStatusResponse) error {
			count++
			return nil
		},
	})

	body := signer.MarshalBody(t, &acquiring.InvoiceStatusResponse{
		InvoiceID: "p2_x", Status: acquiring.InvoiceSuccess, Currency: 980, ModifiedDate: "2099-01-01T00:00:00Z",
	})
	// Дві однакові доставки (invoiceId + modifiedDate) -> OnEvent раз.
	for range 2 {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, signer.Request(t, http.MethodPost, "/webhook", body))
		assert.Equal(t, http.StatusOK, rec.Code)
	}
	assert.Equal(t, 1, count)

	// Інший modifiedDate = новий стан -> OnEvent ще раз.
	body2 := signer.MarshalBody(t, &acquiring.InvoiceStatusResponse{
		InvoiceID: "p2_x", Status: acquiring.InvoiceSuccess, Currency: 980, ModifiedDate: "2099-01-01T00:05:00Z",
	})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, signer.Request(t, http.MethodPost, "/webhook", body2))
	assert.Equal(t, 2, count)
}

func TestWebhookHandler_onEventErrorNoDedup(t *testing.T) {
	var count int
	dedup := acquiring.NewMemoryDeduper(16)
	h, signer := newSignedHandler(t, acquiring.WebhookHandlerOptions{
		Dedup: dedup,
		OnEvent: func(context.Context, *acquiring.InvoiceStatusResponse) error {
			count++
			if count == 1 {
				return assert.AnError // перша спроба падає
			}
			return nil
		},
	})
	body := signer.MarshalBody(t, &acquiring.InvoiceStatusResponse{
		InvoiceID: "p2_x", Status: acquiring.InvoiceSuccess, Currency: 980, ModifiedDate: "2099-01-01T00:00:00Z",
	})

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, signer.Request(t, http.MethodPost, "/webhook", body))
	assert.Equal(t, http.StatusInternalServerError, rec.Code) // 5xx -> Mono ретраїть

	// Ретрай реально виконує OnEvent знову (ключ не "отруєно").
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, signer.Request(t, http.MethodPost, "/webhook", body))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, 2, count)
}

func TestWebhookHandler_staleIgnored(t *testing.T) {
	h, signer := newSignedHandler(t, acquiring.WebhookHandlerOptions{
		MaxAge: 15 * time.Minute,
		OnEvent: func(context.Context, *acquiring.InvoiceStatusResponse) error {
			t.Error("OnEvent called")

			return nil
		},
	})
	body := signer.MarshalBody(t, &acquiring.InvoiceStatusResponse{
		InvoiceID: "p2_x", Status: acquiring.InvoiceSuccess, Currency: 980,
		ModifiedDate: "2000-01-01T00:00:00Z", // давно
	})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, signer.Request(t, http.MethodPost, "/webhook", body))
	assert.Equal(t, http.StatusOK, rec.Code)
}

func TestWebhookHandler_validation(t *testing.T) {
	_, err := acquiring.NewWebhookHandler(context.Background(), acquiring.WebhookHandlerOptions{
		OnEvent: func(context.Context, *acquiring.InvoiceStatusResponse) error { return nil },
	})
	require.ErrorIs(t, err, acquiring.ErrNilKeyProvider)

	signer := monobanktest.NewAcquiringWebhookSigner(t)
	srv := monobanktest.NewServer(t).WithAcquiringPubKey(signer)
	cli := acquiring.New("tok", srv.Option())
	_, err = acquiring.NewWebhookHandler(context.Background(), acquiring.WebhookHandlerOptions{Keys: cli})
	require.ErrorIs(t, err, acquiring.ErrNilOnEvent)
}

func TestMemoryDeduper(t *testing.T) {
	d := acquiring.NewMemoryDeduper(2)
	d.Add("a")
	d.Add("b")
	assert.True(t, d.Has("a"))
	d.Add("c") // витісняє LRU; "a" щойно читали -> витісниться "b"
	assert.True(t, d.Has("a"))
	assert.False(t, d.Has("b"))
	assert.True(t, d.Has("c"))
	assert.False(t, d.Has(""))
}

func TestDedupKey(t *testing.T) {
	const at = "2099-01-01T00:00:00Z"
	assert.Equal(t, "p2_x|2099-01-01T00:00:00Z|success|", acquiring.DedupKey(&acquiring.InvoiceStatusResponse{
		InvoiceID: "p2_x", ModifiedDate: at, Status: acquiring.InvoiceSuccess,
	}))
	assert.Equal(t, "", acquiring.DedupKey(nil))
	assert.Equal(t, "", acquiring.DedupKey(&acquiring.InvoiceStatusResponse{ModifiedDate: at}))

	// Every state that can share a modifiedDate, or have none, gets its
	// own key.
	states := []*acquiring.InvoiceStatusResponse{
		{InvoiceID: "p2_x", ModifiedDate: at, Status: acquiring.InvoiceProcessing},
		{InvoiceID: "p2_x", ModifiedDate: at, Status: acquiring.InvoiceSuccess},
		{InvoiceID: "p2_x", ModifiedDate: at, Status: acquiring.InvoiceSuccess, WalletData: &acquiring.WalletData{Status: "new"}},
		{InvoiceID: "p2_x", ModifiedDate: at, Status: acquiring.InvoiceSuccess, WalletData: &acquiring.WalletData{Status: "created"}},
		{InvoiceID: "p2_x", Status: acquiring.InvoiceProcessing},
		{InvoiceID: "p2_x", Status: acquiring.InvoiceSuccess},
	}
	seen := map[string]bool{}
	for _, inv := range states {
		k := acquiring.DedupKey(inv)
		assert.False(t, seen[k], "duplicate key %q", k)
		assert.NotEqual(t, "p2_x", k)
		seen[k] = true
	}
}

// Each distinct signed body reaches OnEvent once, including states of
// one invoice that share a modifiedDate or have none.
func TestWebhookHandler_dedupDeliversEachState(t *testing.T) {
	var got []string
	h, signer := newSignedHandler(t, acquiring.WebhookHandlerOptions{
		Dedup: acquiring.NewMemoryDeduper(16),
		OnEvent: func(_ context.Context, inv *acquiring.InvoiceStatusResponse) error {
			got = append(got, string(inv.Status)+"/"+inv.FinalAmount.String())

			return nil
		},
	})
	post := func(inv *acquiring.InvoiceStatusResponse) {
		t.Helper()
		inv.InvoiceID, inv.Currency = "p2_x", 980
		body := signer.MarshalBody(t, inv)
		for range 2 { // the second is a redelivery
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, signer.Request(t, http.MethodPost, "/webhook", body))
			assert.Equal(t, http.StatusOK, rec.Code)
		}
	}
	const at = "2099-01-01T00:00:01Z"
	post(&acquiring.InvoiceStatusResponse{Status: acquiring.InvoiceProcessing, ModifiedDate: at})
	post(&acquiring.InvoiceStatusResponse{Status: acquiring.InvoiceSuccess, ModifiedDate: at, FinalAmount: money.New(100, 980)})
	post(&acquiring.InvoiceStatusResponse{Status: acquiring.InvoiceSuccess, ModifiedDate: at, FinalAmount: money.New(60, 980)})
	post(&acquiring.InvoiceStatusResponse{Status: acquiring.InvoiceProcessing})
	post(&acquiring.InvoiceStatusResponse{Status: acquiring.InvoiceSuccess, FinalAmount: money.New(100, 980)})

	assert.Equal(t, []string{
		"processing/0.00 UAH", "success/1.00 UAH", "success/0.60 UAH",
		"processing/0.00 UAH", "success/1.00 UAH",
	}, got)
}
