package business

import (
	"net/http"
	"strings"
	"testing"
	"time"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// BenchmarkStatement reads a full page of a statement, 500 rows, from a
// transport that is not a network.
func BenchmarkStatement(b *testing.B) {
	const row = `{"id":"ZuHWzqkKGVo","time":1700000000,"amount":-25099,"currencyCode":"980","mcc":"5411","description":"Оплата","counterName":"ТОВ","counterIban":"UA293220010000026000000000001","counterEdrpou":"12345678"}`
	body := []byte("[" + strings.Repeat(row+",", 499) + row + "]")
	c := New("t", monobank.WithBaseURL("https://bank.test"), monobank.WithHTTPClient(&http.Client{
		Transport: handlerTransport(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) }),
	}))
	b.ReportAllocs()
	b.SetBytes(int64(len(body)))
	for b.Loop() {
		items, err := c.Statement(b.Context(), "UA293220010000026000000000001", time.Unix(1699999999, 0), time.Unix(1700000001, 0), "", 500)
		if err != nil || len(items) != 500 {
			b.Fatal(len(items), err)
		}
	}
}
