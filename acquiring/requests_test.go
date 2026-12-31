package acquiring_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
)

// The limits below are those of the published spec (v2412): required
// fields, enums and the form of the interval.

// requireInvalid checks that call is refused with ErrInvalidRequest before
// it is sent, and that the text names field.
func requireInvalid(t *testing.T, field string, call func(*acquiring.Client) error) {
	t.Helper()
	assert.Contains(t, requireRefused(t, acquiring.ErrInvalidRequest, call), field)
}

func TestFinalizeInvoice_needsAnAmount(t *testing.T) {
	text := requireRefused(t, acquiring.ErrInvalidAmount, func(c *acquiring.Client) error {
		return errOf(c.FinalizeInvoice(t.Context(), &acquiring.FinalizeRequest{InvoiceID: "i"}))
	})
	assert.Equal(t, "acquiring: invalid amount: FinalizeRequest.Amount must be positive", text)
}

func TestWalletPayment_requiredFields(t *testing.T) {
	good := acquiring.WalletPaymentRequest{
		CardToken: "tok", Amount: 1, Currency: currency.UAH, InitiationKind: acquiring.InitMerchant,
	}
	pay := func(change func(*acquiring.WalletPaymentRequest)) func(*acquiring.Client) error {
		in := good
		change(&in)

		return func(c *acquiring.Client) error { return errOf(c.WalletPayment(t.Context(), &in)) }
	}
	for name, change := range map[string]func(*acquiring.WalletPaymentRequest){
		"CardToken":          func(*acquiring.WalletPaymentRequest) {},
		"GToken":             func(r *acquiring.WalletPaymentRequest) { r.CardToken, r.GToken = "", "g" },
		"AToken":             func(r *acquiring.WalletPaymentRequest) { r.CardToken, r.AToken = "", "a" },
		"dollars":            func(r *acquiring.WalletPaymentRequest) { r.Currency = currency.USD },
		"client":             func(r *acquiring.WalletPaymentRequest) { r.InitiationKind = acquiring.InitClient },
		"a kind added later": func(r *acquiring.WalletPaymentRequest) { r.InitiationKind = "terminal" },
	} {
		t.Run(name, func(t *testing.T) { requireSent(t, pay(change)) })
	}
	for name, tc := range map[string]struct {
		field  string
		change func(*acquiring.WalletPaymentRequest)
	}{
		"no token":         {"exactly one of", func(r *acquiring.WalletPaymentRequest) { r.CardToken = "" }},
		"card and Google":  {"exactly one of", func(r *acquiring.WalletPaymentRequest) { r.GToken = "g" }},
		"card and Apple":   {"exactly one of", func(r *acquiring.WalletPaymentRequest) { r.AToken = "a" }},
		"Google and Apple": {"exactly one of", func(r *acquiring.WalletPaymentRequest) { r.CardToken, r.GToken, r.AToken = "", "g", "a" }},
		"no currency":      {"Currency", func(r *acquiring.WalletPaymentRequest) { r.Currency = 0 }},
		"bad currency":     {"Currency", func(r *acquiring.WalletPaymentRequest) { r.Currency = -980 }},
		"no kind":          {"InitiationKind", func(r *acquiring.WalletPaymentRequest) { r.InitiationKind = "" }},
		"blank kind":       {"InitiationKind", func(r *acquiring.WalletPaymentRequest) { r.InitiationKind = " " }},
	} {
		t.Run(name, func(t *testing.T) { requireInvalid(t, tc.field, pay(tc.change)) })
	}
}

func TestSyncPayment_requiredFields(t *testing.T) {
	pay := func(change func(*acquiring.SyncPaymentRequest)) func(*acquiring.Client) error {
		in := acquiring.SyncPaymentRequest{Amount: 1, Currency: currency.UAH}
		change(&in)

		return func(c *acquiring.Client) error { return errOf(c.SyncPayment(t.Context(), &in)) }
	}
	card, apple, google := docsSyncCard(), applePay(), &acquiring.GooglePayPayload{Token: "t", Exp: docsExp}
	requireSent(t, pay(func(r *acquiring.SyncPaymentRequest) { r.CardData = card }))
	requireSent(t, pay(func(r *acquiring.SyncPaymentRequest) { r.ApplePay = apple }))
	requireSent(t, pay(func(r *acquiring.SyncPaymentRequest) { r.GooglePay = google }))
	for _, change := range []func(*acquiring.SyncPaymentRequest){
		func(*acquiring.SyncPaymentRequest) {},
		func(r *acquiring.SyncPaymentRequest) { r.CardData, r.ApplePay = card, apple },
		func(r *acquiring.SyncPaymentRequest) { r.CardData, r.GooglePay = card, google },
		func(r *acquiring.SyncPaymentRequest) { r.ApplePay, r.GooglePay = apple, google },
	} {
		requireInvalid(t, "exactly one of", pay(change))
	}
	requireInvalid(t, "Currency", pay(func(r *acquiring.SyncPaymentRequest) { r.CardData, r.Currency = card, 0 }))
}

func TestSubscriptionCreate_interval(t *testing.T) {
	create := func(interval string) func(*acquiring.Client) error {
		return func(c *acquiring.Client) error {
			return errOf(c.SubscriptionCreate(t.Context(), &acquiring.SubscriptionCreateRequest{Amount: 1, Interval: interval}))
		}
	}
	for _, interval := range []string{"1d", "2w", "1m", "1y", "10d", "365d"} {
		requireSent(t, create(interval))
	}
	for _, interval := range []string{
		"", " ", "m", "1", "0m", "00d", "-1m", "+1m", "1h", "1M", "1.5m", "1 m", " 1m", "1m ", "1mm", "m1", "1m\n", "١m",
	} {
		requireInvalid(t, "Interval", create(interval))
	}
}

func TestSubscriptionEdit_action(t *testing.T) {
	edit := func(action acquiring.SubscriptionAction) func(*acquiring.Client) error {
		return func(c *acquiring.Client) error {
			return c.SubscriptionEdit(t.Context(), &acquiring.SubscriptionEditRequest{SubscriptionID: "s", Action: action})
		}
	}
	requireSent(t, edit(acquiring.SubscriptionCancel))
	for _, action := range []acquiring.SubscriptionAction{"", " ", "Cancel", "pause"} {
		requireInvalid(t, "Action", edit(action))
	}
}

func TestSubscriptionLists_periodAndPage(t *testing.T) {
	from := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	type opts struct {
		later       time.Duration // of DateFrom
		to          time.Time
		limit, page int
	}
	calls := map[string]func(opts) func(*acquiring.Client) error{
		"SubscriptionList": func(o opts) func(*acquiring.Client) error {
			return func(c *acquiring.Client) error {
				return errOf(c.SubscriptionList(t.Context(),
					acquiring.SubscriptionListOptions{DateFrom: from.Add(o.later), DateTo: o.to, Limit: o.limit, Page: o.page}))
			}
		},
		"SubscriptionPayments": func(o opts) func(*acquiring.Client) error {
			return func(c *acquiring.Client) error {
				return errOf(c.SubscriptionPayments(t.Context(), acquiring.SubscriptionPaymentsOptions{
					SubscriptionID: "s", DateFrom: from.Add(o.later), DateTo: o.to, Limit: o.limit, Page: o.page,
				}))
			}
		},
		"SubscriptionListAll": func(o opts) func(*acquiring.Client) error {
			return func(c *acquiring.Client) error {
				for _, err := range c.SubscriptionListAll(t.Context(),
					acquiring.SubscriptionListOptions{DateFrom: from.Add(o.later), DateTo: o.to, Limit: o.limit, Page: o.page}) {
					return err
				}

				return nil
			}
		},
		"SubscriptionPaymentsAll": func(o opts) func(*acquiring.Client) error {
			return func(c *acquiring.Client) error {
				for _, err := range c.SubscriptionPaymentsAll(t.Context(), acquiring.SubscriptionPaymentsOptions{
					SubscriptionID: "s", DateFrom: from.Add(o.later), DateTo: o.to, Limit: o.limit, Page: o.page,
				}) {
					return err
				}

				return nil
			}
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			requireSent(t, call(opts{}))
			requireSent(t, call(opts{to: from, limit: 1, page: 1}))
			requireSent(t, call(opts{to: from.In(time.FixedZone("", 3*3600)).Add(time.Second)}))

			// The query has whole seconds, so within one there is no order.
			requireSent(t, call(opts{later: 900 * time.Millisecond, to: from.Add(100 * time.Millisecond)}))

			refusal := requireRefused(t, acquiring.ErrInvalidPeriod, call(opts{to: from.Add(-time.Second)}))
			assert.NotContains(t, refusal, "statement")
			requireInvalid(t, "Limit", call(opts{limit: -1}))
			requireInvalid(t, "Page", call(opts{page: -1}))
		})
	}
}

func TestMonoPayKeyImport_blankKey(t *testing.T) {
	for _, key := range []string{"", " \n"} {
		requireInvalid(t, "KeyValue", func(c *acquiring.Client) error {
			return errOf(c.MonoPayKeyImport(t.Context(), &acquiring.MonoPayKeyImportRequest{KeyValue: key}))
		})
	}
}

func TestBasket_blankTextAndNoLines(t *testing.T) {
	_, err := acquiring.NewBasketItem(" \t", "c", 1, 1)
	require.ErrorIs(t, err, acquiring.ErrBasketName)
	_, err = acquiring.NewBasketItem("n", " ", 1, 1)
	require.ErrorIs(t, err, acquiring.ErrBasketCode)

	items, err := acquiring.NewBasket().Build(0)
	require.NoError(t, err)
	assert.Equal(t, []acquiring.BasketItem{}, items)
	_, err = acquiring.NewBasket().Build(100)
	require.ErrorIs(t, err, acquiring.ErrBasketTotal)
}

// A line that costs nothing says so: total goes out as 0. The rest of the
// request is the same as without the line's total.
func TestBasket_freeLineHasATotal(t *testing.T) {
	items, err := acquiring.NewBasket().
		AddItem("Кава", "c1", 1, 100).
		AddItem("Подарунок", "c2", 2, 0).
		Build(100)
	require.NoError(t, err)
	// Without Filled a priced line has no total, and it is not zero.
	items = append(items, acquiring.BasketItem{Name: "Чай", Code: "c3", Qty: 1, Sum: 50},
		// A total that is set goes out as it is, for the bank to judge.
		acquiring.BasketItem{Name: "Лід", Code: "c4", Qty: 1, Total: 5})
	info := &acquiring.MerchantPaymInfo{Reference: "r", BasketOrder: items}

	for path, call := range map[string]func(*acquiring.Client) error{
		"/api/merchant/invoice/create": func(c *acquiring.Client) error {
			return errOf(c.CreateInvoice(t.Context(), &acquiring.CreateInvoiceRequest{Amount: 100, Code: "x", MerchantPaymInfo: info}))
		},
		"/api/merchant/invoice/payment-direct": func(c *acquiring.Client) error {
			return errOf(c.PaymentDirect(t.Context(), &acquiring.PaymentDirectRequest{
				Amount: 100, CardData: docsCard(), InitiationKind: acquiring.InitMerchant, MerchantPaymInfo: info,
			}))
		},
		"/api/merchant/wallet/payment": func(c *acquiring.Client) error {
			return errOf(c.WalletPayment(t.Context(), &acquiring.WalletPaymentRequest{
				CardToken: "t", Amount: 100, Currency: currency.UAH, InitiationKind: acquiring.InitMerchant, MerchantPaymInfo: info,
			}))
		},
	} {
		cli, body := captureBody(t, path, anyAnswer)
		require.NoError(t, call(cli))
		var got struct {
			Amount int `json:"amount"`
			Info   struct {
				Reference string           `json:"reference"`
				Basket    []map[string]any `json:"basketOrder"`
			} `json:"merchantPaymInfo"`
		}
		require.NoError(t, json.Unmarshal([]byte(*body), &got))
		assert.Equal(t, 100, got.Amount)
		assert.Equal(t, "r", got.Info.Reference)
		assert.Equal(t, []map[string]any{
			{"name": "Кава", "code": "c1", "qty": 1.0, "sum": 100.0, "total": 100.0},
			{"name": "Подарунок", "code": "c2", "qty": 2.0, "sum": 0.0, "total": 0.0},
			{"name": "Чай", "code": "c3", "qty": 1.0, "sum": 50.0},
			{"name": "Лід", "code": "c4", "qty": 1.0, "sum": 0.0, "total": 5.0},
		}, got.Info.Basket, path)
	}
	assert.Zero(t, items[1].Total)
}

// A total that the caller set is not replaced by the 0 of a free line.
func TestBasket_ownTotalIsKept(t *testing.T) {
	cli, body := captureBody(t, "/api/merchant/invoice/create", anyAnswer)
	_, err := cli.CreateInvoice(t.Context(), &acquiring.CreateInvoiceRequest{Amount: 100, MerchantPaymInfo: &acquiring.MerchantPaymInfo{
		Reference: "r", BasketOrder: []acquiring.BasketItem{
			{Name: "own", Code: "c1", Qty: 1, Sum: 0, Total: 7},
			{Name: "free", Code: "c2", Qty: 1, Sum: 0},
		},
	}})
	require.NoError(t, err)
	var got struct {
		Info struct {
			Basket []struct {
				Total *int64 `json:"total"`
			} `json:"basketOrder"`
		} `json:"merchantPaymInfo"`
	}
	require.NoError(t, json.Unmarshal([]byte(*body), &got))
	require.Len(t, got.Info.Basket, 2)
	require.NotNil(t, got.Info.Basket[0].Total)
	assert.Equal(t, int64(7), *got.Info.Basket[0].Total)
	require.NotNil(t, got.Info.Basket[1].Total)
	assert.Zero(t, *got.Info.Basket[1].Total)
}

// A request without a free line goes out byte for byte as encoding/json
// writes the exported type.
func TestBasket_otherRequestsUnchanged(t *testing.T) {
	in := &acquiring.CreateInvoiceRequest{Amount: 100, MerchantPaymInfo: &acquiring.MerchantPaymInfo{
		Reference: "r", BasketOrder: []acquiring.BasketItem{{Name: "n", Code: "c", Qty: 1, Sum: 100}},
	}}
	want, err := json.Marshal(in)
	require.NoError(t, err)
	cli, body := captureBody(t, "/api/merchant/invoice/create", anyAnswer)
	_, err = cli.CreateInvoice(t.Context(), in)
	require.NoError(t, err)
	assert.Equal(t, string(want), *body)
}

func TestReceipt_blankEmail(t *testing.T) {
	receipt := func(email string) func(*acquiring.Client) error {
		return func(c *acquiring.Client) error { return errOf(c.Receipt(t.Context(), "i", email)) }
	}
	requireSent(t, receipt("")) // no letter
	requireSent(t, receipt("a@example.com"))
	requireInvalid(t, "email", receipt(" "))
}

func TestPOSTransactionCancel_language(t *testing.T) {
	refund := func(lang string) func(*acquiring.Client) error {
		return func(c *acquiring.Client) error {
			return errOf(c.POSTransactionCancelWithResponse(t.Context(),
				&acquiring.POSTransactionCancelRequest{RRN: "r", Amount: 1, Language: lang}))
		}
	}
	assert.Equal(t, "uk", acquiring.POSLanguageUkrainian)
	assert.Equal(t, "en", acquiring.POSLanguageEnglish)
	for _, lang := range []string{"", acquiring.POSLanguageUkrainian, acquiring.POSLanguageEnglish} {
		requireSent(t, refund(lang))
	}
	for _, lang := range []string{" ", "ua", "de", "uk-UA"} {
		requireInvalid(t, "Language", refund(lang))
	}
}

func TestQRAmountTypes(t *testing.T) {
	list, err := answering(`{"list":[{"amountType":"merchant"},{"amountType":"client"},{"amountType":"fix"}]}`).QRList(t.Context())
	require.NoError(t, err)
	require.Len(t, list, 3)
	assert.Equal(t, acquiring.QRAmountMerchant, list[0].AmountType)
	assert.Equal(t, acquiring.QRAmountClient, list[1].AmountType)
	assert.Equal(t, acquiring.QRAmountFixed, list[2].AmountType)
}

// New returns no error, so the calls that carry the headers do.
// The spec requires neither header, and each stands for itself.
func TestWithCMS_blankValues(t *testing.T) {
	var name, version []string
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		name, version = r.Header.Values("X-Cms"), r.Header.Values("X-Cms-Version")
		_, _ = w.Write([]byte(anyAnswer))
	}))
	t.Cleanup(srv.Close)
	create := func(opts ...monobank.Option) error {
		c := acquiring.New("tok", append(opts, monobank.WithBaseURL(srv.URL))...)

		return errOf(c.CreateInvoice(t.Context(), &acquiring.CreateInvoiceRequest{Amount: 1}))
	}
	for _, tc := range []struct{ name, version, wantName, wantVersion string }{
		{"own", "1", "own", "1"}, {"own", "", "own", ""}, {"", "8.9", "", "8.9"}, {" ", "8.9", "", "8.9"},
		{"own", " \t", "own", ""}, {" ", " ", "", ""}, {"", "", "", ""}, {"own\n", "1", "!", ""}, {"own", "1\x00", "!", ""},
	} {
		name, version, n = nil, nil, 0
		err := create(acquiring.WithCMS(tc.name, tc.version))
		if tc.wantName == "!" {
			require.ErrorContains(t, err, "X-Cms", "%q", tc)
			assert.Zero(t, n, "a value that no header can carry is not sent")

			continue
		}
		require.NoError(t, err, "%q", tc)
		values := func(want string) []string {
			if want == "" {
				return nil
			}

			return []string{want}
		}
		assert.Equal(t, values(tc.wantName), name, "%q", tc)
		assert.Equal(t, values(tc.wantVersion), version, "%q", tc)
	}
}
