package acquiring

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

const repeatInvoice = `{"invoiceId":"i","status":"success","amount":4200,"ccy":980}`

// repeatedKeys are bodies that have a key twice, with the reason; the first
// five are of monobank-rs.
var repeatedKeys = map[string]struct{ body, reason string }{
	"paymentInfo": {repeatWith(`980`, `980,"paymentInfo":{"fee":1,"fee":2}`), "paymentInfo.fee: repeated"},
	"new object":  {repeatWith(`980`, `980,"new":{"PRIVATE":1,"PRIVATE":2}`), "the body has a key twice"},
	"amount":      {repeatWith(`4200`, `4200,"amount":1`), "amount: repeated"},
	"status":      {repeatWith(`"success"`, `"failure","status":"success"`), "status: repeated"},
	"invoiceId":   {repeatWith(`"i"`, `"i","invoiceId":"j"`), "invoiceId: repeated"},

	"other case":     {repeatWith(`"success"`, `"success","STATUS":"failure"`), "status: repeated"},
	"new key":        {repeatWith(`980`, `980,"PRIVATE":1,"PRIVATE":1`), "the body has a key twice"},
	"in a list":      {repeatWith(`980`, `980,"cancelList":[{"amount":1},{"amount":1,"amount":2}]`), "cancelList[].amount: repeated"},
	"modifiedDate":   {repeatWith(`980`, `980,"modifiedDate":"2020-01-01T00:00:00Z","modifiedDate":"2020-01-01T00:00:00Z"`), "modifiedDate: repeated"},
	"with a missing": {repeatWith(`"ccy":980`, `"amount":1`), "amount: repeated"},
}

func repeatWith(from, to string) string { return strings.Replace(repeatInvoice, from, to, 1) }

func TestParseWebhook_repeatedKey(t *testing.T) {
	for name, tc := range repeatedKeys {
		t.Run(name, func(t *testing.T) {
			got, err := ParseWebhook([]byte(tc.body))
			require.EqualError(t, err, "acquiring: decode webhook: "+tc.reason)
			assert.Nil(t, got)
			assert.Equal(t, tc.reason, UnparsedWebhook{Body: []byte(tc.body)}.reason())
		})
	}
	_, err := ParseWebhook([]byte(repeatWith(`980`, `980,"new":{"amount":1,"in":[{"x":1},{"x":1}]},"New":1`)))
	require.NoError(t, err, "one name in two objects")
}

func TestWebhookHandler_repeatedKeyIsUnparsed(t *testing.T) {
	signer := monobanktest.NewAcquiringWebhookSigner(t)
	for name, tc := range repeatedKeys {
		t.Run(name, func(t *testing.T) {
			var unparsed []*UnparsedWebhook
			var log errLog
			dedup := NewMemoryDeduper(8)
			opts := WebhookHandlerOptions{
				Keys: &switchProvider{key: keyOf(signer)}, Dedup: dedup, OnError: log.add,
				OnEvent: func(context.Context, *InvoiceStatusResponse) error {
					t.Error("OnEvent called")

					return nil
				},
				OnUnparsed: func(_ context.Context, u *UnparsedWebhook) error {
					unparsed = append(unparsed, u)

					return nil
				},
			}
			h, err := NewWebhookHandler(context.Background(), opts)
			require.NoError(t, err)
			post := func(h http.Handler, signed string) int {
				r := signer.Request(t, http.MethodPost, "/webhook", []byte(tc.body))
				r.Header.Set("X-Sign", signer.Sign(t, []byte(signed)))
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)

				return w.Code
			}

			assert.Equal(t, http.StatusUnauthorized, post(h, tc.body+" "))
			assert.Empty(t, unparsed)
			assert.Zero(t, dedup.Len(), "no trace without the bank's signature")

			for range 2 { // the second is a redelivery
				assert.Equal(t, http.StatusOK, post(h, tc.body))
				require.Len(t, unparsed, 1)
			}
			assert.Equal(t, tc.reason, unparsed[0].Reason)
			assert.Equal(t, tc.body, string(unparsed[0].Body))
			assert.True(t, dedup.Has(unparsedKey([]byte(tc.body))))

			opts.OnUnparsed, log = nil, errLog{}
			h, err = NewWebhookHandler(context.Background(), opts)
			require.NoError(t, err)
			assert.Equal(t, http.StatusBadRequest, post(h, tc.body))
			require.Len(t, log.all(), 1)
			require.ErrorIs(t, log.all()[0], ErrWebhookUnparsed)
			assert.NotContains(t, log.all()[0].Error(), "PRIVATE")
		})
	}
}

// Of two dates neither is the state's: the age is not known, and the event
// is not dropped as stale.
func TestRepeatedModifiedDateIsNoDate(t *testing.T) {
	signer := monobanktest.NewAcquiringWebhookSigner(t)
	pub, err := ParsePubKey([]byte(signer.PubKeyField()))
	require.NoError(t, err)
	const old, now = `"modifiedDate":"2020-01-01T00:00:00Z"`, `"modifiedDate":"2099-01-01T00:00:00Z"`
	for dates, want := range map[string]error{
		old:             ErrWebhookStale,
		now:             nil,
		old + `,` + old: ErrWebhookNoTimestamp,
		old + `,` + now: ErrWebhookNoTimestamp,
		old + `,` + strings.ToUpper(old[:14]) + now[14:]: ErrWebhookNoTimestamp,
	} {
		body := []byte(repeatWith(`980`, `980,`+dates))
		require.ErrorIs(t, VerifyWebhookFresh(pub, body, signer.Sign(t, body), time.Hour), want, dates)

		unparsed := 0
		h, err := NewWebhookHandler(context.Background(), WebhookHandlerOptions{
			Keys: &switchProvider{key: keyOf(signer)}, MaxAge: time.Hour,
			OnEvent:    func(context.Context, *InvoiceStatusResponse) error { return nil },
			OnUnparsed: func(context.Context, *UnparsedWebhook) error { unparsed++; return nil },
		})
		require.NoError(t, err)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, signer.Request(t, http.MethodPost, "/webhook", body))
		assert.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, strings.Contains(dates, ","), unparsed == 1, dates)
	}
}
