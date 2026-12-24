package monobank

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"
)

func FuzzParseErrorBody(f *testing.F) {
	f.Add([]byte(`{"errorDescription":"Unknown 'X-Token'"}`))
	f.Add([]byte(`{"errorDescription":""}`))
	f.Add([]byte(`{"errorDescription":"oops","traceId":"abc"}`))
	f.Add([]byte(`{"foo":"bar"}`))
	f.Add([]byte(``))
	f.Add([]byte(`<html>error</html>`))
	f.Add([]byte(`{"errorDescription": null}`))
	f.Add([]byte(`{"errorDescription": 42}`))
	f.Add([]byte(`{"errorDescription":"bad","errorCode":1001}`))
	f.Add([]byte(`{"errorDescription":"bad","errorCode":1e3}`))
	f.Add([]byte(`{"errorDescription":"bad","errorCode":[1]}`))
	f.Add([]byte(`{"errorDescription":"bad","errorCode":10`))
	f.Add([]byte(`{"errCode":"BAD_FILTER","errText":"bad"}`))
	f.Add([]byte(`{"errorCode":null,"errCode":1001}`))
	f.Add([]byte(`{"errorCode":"A","errCode":"B"}`))
	f.Add([]byte(`{"errCode":"` + strings.Repeat("🐈", 513) + `"}`))
	f.Add([]byte(`{"errorCode":` + strings.Repeat("7", 513) + `}`))

	f.Fuzz(func(t *testing.T, body []byte) {
		// Property: never panics on arbitrary input. Fields are always
		// strings (possibly empty) — implementation MUST NOT crash on
		// malformed JSON, weird types, huge inputs, etc. A body that is
		// not valid JSON gives nothing.
		got := parseErrorBody(body)
		if !json.Valid(body) && (got.ErrorDescription != "" || got.ErrorCode != "") {
			t.Fatalf("fields from a body that is not JSON: %+v", got)
		}
		if n := utf8.RuneCountInString(got.ErrorCode); n > 512 || !utf8.ValidString(got.ErrorCode) {
			t.Fatalf("code of %d characters, valid UTF-8: %t", n, utf8.ValidString(got.ErrorCode))
		}
	})
}

func FuzzParseRetryAfter(f *testing.F) {
	f.Add("0")
	f.Add("30")
	f.Add("Thu, 01 Jan 2026 00:00:00 GMT")
	f.Add("")
	f.Add("not a number")
	f.Add("-5")
	f.Add("99999999999999999999999")

	f.Fuzz(func(t *testing.T, raw string) {
		h := http.Header{}
		h.Set("Retry-After", raw)
		// Property: returns either noRetryAfter (-1) for unparseable
		// inputs, or a non-negative duration. Must not panic on any
		// input.
		got := parseRetryAfter(h)
		if got < 0 && got != noRetryAfter {
			t.Fatalf("parseRetryAfter returned unexpected negative duration %v for %q", got, raw)
		}
	})
}
