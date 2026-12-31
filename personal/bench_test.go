package personal_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// BenchmarkTransactions reads a full page of a statement, 500 rows, from a
// transport that is not a network.
func BenchmarkTransactions(b *testing.B) {
	rows := make([]string, 500)
	for i := range rows {
		rows[i] = fmt.Sprintf(`{"id":"ZuHWzqkKGVo%d","time":%d,"description":"Покупка","mcc":5411,"originalMcc":5411,`+
			`"hold":false,"amount":-25099,"operationAmount":-25099,"currencyCode":980,"commissionRate":0,`+
			`"cashbackAmount":502,"balance":1234567,"receiptId":"XXXX-XXXX-XXXX-XXXX"}`, i, 1700000000+i)
	}
	body := []byte("[" + strings.Join(rows, ",") + "]")
	c := personal.New("token", monobank.WithHTTPClient(&http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
			Body: io.NopCloser(bytes.NewReader(body)), Request: r,
		}, nil
	})}))
	from := time.Unix(1700000000, 0)
	b.ReportAllocs()
	b.SetBytes(int64(len(body)))
	for b.Loop() {
		if txs, err := c.Transactions(context.Background(), "0", from, from.Add(time.Hour)); err != nil || len(txs) != 500 {
			b.Fatal(len(txs), err)
		}
	}
}
