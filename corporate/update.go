package corporate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// UpdateCompanyRequest changes only the supplied fields. A nil pointer
// omits a field, while a pointer to "" sends an explicit empty string.
type UpdateCompanyRequest struct {
	Email *string `json:"email,omitempty"`
	Phone *string `json:"phone,omitempty"`
	// Logo holds raw PNG or JPEG bytes. The bank accepts up to 100 KB
	// and a width and height differing by at most five pixels.
	Logo []byte `json:"logo,omitempty"`
	// RemoveLogo restores the default logo. Logo takes precedence.
	RemoveLogo bool `json:"removeLogo,omitempty"`
	// Permissions replaces the entire set. Removed permissions take
	// effect immediately. New ones may require operator review.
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

// UpdateCompany updates the contacts, logo or permissions associated
// with the company's key. PermissionsPending lists requested permissions
// awaiting review. A name change requires a separate request.
// https://api.monobank.ua/docs/corporate.html#tag/Korporativne-API:-avtorizaciya-ta-nalashtuvannya-kompaniyi/paths/~1personal~1corp~1update/post
func (c *Client) UpdateCompany(ctx context.Context, in *UpdateCompanyRequest) (*ProviderInfo, error) {
	if in == nil {
		return nil, ErrNilRequest
	}
	body, err := json.Marshal(in)
	if err != nil {
		return nil, fmt.Errorf("marshal: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "/personal/corp/update", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out ProviderInfo
	if err := c.do(req, c.authMaker.New(""), &out, http.StatusOK); err != nil {
		return nil, err
	}
	return &out, nil
}
