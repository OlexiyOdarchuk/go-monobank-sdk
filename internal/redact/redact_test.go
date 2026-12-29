package redact_test

import (
	"fmt"
	"log/slog"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

type masked struct{ secret string }

func (m masked) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("secret", redact.Secret(m.secret)),
		slog.Any("list", []slog.Value{slog.IntValue(1), slog.GroupValue(slog.Bool("ok", true))}),
		slog.Any("masks", []string{"****1234"}),
	)
}

func (m masked) Format(f fmt.State, verb rune) { redact.Format(f, verb, m.LogValue()) }

func TestFormatPrintsLogValueForEveryVerb(t *testing.T) {
	m := masked{secret: "TOP-SECRET"}
	want := "{secret:*** list:[1 {ok:true}] masks:[****1234]}"
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%d", "%x", "%10v"} {
		if got := fmt.Sprintf(verb, m); got != want {
			t.Errorf("%s: got %q, want %q", verb, got, want)
		}
		if got := fmt.Sprintf(verb, &m); got != want {
			t.Errorf("%s of a pointer: got %q, want %q", verb, got, want)
		}
	}
	if got := fmt.Sprint([]masked{m}); got != "["+want+"]" {
		t.Errorf("slice: got %q", got)
	}
}

func TestURL(t *testing.T) {
	for _, c := range []struct{ raw, want string }{
		{"", ""},
		// The schemes that name a server keep the host and the port.
		{"https://example.com", "https://example.com"},
		{"https://example.com/", "https://example.com"},
		{"https://example.com/MARK", "https://example.com/***"},
		{"https://example.com?a=MARK", "https://example.com/***"},
		{"https://example.com#MARK", "https://example.com/***"},
		{"https://MARK:MARK@example.com:8443/MARK?a=MARK#MARK", "https://example.com:8443/***"},
		{"https://MARK:MARK@example.com", "https://example.com"},
		{"http://[::1]:8080/MARK", "http://[::1]:8080/***"},
		{"HTTPS://example.com/MARK", "https://example.com/***"},
		{"http://example.com", "http://example.com"},
		{"ftp://example.com/MARK", "ftp://example.com/***"},
		{"ws://example.com/MARK", "ws://example.com/***"},
		{"wss://example.com:444/MARK", "wss://example.com:444/***"},
		// Any other scheme is all that is shown, and only before "//": what
		// follows it is free-form, and without "//" the text before the colon
		// can be a user name or a host.
		{"myapp://MARK", "myapp://***"},
		{"myapp://callback?code=MARK", "myapp://***"},
		{"myapp://MARK:MARK@callback:80/MARK#MARK", "myapp://***"},
		{"MYAPP://MARK", "myapp://***"},
		{"myapp:MARK", "***"},
		{"myapp:", "***"},
		{"myapp:done", "***"},
		{"com.example.app:/MARK", "***"},
		{"a+b.c-d1://MARK", "a+b.c-d1://***"},
		{"file:///MARK", "file://***"},
		{"mailto:MARK@example.com", "***"},
		{"mailto:ivan@e.example", "***"},
		{"ivan:secret@host.example", "***"},
		{"MARKuser:MARKpass@example.com", "***"},
		{"localhost:8080/MARK", "***"},
		// "//" further on does not count.
		{"MARK:MARK@host/?next=https://MARK", "***"},
		{"httpsx://MARK", "httpsx://***"},
		// No origin to show.
		{"https:///MARK", "***"},
		{"https:MARK", "***"},
		{"//MARK.example/MARK", "***"},
		{"MARK", "***"},
		{"/MARK", "***"},
		{"https://example.com:MARK/", "***"},
		{"https://example.com/%zzMARK", "***"},
		// A host that does not print as it reads: invalid UTF-8, or a
		// character that is invisible or reorders the text around it.
		{"https://a\u202eb.example/MARK", "***"},
		{"https://a\u034fb.example/MARK", "***"},
		{"https://a\u115fb.example/MARK", "***"},
		{"https://a\u3164b.example/MARK", "***"},
		{"https://a\ufe0fb.example/MARK", "***"},
		{"https://a%E2%80%AEb.example/MARK", "***"},
		{"https://\u2066a.example", "***"},
		{"https://a\u2069.example", "***"},
		{"https://a\u200f.example:8443/MARK", "***"},
		{"https://a\u061c.example", "***"},
		{"https://a\u200b.example", "***"},
		{"https://a\u0085.example", "***"},
		{"https://a\u2028.example", "***"},
		{"https://a\xffb.example/MARK", "***"},
		{"https://a%FFb.example/MARK", "***"},
		{"ftp://a%C3.example/MARK", "***"},
		// The rest of the address is hidden, so it does not matter there.
		{"https://a.example/\u202eMARK", "https://a.example/***"},
		{"https://%E2%80%AEMARK@a.example", "https://a.example"},
		// A host in letters of any script prints as it is.
		{"https://приклад.укр/MARK", "https://приклад.укр/***"},
		{"myapp://MARK\n", "***"},
		{"1app://MARK", "***"},
	} {
		if got := redact.URL(c.raw); got != c.want {
			t.Errorf("URL(%q) = %q, want %q", c.raw, got, c.want)
		}
	}
}

func TestMasks(t *testing.T) {
	cases := []struct {
		name, got, want string
	}{
		{"secret", redact.Secret("abc"), "***"},
		{"secret empty", redact.Secret(""), ""},
		{"name", redact.Name("Олена"), "О***"},
		{"name of the same start", redact.Name("Олександра"), "О***"},
		{"name one rune", redact.Name("Я"), "***"},
		{"name empty", redact.Name(""), ""},
		{"id", redact.ID("1234567890"), "***"},
		{"iban", redact.IBAN("UA213223130000026007233566001"), "UA***6001"},
		{"iban short", redact.IBAN("UA12"), "***"},
		{"iban 8", redact.IBAN("UA123456"), "***"},
		{"iban 9", redact.IBAN("UA1234567"), "UA***4567"},
		{"iban not ascii", redact.IBAN("UA2132231300000260072335660€"), "***"},
		{"iban empty", redact.IBAN(""), ""},
		{"pan", redact.PAN("4111111111111111"), "***1111"},
		{"pan empty", redact.PAN(""), ""},
		{"pan not ascii", redact.PAN("4242424242424€42"), "***"},
		{"pan not ascii at the start", redact.PAN("€4242424242424242"), "***"},
		{"pan 12", redact.PAN("411111111111"), "***"},
		{"pan 13", redact.PAN("4111111111111"), "***1111"},
		{"pan short", redact.PAN("411111"), "***"},
		{"card mask", redact.CardMask("537541******1234"), "****1234"},
		{"card mask empty", redact.CardMask(""), ""},
		{"card mask 6", redact.CardMask("123456"), "****"},
		{"card mask 7", redact.CardMask("1234567"), "****4567"},
		{"card mask not ascii", redact.CardMask("537541**41€"), "****"},
		{"phone", redact.Phone("+380671234567"), "***"},
		{"phone empty", redact.Phone(""), ""},
		{"email", redact.Email("olena@example.com"), "***"},
		{"email empty", redact.Email(""), ""},
		{"url", redact.URL("https://user:pw@example.com/hook/abc?x=1"), "https://example.com/***"},
		{"url root", redact.URL("https://example.com/"), "https://example.com"},
		{"url bad", redact.URL("not a url"), "***"},
		{"snippet", redact.Snippet([]byte("line1\nline2"), 100), "line1 line2"},
		{"snippet cut", redact.Snippet([]byte("абв"), 3), "а…"},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, c.got, c.want)
		}
	}
}
