package jar

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
)

// FuzzParseAPIErrorCode checks the errCode of any body against
// lenient.Text, which acquiring and the shared client use: the same
// code, cut to 512 characters, and none when the value holds no code.
func FuzzParseAPIErrorCode(f *testing.F) {
	for _, s := range []string{
		`{"errCode":"TMR"}`, `{"errCode":5}`, `{"errCode":1e3}`, `{"errCode":null}`,
		`{"errCode":true}`, `{"errCode":[1]}`, `{"errCode":{"a":1}}`, `{"errCode":"x","ERRCODE":1}`,
		`{"errCode":1,"errCode":"TMR"}`, `[{"errCode":1}]`, `{"errCode":1`, `"x"`, ``,
	} {
		f.Add([]byte(s))
	}
	f.Add([]byte(`{"errCode":` + strings.Repeat("7", 513) + `}`))
	f.Add([]byte(`{"errCode":"` + strings.Repeat("ж", 512) + `x"}`))
	f.Fuzz(func(t *testing.T, body []byte) {
		e := parseAPIError(200, body)
		code, unreadable := probeErrCode(body)
		if unreadable && code != "" {
			t.Fatalf("unreadable errCode with code %q", code)
		}
		var want struct {
			ErrCode lenient.Text `json:"errCode"`
		}
		if json.Unmarshal(body, &want) != nil {
			want.ErrCode = ""
		}
		if code != string(want.ErrCode) {
			t.Fatalf("probe code %q, lenient.Text %q", code, want.ErrCode)
		}
		runes := []rune(want.ErrCode)
		if prefix := string(runes[:min(len(runes), 512)]); e.ErrCode != prefix {
			t.Fatalf("APIError.ErrCode %q, want %q", e.ErrCode, prefix)
		}
	})
}
