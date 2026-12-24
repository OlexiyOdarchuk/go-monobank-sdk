package openbanking

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

func FuzzMessages(f *testing.F) {
	f.Add([]byte(`{"apiClientMessages":[{"category":"ERROR","code":"BAD_REQUEST","text":"bad"}]}`))
	f.Add([]byte(`{"apiClientMessages":[{"category":"ERROR","code":1001,"text":"bad"}]}`))
	f.Add([]byte(`{"apiClientMessages":[{"code":1e3,"text":5},7,null,"x",[1]]}`))
	f.Add([]byte(`{"apiClientMessages":[{"code":[1],"text":{"a":1}}]}`))
	f.Add([]byte(`{"apiClientMessages":{"code":"A"}}`))
	f.Add([]byte(`{"apiClientMessages":[]}`))
	f.Add([]byte(`{"apiClientMessages":[{"code":1001`))
	f.Add([]byte(`{"tppMessages":[{"category":"ERROR","code":"FORMAT_ERROR"}]}`))
	f.Add([]byte(`{"apiClientMessages":[7],"tppMessages":[null,{"code":5}]}`))
	f.Add([]byte(`{"apiClientMessages":{},"tppMessages":[]}`))
	f.Add([]byte(`<html>error</html>`))
	f.Add([]byte(``))

	f.Fuzz(func(t *testing.T, body []byte) {
		// Property: never panics. A body that is not valid JSON gives
		// nothing.
		msgs := Messages(&monobank.APIError{Body: body})
		if !json.Valid(body) && msgs != nil {
			t.Fatalf("messages from a body that is not JSON: %+v", msgs)
		}
	})
}

func FuzzAccountReport(f *testing.F) {
	f.Add([]byte(`"2024-01-02"`), []byte(`"2024-01-02T15:04:05.123456789+02:00"`))
	f.Add([]byte(`"02.01.2024"`), []byte(`"2006-01-02T15:04:05.999999999Z07:00"`))
	f.Add([]byte(`"2024-02-30"`), []byte(`"2024-01-02T03:04:05,5Z"`))
	f.Add([]byte(`null`), []byte(`{}`))
	f.Add([]byte(`20240102`), []byte(`["x"]`))
	f.Add([]byte(`""`), []byte(`null`))

	f.Fuzz(func(t *testing.T, day, at []byte) {
		if !json.Valid(day) || !json.Valid(at) {
			return
		}
		row := `{"transactionId":"x","bookingDate":` + string(day) +
			`,"transactionAmount":{"currency":"UAH","amount":"1"}` +
			`,"cardTransaction":{"transactionDateTime":` + string(at) + `,"tradeName":"T"}}`

		// Property: whatever JSON stands in the dates, every row is kept
		// and so are the fields beside them.
		var report AccountReport
		if err := json.Unmarshal([]byte(`{"booked":[`+row+`],"pending":[`+row+`,`+row+`]}`), &report); err != nil {
			t.Fatalf("%s: %v", row, err)
		}
		if len(report.Booked) != 1 || len(report.Pending) != 2 {
			t.Fatalf("%s: %d booked and %d pending rows", row, len(report.Booked), len(report.Pending))
		}

		// Property: a date is what the strict type reads, or zero where
		// that one gives an error.
		var wantDay Date
		if json.Unmarshal(day, &wantDay) != nil {
			wantDay = Date{}
		}
		var wantAt time.Time
		if json.Unmarshal(at, &wantAt) != nil {
			wantAt = time.Time{}
		}
		for _, tx := range []Transaction{report.Booked[0], report.Pending[0], report.Pending[1]} {
			if tx.TransactionID != "x" || tx.CardTransaction.TradeName != "T" {
				t.Fatalf("%s: a field beside the dates is lost", row)
			}
			if tx.BookingDate != wantDay || !tx.CardTransaction.TransactionDateTime.Equal(wantAt) {
				t.Fatalf("%s: dates %v and %v, want %v and %v", row,
					tx.BookingDate, tx.CardTransaction.TransactionDateTime, wantDay, wantAt)
			}
		}

		// Property: the decoded report survives a round trip.
		first, err := json.Marshal(report)
		if err != nil {
			t.Fatalf("%s: %v", row, err)
		}
		var again AccountReport
		if err := json.Unmarshal(first, &again); err != nil {
			t.Fatalf("%s: %v", first, err)
		}
		second, err := json.Marshal(again)
		if err != nil {
			t.Fatalf("%s: %v", first, err)
		}
		if !bytes.Equal(first, second) {
			t.Fatalf("round trip changed %s into %s", first, second)
		}
	})
}
