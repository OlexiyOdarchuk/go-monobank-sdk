package corporate_test

import (
	"encoding/base64"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/corporate"
)

func TestUpdateCompanyMasksContactsAndLogo(t *testing.T) {
	email, phone := fmtEmail, fmtPhone
	logo := []byte("private-logo")
	in := corporate.UpdateCompanyRequest{Email: &email, Phone: &phone, Logo: logo}
	for _, v := range []any{in, &in} {
		got := printedAll(v)
		for _, secret := range []string{email, phone, string(logo), fmt.Sprint(logo), base64.StdEncoding.EncodeToString(logo)} {
			assert.NotContains(t, got, secret)
		}
	}
}
