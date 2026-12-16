package monobank_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

const fmtAuthToken = "tTestAuthorizerToken0123456789"

// fmt does not call methods on unexported fields, so whatever
// authorizer a client holds must not be reachable as plain data.
func TestClientFormatHidesAuthorizer(t *testing.T) {
	bare := []monobank.Client{
		monobank.New(monobank.WithAuth(business.TokenAuth{Token: fmtAuthToken})),
		monobank.New(monobank.WithAuth(acquiring.TokenAuth{Token: fmtAuthToken})),
		monobank.New(monobank.WithAuth(auth.NewPersonal(fmtAuthToken))),
		monobank.New(monobank.WithAuth(stubToken{fmtAuthToken})),
	}
	values := []any{
		personal.New(fmtAuthToken), business.New(fmtAuthToken), acquiring.New(fmtAuthToken),
		*personal.New(fmtAuthToken), *business.New(fmtAuthToken), *acquiring.New(fmtAuthToken),
	}
	for i := range bare {
		values = append(values, bare[i], &bare[i])
	}
	for _, v := range values {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%d", "%x", "%t"} {
			if out := fmt.Sprintf(verb, v); strings.Contains(out, fmtAuthToken) {
				t.Errorf("%T %s printed the token: %s", v, verb, out)
			}
		}
	}
}

// stubToken is an authorizer with no masking of its own, as a user
// might write one.
type stubToken struct{ token string }

func (stubToken) SetAuth(*http.Request) error { return nil }
