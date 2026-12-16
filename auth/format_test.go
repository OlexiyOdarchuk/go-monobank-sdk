package auth_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
)

const testToken = "uTestPersonalToken0123456789"

// printed renders v with every verb an application is likely to use.
func printed(v any) string {
	return strings.Join([]string{
		fmt.Sprintf("%v", v), fmt.Sprintf("%+v", v), fmt.Sprintf("%#v", v),
		fmt.Sprintf("%s", v), fmt.Sprintf("%q", v), fmt.Sprintf("%d", v),
		fmt.Sprintf("%x", v), fmt.Sprint(v),
	}, "\n")
}

func TestPersonalFormatMasksToken(t *testing.T) {
	a := auth.NewPersonal(testToken)
	var asAuthorizer auth.Authorizer = a
	holders := []any{
		a, &a, asAuthorizer,
		// fmt does not call methods on unexported fields, so the
		// token must not be reachable as plain data either.
		struct{ a auth.Authorizer }{a},
		struct{ p auth.Personal }{a},
		struct{ P auth.Personal }{a},
	}
	for i, h := range holders {
		if out := printed(h); strings.Contains(out, testToken) {
			t.Errorf("holder %d printed the token:\n%s", i, out)
		}
	}
	if got, want := fmt.Sprint(a), "auth.Personal{token:***}"; got != want {
		t.Errorf("Sprint = %q, want %q", got, want)
	}
	if got := a.String(); got != "auth.Personal{token:***}" {
		t.Errorf("String = %q", got)
	}
	if got := a.GoString(); strings.Contains(got, testToken) {
		t.Errorf("GoString = %q", got)
	}
	b, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), testToken) {
		t.Errorf("json = %s", b)
	}
}

func TestPersonalZeroValueStillRejected(t *testing.T) {
	var a auth.Personal
	if got := fmt.Sprint(a); got != "auth.Personal{token:***}" {
		t.Errorf("Sprint = %q", got)
	}
}
