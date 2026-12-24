package redact_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

type maskedList []masked

func (l maskedList) Format(f fmt.State, verb rune) { redact.FormatList(f, verb, l) }

func TestFormatList(t *testing.T) {
	m := masked{secret: "TOP-SECRET"}
	for _, c := range []struct {
		list maskedList
		want string
	}{
		{nil, "[]"},
		{maskedList{}, "[]"},
		{maskedList{m}, "[" + redact.String(m.LogValue()) + "]"},
		{maskedList{m, {}}, "[" + redact.String(m.LogValue()) + " " + redact.String(masked{}.LogValue()) + "]"},
	} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%d", "%x", "%10v"} {
			if got := fmt.Sprintf(verb, c.list); got != c.want {
				t.Errorf("%s: got %q, want %q", verb, got, c.want)
			}
			got := fmt.Sprintf(verb, struct{ V *maskedList }{&c.list})
			if !strings.HasSuffix(got, c.want+"}") {
				t.Errorf("%s of a pointer in a struct: got %q, want %q at the end", verb, got, c.want)
			}
		}
	}
	if got := fmt.Sprintf("%v %s", (*maskedList)(nil), (*maskedList)(nil)); got != "<nil> <nil>" {
		t.Errorf("nil pointer: got %q", got)
	}
}
