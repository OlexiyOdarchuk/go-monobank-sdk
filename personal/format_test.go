package personal_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

func TestClientFormatMasksToken(t *testing.T) {
	const token = "uTestPersonalToken0123456789"
	cli := personal.New(token)
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%d", "%x"} {
		for _, v := range []any{cli, *cli} {
			if out := fmt.Sprintf(verb, v); strings.Contains(out, token) {
				t.Errorf("%s printed the token: %s", verb, out)
			}
		}
	}
}
