package corporate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/reqtext"
)

// ErrInvalidCompanyUpdate is returned from [Client.UpdateCompany] for an update
// that sets no field, that sets Permissions to an empty or blank string
// (which the spec would read as removing every permission), or whose
// Permissions has a character that is not an ASCII letter. Nothing is sent.
// The error text names the field, never its value.
var ErrInvalidCompanyUpdate = errors.New("corporate: invalid company update")

// UpdateCompanyRequest changes only the supplied fields. A nil pointer
// omits a field, while a pointer to "" sends an explicit empty string
// (except for Permissions, see below). An empty Logo is omitted too.
// A request that sets no field is refused by [Client.UpdateCompany].
type UpdateCompanyRequest struct {
	Email *string `json:"email,omitempty"`
	Phone *string `json:"phone,omitempty"`
	// Logo holds raw PNG or JPEG bytes, at most [MaxUpdateLogoBytes];
	// a larger one makes [Client.UpdateCompany] return
	// [ErrLogoTooLarge] without sending anything. One that does not start
	// as a PNG or a JPEG is refused the same way with [ErrLogoWrongType].
	// The spec also asks for a width and height that differ by at most
	// five pixels; the SDK leaves that to the bank.
	Logo []byte `json:"logo,omitempty"`
	// RemoveLogo restores the default logo. Logo takes precedence.
	RemoveLogo bool `json:"removeLogo,omitempty"`
	// Permissions replaces the entire set. Removed permissions take
	// effect immediately. New ones may require operator review. By the
	// spec an empty set would remove every permission, so an empty or
	// blank value is refused with [ErrInvalidCompanyUpdate]; leave
	// Permissions nil to keep the permissions as they are.
	Permissions *string `json:"permissions,omitempty"`
}

// LogValue omits contact details and the image.
func (r UpdateCompanyRequest) LogValue() slog.Value {
	return slog.GroupValue(slog.Int("logoLen", len(r.Logo)), slog.Bool("removeLogo", r.RemoveLogo))
}

// Format uses the same masked view as [UpdateCompanyRequest.LogValue].
func (r UpdateCompanyRequest) Format(f fmt.State, verb rune) {
	redact.Format(f, verb, r.LogValue())
}

// UpdateCompany changes the email, phone, logo and permissions of the
// company that owns the key. Set only the fields to change; the name
// is changed with [Client.Rename].
//
// Nothing is sent, and the error is returned, in this order:
//   - a nil request is [ErrNilRequest];
//   - a logo over [MaxUpdateLogoBytes] is [ErrLogoTooLarge];
//   - a logo that is not empty and does not start as a PNG or a JPEG is
//     [ErrLogoWrongType];
//   - an update that sets no field (a nil Email, Phone and Permissions, an
//     empty Logo and RemoveLogo false), and a Permissions that is empty or
//     blank or has a character that is not an ASCII letter, match
//     [ErrInvalidCompanyUpdate]; the text names the field.
//
// Permissions is the full desired set, one character per permission:
// removed permissions apply at once, added ones that the bank grants
// without review ([ProviderInfo.PermissionsWhitelist]) too, and the
// rest wait for the operator ([ProviderInfo.PermissionsPending]). So by
// the spec an empty value would remove every permission of the company;
// the SDK refuses it, so that this cannot happen by accident. Leave
// Permissions nil to keep the permissions as they are.
//
// The spec gives the update's Email and Phone no format. It asks for a
// logo whose width and height differ by at most five pixels; the SDK does
// not check that. The bank answers 400 for an invalid phone, email, logo
// or permissions, an email already used by another application, a company
// that is not approved, or a disabled key. An explicit empty Email or
// Phone is sent as it is.
//
// The spec requires no field of the answer, so an empty [ProviderInfo] is not
// an error and does not say that nothing was changed: [Client.GetSettings]
// shows the company as it is now. A field of an unexpected JSON type reads as
// absent.
// https://api.monobank.ua/docs/corporate.html#tag/Korporativne-API:-avtorizaciya-ta-nalashtuvannya-kompaniyi/paths/~1personal~1corp~1update/post
func (c *Client) UpdateCompany(ctx context.Context, in *UpdateCompanyRequest) (*ProviderInfo, error) {
	if in == nil {
		return nil, ErrNilRequest
	}
	if err := checkLogoSize(len(in.Logo), MaxUpdateLogoBytes); err != nil {
		return nil, err
	}
	if len(in.Logo) > 0 {
		if err := checkLogoType(in.Logo); err != nil {
			return nil, err
		}
	}
	if err := checkCompanyUpdate(in); err != nil {
		return nil, err
	}
	body, err := reqtext.Marshal(in, "corporate", ErrInvalidCompanyUpdate)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "/personal/corp/update", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out ProviderInfo
	if err := c.do(req, c.authMaker.New(""), lenient.Into(&out), http.StatusOK); err != nil {
		return nil, err
	}
	return &out, nil
}

// checkCompanyUpdate refuses an update with no field set, one whose
// permission set is empty, which the spec would read as removing every
// permission, and one with a permission that Auth refuses too. A field counts
// as set when it is sent: a nil pointer and an empty Logo are omitted from the
// body, so an update with only those would go out as {}.
func checkCompanyUpdate(in *UpdateCompanyRequest) error {
	if in.Permissions != nil && strings.TrimSpace(*in.Permissions) == "" {
		return fmt.Errorf("%w: Permissions is empty or blank, which would remove every permission; leave it nil to keep them",
			ErrInvalidCompanyUpdate)
	}
	if in.Permissions != nil && strings.ContainsFunc(*in.Permissions, notLetter) {
		return fmt.Errorf("%w: Permissions has a character that is not a letter", ErrInvalidCompanyUpdate)
	}
	if in.Email == nil && in.Phone == nil && len(in.Logo) == 0 && !in.RemoveLogo && in.Permissions == nil {
		return fmt.Errorf("%w: nothing to change, set at least one field", ErrInvalidCompanyUpdate)
	}

	return nil
}
