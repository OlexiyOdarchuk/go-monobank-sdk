package acquiring

import (
	"encoding/json"
	"testing"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

func FuzzParsePubKey(f *testing.F) {
	f.Add([]byte(""))
	f.Add([]byte("not-base64!!!"))
	f.Add([]byte("LS0tLS1CRUdJTiBQVUJMSUMgS0VZLS0tLS0K")) // "-----BEGIN PUBLIC KEY-----\n"
	f.Add([]byte("AAAA"))                                 // valid base64 of 3 zero bytes (not a key)

	f.Fuzz(func(t *testing.T, raw []byte) {
		// Property: ParsePubKey must never panic. Invalid base64,
		// invalid PEM, invalid SPKI, wrong curve — all return error.
		_, _ = ParsePubKey(raw)
	})
}

func FuzzParseWebhook(f *testing.F) {
	f.Add([]byte(`{"invoiceId":"i1","status":"success","amount":1000,"ccy":980,"createdDate":"2026-01-01T00:00:00Z","modifiedDate":"2026-01-01T00:00:01Z"}`))
	f.Add([]byte(`{}`))
	f.Add([]byte(``))
	f.Add([]byte(`null`))
	f.Add([]byte(`{"status":"created","amount":"not-a-number"}`))

	f.Fuzz(func(t *testing.T, body []byte) {
		// Property: never panic. Invalid payloads return error.
		_, _ = ParseWebhook(body)
	})
}

func FuzzAsAPIError(f *testing.F) {
	f.Add([]byte(`{"errCode":"NOT_FOUND","errText":"bad"}`))
	f.Add([]byte(`{"errCode":1001,"errText":"bad"}`))
	f.Add([]byte(`{"errCode":1e3,"errText":"bad"}`))
	f.Add([]byte(`{"errCode":"1001","errText":5}`))
	f.Add([]byte(`{"errCode":[1],"errText":{"a":1}}`))
	f.Add([]byte(`{"errCode":null}`))
	f.Add([]byte(`{"errCode":1001`))
	f.Add([]byte(`<html>error</html>`))
	f.Add([]byte(``))

	f.Fuzz(func(t *testing.T, body []byte) {
		// Property: never panics, and the status always comes through.
		// A body that is not valid JSON gives no code and no text.
		e, ok := AsAPIError(&monobank.APIError{StatusCode: 400, Body: body})
		if !ok || e.StatusCode != 400 {
			t.Fatalf("lost the status: ok=%v err=%+v", ok, e)
		}
		if !json.Valid(body) && (e.Code != "" || e.Text != "") {
			t.Fatalf("fields from a body that is not JSON: %+v", e)
		}
	})
}
