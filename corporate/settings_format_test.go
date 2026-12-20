package corporate_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/corporate"
)

func TestSettingsMasksCompanyDetails(t *testing.T) {
	url := "https://example.org/private-hook"
	got := printedAll(corporate.Settings{
		ContactPerson: fmtSigner, Phone: fmtPhone, Email: fmtEmail, Webhook: &url,
		Pubkey: "private-key-id", Description: "private-text", Name: "private-name",
		RenameRequest:     &corporate.RenameRequestView{Cause: "private-comment"},
		PermissionRequest: &corporate.PermissionRequestView{ID: "private-id"},
	})
	for _, secret := range []string{fmtSigner, fmtPhone, fmtEmail, "private-"} {
		assert.NotContains(t, got, secret)
	}
}
