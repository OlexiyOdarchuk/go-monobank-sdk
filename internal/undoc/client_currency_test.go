package undoc_test

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/corporate"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

// ofCurrency is a call that reads a numeric currency code.
type ofCurrency struct {
	// body has % where the code goes, with its name and a comma before it, and
	// path is that place.
	name, body, path string
	// needed: without the code the call fails or leaves the row out.
	needed bool
	call   func(context.Context) (currency.Code, error)
}

// currencyFields are the numeric currency codes of the answers.
func currencyFields(t *testing.T) map[string]ofCurrency {
	t.Helper()
	pers, acq := personal.New("t"), acquiring.New("t")
	corp, err := corporate.New(corpAuth{})
	require.NoError(t, err)
	jars, err := jar.New()
	require.NoError(t, err)
	biz := business.New("t")
	from := time.Unix(1_700_000_000, 0)

	const (
		account = `"accounts":[{"id":"a","balance":5%}]`
		aJar    = `"jars":[{"id":"a","balance":5%}]`
		invoice = `{"invoiceId":"a","status":"success","amount":5`
		refund  = invoice + `,"ccy":980,"cancelList":[{"status":"success","amount":5%}]}`
		payment = `{"paymentId":"a","status":"success","amount":5%}`
	)
	accountOf := func(info *bank.ClientInfo, err error) (currency.Code, error) {
		if err != nil {
			return -1, err
		}

		return info.Accounts[0].Currency, nil
	}
	jarOf := func(info *bank.ClientInfo, err error) (currency.Code, error) {
		if err != nil {
			return -1, err
		}

		return info.Jars[0].Currency, nil
	}
	paymentOf := func(p *personal.PaymentStatus, err error) (currency.Code, error) {
		if err != nil {
			return -1, err
		}

		return p.Currency, nil
	}
	invoiceOf := func(inv *acquiring.InvoiceStatusResponse, err error) (currency.Code, error) {
		if err != nil {
			return -1, err
		}

		return inv.Currency, nil
	}
	refundOf := func(inv *acquiring.InvoiceStatusResponse, err error) (currency.Code, error) {
		if err != nil || len(inv.CancelList) != 1 {
			return -1, err
		}
		assert.Equal(t, int64(5), inv.CancelList[0].Amount.Minor)

		return inv.CancelList[0].Currency, nil
	}
	syncPayment := func(ctx context.Context) (*acquiring.SyncPaymentResponse, error) {
		return acq.SyncPayment(ctx, &acquiring.SyncPaymentRequest{Amount: 1, Currency: 980, ApplePay: &acquiring.ApplePayPayload{Exp: "0642"}})
	}

	return map[string]ofCurrency{
		"personal account": {"currencyCode", `{"clientId":"c",` + account + `}`, "accounts[].currencyCode", false, func(ctx context.Context) (currency.Code, error) {
			return accountOf(pers.ClientInfo(ctx))
		}},
		"personal jar": {"currencyCode", `{"clientId":"c","accounts":[],` + aJar + `}`, "jars[].currencyCode", false, func(ctx context.Context) (currency.Code, error) {
			return jarOf(pers.ClientInfo(ctx))
		}},
		"managed client": {"currencyCode", `{"clientId":"c","managedClients":[{"clientId":"m",` + account + `}]}`, "managedClients[].accounts[].currencyCode", false, func(ctx context.Context) (currency.Code, error) {
			info, err := pers.ClientInfo(ctx)
			if err != nil {
				return -1, err
			}

			return info.ManagedClients[0].Accounts[0].Currency, nil
		}},
		"corporate account": {"currencyCode", `{"permissions":"p",` + account + `}`, "accounts[].currencyCode", false, func(ctx context.Context) (currency.Code, error) {
			return accountOf(corp.ClientInfo(ctx, "r"))
		}},
		"corporate jar": {"currencyCode", `{"permissions":"p","accounts":[],` + aJar + `}`, "jars[].currencyCode", false, func(ctx context.Context) (currency.Code, error) {
			return jarOf(corp.ClientInfo(ctx, "r"))
		}},
		"PaymentStatus": {"ccy", payment, "ccy", false, func(ctx context.Context) (currency.Code, error) {
			return paymentOf(pers.PaymentStatus(ctx, "a"))
		}},
		"CancelPayment": {"ccy", payment, "ccy", false, func(ctx context.Context) (currency.Code, error) {
			return paymentOf(pers.CancelPayment(ctx, "a"))
		}},
		"ByShortID": {"currency", `{"extJarId":"a","jarAmount":5%}`, "currency", false, func(ctx context.Context) (currency.Code, error) {
			info, err := jars.ByShortID(ctx, "a")
			if err != nil {
				return -1, err
			}

			return currency.Code(info.Currency), nil
		}},
		"QRDetails": {"ccy", `{"shortQrId":"a","amount":5%}`, "ccy", false, func(ctx context.Context) (currency.Code, error) {
			qr, err := acq.QRDetails(ctx, "a")
			if err != nil {
				return -1, err
			}
			assert.Equal(t, int64(5), qr.Amount.Minor)

			return qr.Currency, nil
		}},
		"refund of InvoiceStatus": {"ccy", refund, "cancelList[].ccy", false, func(ctx context.Context) (currency.Code, error) {
			return refundOf(acq.InvoiceStatus(ctx, "a"))
		}},
		"refund of PollInvoice": {"ccy", refund, "cancelList[].ccy", false, func(ctx context.Context) (currency.Code, error) {
			return refundOf(acq.PollInvoice(ctx, "a", acquiring.PollOptions{}))
		}},
		"refund of SyncPayment": {"ccy", refund, "cancelList[].ccy", false, func(ctx context.Context) (currency.Code, error) {
			return refundOf(syncPayment(ctx))
		}},
		// The spec requires these three, but the payment is made, and the call
		// needs only its id and status.
		"SyncPayment": {"ccy", invoice + `%}`, "ccy", false, func(ctx context.Context) (currency.Code, error) {
			return invoiceOf(syncPayment(ctx))
		}},
		"PaymentDirect": {"ccy", invoice + `%}`, "ccy", false, func(ctx context.Context) (currency.Code, error) {
			out, err := acq.PaymentDirect(ctx, &acquiring.PaymentDirectRequest{
				Amount: 1, CardData: acquiring.CardData{PAN: "4242424242424242", Exp: "0642", CVV: "123"},
			})
			if err != nil {
				return -1, err
			}

			return out.Currency, nil
		}},
		"WalletPayment": {"ccy", invoice + `%}`, "ccy", false, func(ctx context.Context) (currency.Code, error) {
			out, err := acq.WalletPayment(ctx, &acquiring.WalletPaymentRequest{CardToken: "a", Amount: 1, Currency: 980, InitiationKind: "merchant"})
			if err != nil {
				return -1, err
			}

			return out.Currency, nil
		}},
		"T2PPaymentStatus": {"ccy", `{"status":"success","amount":5%}`, "ccy", false, func(ctx context.Context) (currency.Code, error) {
			out, err := acq.T2PPaymentStatus(ctx, "a")
			if err != nil {
				return -1, err
			}

			return out.Amount.Code, nil
		}},

		"InvoiceStatus": {"ccy", invoice + `%}`, "ccy", true, func(ctx context.Context) (currency.Code, error) {
			return invoiceOf(acq.InvoiceStatus(ctx, "a"))
		}},
		"acquiring statement": {"ccy", `{"list":[` + invoice + `%}]}`, "list[].ccy", true, func(ctx context.Context) (currency.Code, error) {
			rows, err := acq.Statement(ctx, time.Unix(1, 0), time.Unix(2, 0), "")
			if err != nil {
				return -1, err
			}

			return rows[0].Currency, nil
		}},
		"refund of the acquiring statement": {"ccy", `{"list":[` + invoice + `,"ccy":980,"cancelList":[{"amount":5%}]}]}`, "list[].cancelList[].ccy", true, func(ctx context.Context) (currency.Code, error) {
			rows, err := acq.Statement(ctx, time.Unix(1, 0), time.Unix(2, 0), "")
			if err != nil {
				return -1, err
			}

			return rows[0].CancelList[0].Currency, nil
		}},
		"SubscriptionStatus": {"ccy", `{"subscriptionId":"a","status":"active","amount":5%}`, "ccy", true, func(ctx context.Context) (currency.Code, error) {
			out, err := acq.SubscriptionStatus(ctx, "a")
			if err != nil {
				return -1, err
			}

			return out.Currency, nil
		}},
		"SubscriptionPayments": {"ccy", `{"payments":[{"status":"success","amount":5%}]}`, "payments[].ccy", true, func(ctx context.Context) (currency.Code, error) {
			rows, err := acq.SubscriptionPayments(ctx, acquiring.SubscriptionPaymentsOptions{SubscriptionID: "a", DateFrom: time.Unix(1, 0)})
			if err != nil {
				return -1, err
			}

			return rows.Payments[0].Currency, nil
		}},
		"rates, A": {"currencyCodeA", `[{"currencyCodeB":980%}]`, "[].currencyCodeA", true, func(ctx context.Context) (currency.Code, error) {
			rates, err := bank.New().Rates(ctx)
			if err != nil {
				return -1, err
			}

			return currency.Code(rates[0].CurrencyCodeA), nil
		}},
		"rates, B": {"currencyCodeB", `[{"currencyCodeA":980%}]`, "[].currencyCodeB", true, func(ctx context.Context) (currency.Code, error) {
			rates, err := bank.New().Rates(ctx)
			if err != nil {
				return -1, err
			}

			return currency.Code(rates[0].CurrencyCodeB), nil
		}},
		"personal statement": {"currencyCode", `[{"id":"a","time":1700000001,"amount":5%}]`, "[].currencyCode", true, func(ctx context.Context) (currency.Code, error) {
			rows, err := pers.Transactions(ctx, "0", from, from.Add(time.Hour))
			if err != nil {
				return -1, err
			}

			return rows[0].Currency, nil
		}},
		"business account": {"currency", `{"iban":"UA293220010000026000000000001","balance":5%}`, "currency", true, func(ctx context.Context) (currency.Code, error) {
			a, err := biz.Account(ctx, "UA293220010000026000000000001")
			if err != nil {
				return -1, err
			}

			return currency.Code(a.Currency), nil
		}},
		"ByLongID": {"currency", `{"jarId":"a","amount":5%}`, "currency", true, func(ctx context.Context) (currency.Code, error) {
			info, err := jars.ByLongID(ctx, "a")
			if err != nil {
				return -1, err
			}

			return currency.Code(info.Currency), nil
		}},
	}
}

// A number outside 1 to 999 is no currency (decision of 2026-12-31): where the
// answer is of use without one the field reads as 0 and is in the report, and
// where an amount needs it the call fails or leaves the row out.
func TestClientCalls_CurrencyOutsideTheRange(t *testing.T) {
	quietDefault(t)
	fields := currencyFields(t)
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		f := fields[name]
		for code, want := range map[string]currency.Code{
			"1": 1, "980": 980, "999": 999, "0": 0, "null": 0, "": 0, "-1": 0, "1000": 0, "3000000000": 0, "99999999999999999999": 0,
		} {
			t.Run(name+", "+code, func(t *testing.T) {
				field := ""
				if code != "" {
					field = `,"` + f.name + `":` + code
				}
				answerAll(t, strings.Replace(f.body, "%", field, 1))
				synctest.Test(t, func(t *testing.T) {
					reports := capture(t)
					got, err := f.call(t.Context())
					synctest.Wait()
					// The rates and the statement keep a row without a code.
					outside := code == "-1" || len(code) > 3 && code != "null"
					if f.needed && want == 0 && (outside || !strings.HasPrefix(name, "rates") && name != "personal statement") {
						require.Error(t, err)
					} else {
						require.NoError(t, err)
						assert.Equal(t, want, got)
					}
					var left []string
					for _, r := range *reports {
						var parts struct {
							Kind     string
							Expected struct{ Path string }
							Got      struct{ Type string }
						}
						require.NoError(t, json.Unmarshal(r.JSON(), &parts))
						left = append(left, parts.Kind+" "+parts.Expected.Path+" "+parts.Got.Type)
						if outside && code != "-1" {
							assert.NotContains(t, string(r.JSON()), code)
						}
					}
					switch {
					case outside && f.needed:
						assert.Equal(t, []string{"unparsed " + f.path + " integer"}, left)
					case outside:
						assert.Equal(t, []string{"unknown-value " + f.path + " integer"}, left)
					default:
						assert.Empty(t, left)
					}
				})
			})
		}
	}
}

// The endpoint of ByShortID sends its codes as text.
func TestClientCalls_CurrencyTextOfAJar(t *testing.T) {
	quietDefault(t)
	for sent, reported := range map[string]int{`"1000"`: 1, `"-1"`: 1, `"980"`: 0, `"UAH"`: 0, `"0"`: 0, `""`: 0} {
		t.Run(sent, func(t *testing.T) {
			answerAll(t, `{"extJarId":"a","jarAmount":5,"currency":`+sent+`}`)
			synctest.Test(t, func(t *testing.T) {
				reports := capture(t)
				c, err := jar.New()
				require.NoError(t, err)
				_, err = c.ByShortID(t.Context(), "a")
				require.NoError(t, err)
				synctest.Wait()
				assert.Len(t, *reports, reported)
			})
		})
	}
}
