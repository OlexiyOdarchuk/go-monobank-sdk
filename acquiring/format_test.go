package acquiring_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
)

const (
	fmtToken     = "aTestAcquiringToken0123456789"
	fmtPAN       = "4111111111111111"
	fmtPANMasked = "411111***1111"
	fmtCVV       = "739"
	fmtExp       = "0931"
	fmtCavv      = "AAABBEg0VhI0VniQEjRWAAAAAAA="
	fmtTavv      = "AgAAAAAABk4DWZ4C28yUQAAAAAA="
	fmtCardToken = "67XZtXdR4NpKU3"
	fmtGToken    = `{"signature":"MEUCIQDgToken"}`
	fmtAToken    = "eyJhcHBsZVRva2VuIjoxfQ=="
	fmtCrypto    = "AgAAAAAAAIR8CQrXcIhbQAAAAAA="
	fmtEmail     = "buyer@example.com"
)

var fmtHidden = []string{
	fmtToken, fmtPAN, fmtCVV, fmtExp, fmtCavv, fmtTavv, fmtCardToken,
	fmtGToken, fmtAToken, fmtCrypto, fmtEmail, "MEUCIQDgToken",
}

// printedAll renders v with common fmt verbs, alone and inside a
// struct, and through slog's text and JSON handlers.
func printedAll(v any) string {
	var out []string
	for _, h := range []any{v, struct{ V any }{v}} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%d", "%x"} {
			out = append(out, fmt.Sprintf(verb, h))
		}
	}
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, noTime)).Info("x", "v", v)
	slog.New(slog.NewTextHandler(&buf, noTime)).Info("x", "v", v)

	return strings.Join(append(out, buf.String()), "\n")
}

func assertHidden(t *testing.T, v any) {
	t.Helper()
	out := printedAll(v)
	for _, s := range fmtHidden {
		if strings.Contains(out, s) {
			t.Errorf("%T: output contains %q:\n%s", v, s, out)
		}
	}
}

func cardRequests() (acquiring.PaymentDirectRequest, acquiring.SyncPaymentRequest, acquiring.WalletPaymentRequest) {
	info := &acquiring.MerchantPaymInfo{Reference: "ref-1", CustomerEmails: []string{fmtEmail}}
	direct := acquiring.PaymentDirectRequest{
		Amount: 4200, Currency: currency.UAH,
		CardData:         acquiring.CardData{PAN: fmtPAN, Exp: fmtExp, CVV: fmtCVV},
		MerchantPaymInfo: info,
		WebHookURL:       "https://shop.example.com/hook",
		InitiationKind:   acquiring.InitClient,
	}
	sync := acquiring.SyncPaymentRequest{
		Amount: 4200, Currency: currency.UAH, MerchantPaymInfo: info,
		CardData: &acquiring.SyncCardData{
			PAN: fmtPAN, Type: acquiring.FPAN, Exp: fmtExp, CVV: fmtCVV,
			EciIndicator: "05", Cavv: fmtCavv, Tavv: fmtTavv,
		},
		ApplePay:  &acquiring.ApplePayPayload{Token: fmtPAN, Exp: fmtExp, EciIndicator: "05", Cryptogram: fmtCrypto},
		GooglePay: &acquiring.GooglePayPayload{Token: fmtPAN, Exp: fmtExp, EciIndicator: "05", Cryptogram: fmtCrypto},
	}
	wallet := acquiring.WalletPaymentRequest{
		CardToken: fmtCardToken, Amount: 4200, Currency: currency.UAH,
		InitiationKind: acquiring.InitMerchant, MerchantPaymInfo: info,
		GToken: fmtGToken, AToken: fmtAToken,
	}

	return direct, sync, wallet
}

func TestFormatMasksCardData(t *testing.T) {
	direct, sync, wallet := cardRequests()
	for _, v := range []any{
		direct.CardData, &direct.CardData, *sync.CardData, *sync.ApplePay, *sync.GooglePay,
		direct, &direct, sync, wallet,
		acquiring.WalletData{CardToken: fmtCardToken, WalletID: "w1", Status: acquiring.WalletCreated},
		acquiring.WalletCard{CardToken: fmtCardToken, MaskedPan: "411111******1111"},
		acquiring.SubscriptionWalletData{CardToken: fmtCardToken, WalletID: "w1"},
		acquiring.InvoiceStatusResponse{
			InvoiceID:  "inv-1",
			WalletData: &acquiring.WalletData{CardToken: fmtCardToken},
		},
		acquiring.SubscriptionStatusResponse{
			SubscriptionID: "sub-1",
			WalletData:     acquiring.SubscriptionWalletData{CardToken: fmtCardToken},
		},
	} {
		assertHidden(t, v)
	}
	if got := fmt.Sprint(direct.CardData); got != "{pan:"+fmtPANMasked+" exp:*** cvv:***}" {
		t.Errorf("CardData = %q", got)
	}
}

// The request types are the request bodies: masking must leave their
// JSON exactly as it was.
func TestCardRequestJSONUnchanged(t *testing.T) {
	direct, sync, wallet := cardRequests()
	want := []string{
		`{"amount":4200,"ccy":980,"cardData":{"pan":"4111111111111111","exp":"0931","cvv":"739"},` +
			`"merchantPaymInfo":{"reference":"ref-1","customerEmails":["buyer@example.com"]},` +
			`"webHookUrl":"https://shop.example.com/hook","initiationKind":"client"}`,
		`{"amount":4200,"ccy":980,"merchantPaymInfo":{"reference":"ref-1","customerEmails":["buyer@example.com"]},` +
			`"cardData":{"pan":"4111111111111111","type":"FPAN","exp":"0931","cvv":"739","eciIndicator":"05",` +
			`"cavv":"AAABBEg0VhI0VniQEjRWAAAAAAA=","tavv":"AgAAAAAABk4DWZ4C28yUQAAAAAA="},` +
			`"applePay":{"token":"4111111111111111","exp":"0931","eciIndicator":"05","cryptogram":"AgAAAAAAAIR8CQrXcIhbQAAAAAA="},` +
			`"googlePay":{"token":"4111111111111111","exp":"0931","eciIndicator":"05","cryptogram":"AgAAAAAAAIR8CQrXcIhbQAAAAAA="}}`,
		`{"cardToken":"67XZtXdR4NpKU3","amount":4200,"ccy":980,"initiationKind":"merchant",` +
			`"merchantPaymInfo":{"reference":"ref-1","customerEmails":["buyer@example.com"]},` +
			`"gToken":"{\"signature\":\"MEUCIQDgToken\"}","aToken":"eyJhcHBsZVRva2VuIjoxfQ=="}`,
	}
	for i, v := range []any{direct, sync, wallet} {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != want[i] {
			t.Errorf("%T json:\n got %s\nwant %s", v, b, want[i])
		}
	}
}

func TestTokenAuthFormatMasksToken(t *testing.T) {
	a := acquiring.TokenAuth{Token: fmtToken}
	assertHidden(t, a)
	assertHidden(t, &a)
	const want = "acquiring.TokenAuth{Token:***}"
	if a.String() != want || a.GoString() != want || fmt.Sprint(a) != want {
		t.Errorf("String/GoString/Sprint = %q / %q / %q", a.String(), a.GoString(), fmt.Sprint(a))
	}
	if b, err := json.Marshal(a); err != nil || string(b) != `{"Token":"***"}` {
		t.Errorf("json = %s, %v", b, err)
	}
	if txt, err := a.MarshalText(); err != nil || string(txt) != want {
		t.Errorf("text = %s, %v", txt, err)
	}
}

func TestClientFormatMasksToken(t *testing.T) {
	cli := acquiring.New(fmtToken)
	for _, v := range []any{cli, *cli} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%d", "%x"} {
			if out := fmt.Sprintf(verb, v); strings.Contains(out, fmtToken) {
				t.Errorf("%T %s printed the token: %s", v, verb, out)
			}
		}
	}
}

// noTime drops the timestamp, whose digits could match a short value
// the test looks for.
var noTime = &slog.HandlerOptions{ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
	if len(groups) == 0 && a.Key == slog.TimeKey {
		return slog.Attr{}
	}

	return a
}}
