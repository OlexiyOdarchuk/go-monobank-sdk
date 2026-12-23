package corporate

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/noretry"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// ProviderInfo is the company profile returned by [Client.RenameCancel].
// The two request records are optional. The spec gives no timestamp
// format, so the records preserve dates as strings.
type ProviderInfo struct {
	// CanRename tells whether a name change can be requested now. It
	// is nil when the bank did not say, which is not the same as false.
	CanRename            *bool                  `json:"canRename,omitempty"`
	ContactPerson        string                 `json:"contactPerson"`
	Description          string                 `json:"description"`
	Email                string                 `json:"email"`
	PermissionRequest    *PermissionRequestView `json:"permissionRequest"`
	PermissionsPending   string                 `json:"permissionsPending"`
	PermissionsWhitelist string                 `json:"permissionsWhitelist"`
	Phone                string                 `json:"phone"`
	RenameRequest        *RenameRequestView     `json:"renameRequest"`
	Status               RegistrationState      `json:"status"`
}

// PermissionRequestView describes the latest request to change permissions.
type PermissionRequestView struct {
	Cause      string `json:"cause"`
	Created    string `json:"created"`
	Granted    string `json:"granted"`
	ID         string `json:"id"`
	Requested  string `json:"requested"`
	ResolvedAt string `json:"resolvedAt"`
	Status     string `json:"status"`
}

// RenameRequestView describes the latest company name change request.
// Cause may contain an operator's comment or a failure code.
type RenameRequestView struct {
	Cause      string `json:"cause"`
	Created    string `json:"created"`
	ID         string `json:"id"`
	Modified   string `json:"modified"`
	Name       string `json:"name"`
	OldName    string `json:"oldName"`
	ResolvedAt string `json:"resolvedAt"`
	Status     string `json:"status"`
}

// LogValue omits contact details, free text and nested records.
func (p ProviderInfo) LogValue() slog.Value {
	attrs := []slog.Attr{slog.String("status", string(p.Status))}
	if p.CanRename != nil {
		attrs = append(attrs, slog.Bool("canRename", *p.CanRename))
	}

	return slog.GroupValue(attrs...)
}

// Format uses the same masked view as [ProviderInfo.LogValue].
func (p ProviderInfo) Format(f fmt.State, verb rune) { redact.Format(f, verb, p.LogValue()) }

// LogValue omits identifiers and operator comments.
func (p PermissionRequestView) LogValue() slog.Value {
	return slog.GroupValue(slog.String("status", p.Status))
}

// Format uses the same masked view as [PermissionRequestView.LogValue].
func (p PermissionRequestView) Format(f fmt.State, verb rune) { redact.Format(f, verb, p.LogValue()) }

// LogValue omits names, identifiers and operator comments.
func (r RenameRequestView) LogValue() slog.Value {
	return slog.GroupValue(slog.String("status", r.Status))
}

// Format uses the same masked view as [RenameRequestView.LogValue].
func (r RenameRequestView) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// RenameCancel cancels the company's pending name change while it
// awaits a signature or review. If the bank is still preparing the
// document, it recommends trying again in a second. On success the
// bank documents renameRequest.status as "canceled".
//
// The request is sent once, without the client's automatic retries,
// even with monobank.WithUnsafeRetries: if the bank canceled the
// request and only the answer was lost, a retry could report a
// cancellation that worked as a failure. After a timeout or a 5xx the
// request may already be canceled.
// https://api.monobank.ua/docs/corporate.html#tag/Korporativne-API:-avtorizaciya-ta-nalashtuvannya-kompaniyi/paths/~1personal~1corp~1rename~1cancel/post
func (c *Client) RenameCancel(ctx context.Context) (*ProviderInfo, error) {
	req, err := http.NewRequestWithContext(noretry.With(ctx), http.MethodPost, "/personal/corp/rename/cancel", http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out ProviderInfo
	if err := c.do(req, c.authMaker.New(""), &out, http.StatusOK); err != nil {
		return nil, err
	}
	return &out, nil
}
