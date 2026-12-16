package installment_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
)

var fmtVerbs = []string{"%v", "%+v", "%#v", "%s", "%q", "%d", "%x"}

// printedAll renders v with common fmt verbs, alone and inside a
// struct, and through slog's text and JSON handlers.
func printedAll(v any) string {
	var out []string
	for _, h := range []any{v, struct{ V any }{v}} {
		for _, verb := range fmtVerbs {
			out = append(out, fmt.Sprintf(verb, h))
		}
	}
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, noTime)).Info("x", "v", v)
	slog.New(slog.NewTextHandler(&buf, noTime)).Info("x", "v", v)

	return strings.Join(append(out, buf.String()), "\n")
}

func TestClientFormatMasksSecret(t *testing.T) {
	const secret = "topsecret-store-key"
	cli, err := installment.New("store-1", secret, installment.WithBaseURL("https://x.example"))
	require.NoError(t, err)
	// The key as text, as the decimal bytes %v prints for a []byte,
	// and as the hex %x / %#v print.
	hidden := []string{secret, "116 111 112", hex.EncodeToString([]byte(secret)), "0x74, 0x6f"}
	for _, v := range []any{cli, *cli} {
		out := printedAll(v)
		for _, s := range hidden {
			if strings.Contains(out, s) {
				t.Errorf("%T output contains %q:\n%s", v, s, out)
			}
		}
	}
	const want = "{storeID:store-1 secret:*** baseURL:https://x.example}"
	if got := fmt.Sprint(cli); got != want {
		t.Errorf("Sprint = %q, want %q", got, want)
	}
	if cli.String() != want || cli.GoString() != want {
		t.Errorf("String/GoString = %q / %q", cli.String(), cli.GoString())
	}
	// Signing still uses the key.
	assert.NotEmpty(t, cli.Sign([]byte(`{}`)))
	assert.NoError(t, cli.VerifyCallback([]byte(`{}`), cli.Sign([]byte(`{}`))))
}

const (
	fmtFirst    = "Олександр"
	fmtLast     = "Сідоренко"
	fmtINN      = "1234567890"
	fmtPhone    = "+380671234567"
	fmtIBAN     = "UA213223130000026007233566001"
	fmtCard     = "537541******9876"
	fmtPassport = "КВ123456"
	fmtRegistry = "19900101-01234"
)

func TestFormatMasksPersonalData(t *testing.T) {
	info := installment.ClientInfo{FirstName: fmtFirst, LastName: fmtLast, MiddleName: "Петрович", INN: fmtINN}
	docs := installment.ClientDocuments{
		Passport:              &installment.PassportOrResidencePermitDocument{Number: "123456", Series: "КВ", Issued: "Шевченківський РВ"},
		IDCard:                &installment.IDCardDocument{Number: fmtPassport, RegistryNumber: fmtRegistry},
		InternationalPassport: &installment.InternationalPassport{Number: "FA123456", Series: "FA"},
	}
	customer := installment.Customer{FirstName: fmtFirst, LastName: fmtLast, INN: fmtINN, Document: &docs}
	payment := installment.Payment{DestID: fmtINN, DestName: fmtLast + " ФОП", DestAccNo: fmtIBAN, DestMFO: "322001"}
	data := installment.OrderData{
		Header: installment.Header{RequestID: "rq-1"},
		Expansion: installment.Expansion{
			Customer: &customer, PaymentDestination: &payment,
			Invoice: &installment.Invoice{InvoiceNumber: "inv-1"},
		},
	}
	for _, v := range []any{
		info, installment.ValidateClientResponse{Found: true, Client: &info},
		installment.ValidateClientRequest{Phone: fmtPhone},
		installment.CreateOrderRequest{
			StoreOrderID: "o-1", ClientPhone: fmtPhone,
			AdditionalParams: &installment.CreateAdditionalParams{SellerPhone: fmtPhone},
		},
		installment.CreateAdditionalParams{SellerPhone: fmtPhone},
		installment.OrderShortInfo{StoreOrderID: "o-1", MaskedCard: fmtCard, IBAN: fmtIBAN},
		docs, *docs.Passport, *docs.IDCard, *docs.InternationalPassport,
		customer, payment, data.Expansion, data, &data,
	} {
		out := printedAll(v)
		for _, s := range []string{
			fmtFirst, fmtLast, "Петрович", fmtINN, fmtPhone, fmtIBAN, "537541", fmtPassport,
			fmtRegistry, "123456", "Шевченківський", "FA123456", "7890",
		} {
			if strings.Contains(out, s) {
				t.Errorf("%T output contains %q:\n%s", v, s, out)
			}
		}
	}
}

// Responses are decoded from JSON and requests are sent as JSON;
// masking must not change either encoding.
func TestFormatLeavesJSONAlone(t *testing.T) {
	b, err := json.Marshal(installment.ValidateClientRequest{Phone: fmtPhone})
	require.NoError(t, err)
	assert.JSONEq(t, `{"phone":"+380671234567"}`, string(b))
	b, err = json.Marshal(installment.ClientInfo{FirstName: fmtFirst, INN: fmtINN})
	require.NoError(t, err)
	assert.JSONEq(t, `{"first_name":"Олександр","inn":"1234567890"}`, string(b))
}

func apiErrorFor(t *testing.T, status int, body string) *installment.APIError {
	t.Helper()
	cli, _ := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Trace-Id", "tr-9")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	})
	_, err := cli.ValidateClient(context.Background(), fmtPhone)
	var apiErr *installment.APIError
	require.ErrorAs(t, err, &apiErr)

	return apiErr
}

func TestAPIErrorKeepsOnlyTheMessage(t *testing.T) {
	// A JSON body without "message" can echo the request back.
	e := apiErrorFor(t, http.StatusBadRequest, `{"error":"invalid","phone":"`+fmtPhone+`"}`)
	assert.Empty(t, e.Message)
	assert.NotContains(t, e.Error(), fmtPhone)
	assert.Equal(t, "installment: 400 (trace=tr-9)", e.Error())

	// A gateway page keeps a short, single-line snippet.
	page := "<html>\r\n<head><title>502 Bad Gateway</title></head>" + strings.Repeat("x", 4096)
	e = apiErrorFor(t, http.StatusBadGateway, page)
	assert.LessOrEqual(t, len(e.Message), 64+len("…"))
	assert.True(t, strings.HasPrefix(e.Message, "<html>  <head><title>502 Bad Gateway"), e.Message)
	assert.Equal(t, "tr-9", e.TraceID)

	// Fields of the error itself cannot be set from the body.
	e = apiErrorFor(t, http.StatusBadRequest, `{"message":"bad","StatusCode":200,"TraceID":"x"}`)
	assert.Equal(t, "bad", e.Message)
	assert.Equal(t, http.StatusBadRequest, e.StatusCode)
	assert.Equal(t, "tr-9", e.TraceID)
}

// noTime drops the timestamp, whose digits could match a short value
// the test looks for.
var noTime = &slog.HandlerOptions{ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
	if len(groups) == 0 && a.Key == slog.TimeKey {
		return slog.Attr{}
	}

	return a
}}
