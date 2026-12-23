package corporate_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/corporate"
)

// Settings holds the company's contacts, key, logo and webhook address
// (whose path may be a secret). Like ProviderInfo and the registration
// request, it prints only what is safe to read in a log: the status and
// the permissions.
func TestSettingsMasksCompanyDetails(t *testing.T) {
	url := "https://example.org/private-hook"
	yes := true
	s := corporate.Settings{
		ID: "private-key-id", Pubkey: "private-pubkey", Name: "private-name", Permission: "psf",
		Logo: "private-logo", Webhook: &url, Status: corporate.RegistrationApproved,
		ContactPerson: fmtSigner, Description: "private-text", Phone: fmtPhone, Email: fmtEmail,
		PermissionsWhitelist: "psf", PermissionsPending: "psfj", CanRename: &yes,
		PermissionRequest: &corporate.PermissionRequestView{
			Cause: "private-comment", ID: "private-id", Created: "private-created",
		},
		RenameRequest: &corporate.RenameRequestView{
			Cause: "private-comment", Name: "private-new", OldName: "private-old", ID: "private-id",
		},
	}
	for _, v := range []any{s, &s} {
		got := printedAll(v)
		for _, secret := range []string{fmtSigner, fmtPhone, fmtEmail, "private-", "example.org"} {
			assert.NotContains(t, got, secret)
		}
		assert.Contains(t, got, "Approved")
		assert.Contains(t, got, "psf")
	}
}
