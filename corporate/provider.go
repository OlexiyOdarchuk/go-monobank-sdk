package corporate

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/jsonfield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/nofield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/noretry"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/notsent"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
)

// RenameStatus is the state of a company name change request, the
// value of [RenameRequestView.Status]. The bank may add states, so an
// unknown value still decodes.
type RenameStatus string

// is compares without regard to the letter case and to spaces at the ends.
func (s RenameStatus) is(other RenameStatus) bool {
	return strings.EqualFold(strings.TrimSpace(string(s)), string(other))
}

// Possible RenameStatus values, as the spec lists them for
// renameRequest.status.
const (
	// RenameWaitSign — the new agreement waits for the owner's
	// signature in the monobank app.
	RenameWaitSign RenameStatus = "waitSign"
	// RenameReview — the owner signed and the operator is reviewing the
	// request.
	RenameReview RenameStatus = "review"
	// RenameSignRejected — the owner rejected the signature.
	RenameSignRejected RenameStatus = "signRejected"
	// RenameApproved — the operator approved the new name.
	RenameApproved RenameStatus = "approved"
	// RenameDeclined — the operator declined the request.
	RenameDeclined RenameStatus = "declined"
	// RenameCanceled — the request was canceled, for example with
	// [Client.RenameCancel].
	RenameCanceled RenameStatus = "canceled"
	// RenameExpired — the time to sign ran out.
	RenameExpired RenameStatus = "expired"
	// RenameFailed — the bank could not process the request;
	// [RenameRequestView.Cause] says why.
	RenameFailed RenameStatus = "failed"
)

// RenameCause is [RenameRequestView.Cause]. For a request in
// [RenameFailed] it is a machine code, one of the constants below. For
// an approved or a declined one it is the operator's comment, free
// text, so a value that is none of the constants is not an error: check
// that Status is [RenameFailed] before comparing Cause with the codes.
type RenameCause string

// Failure codes of a [RenameFailed] request. The spec lists the three
// names (noFopCard, notDirector, internal) and does not explain them;
// the meanings below are the SDK's reading of the names.
const (
	// RenameCauseNoFopCard — no FOP card was found to sign with.
	RenameCauseNoFopCard RenameCause = "noFopCard"
	// RenameCauseNotDirector — the signer is not the company's
	// director.
	RenameCauseNotDirector RenameCause = "notDirector"
	// RenameCauseInternal — an internal error on the bank's side.
	RenameCauseInternal RenameCause = "internal"
)

// PermissionRequestStatus is the state of a request to change the
// company's permissions, the value of [PermissionRequestView.Status].
// The bank may add states, so an unknown value still decodes.
type PermissionRequestStatus string

// Possible PermissionRequestStatus values, as the spec lists them for
// permissionRequest.status.
const (
	// PermissionRequestReview — the operator is reviewing the request.
	PermissionRequestReview PermissionRequestStatus = "review"
	// PermissionRequestApproved — everything requested was granted.
	PermissionRequestApproved PermissionRequestStatus = "approved"
	// PermissionRequestPartial — only part of what was requested was
	// granted; [PermissionRequestView.Granted] says which.
	PermissionRequestPartial PermissionRequestStatus = "partial"
	// PermissionRequestDeclined — the operator declined the request.
	PermissionRequestDeclined PermissionRequestStatus = "declined"
)

// ProviderInfo is the company profile that the calls changing a
// company request return, such as [Client.RenameCancel]. The two
// request records are optional. The spec gives no timestamp format, so
// the records preserve dates as strings.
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
	Cause      string                  `json:"cause"`
	Created    string                  `json:"created"`
	Granted    string                  `json:"granted"`
	ID         string                  `json:"id"`
	Requested  string                  `json:"requested"`
	ResolvedAt string                  `json:"resolvedAt"`
	Status     PermissionRequestStatus `json:"status"`
}

// RenameRequestView describes the latest company name change request.
// Cause may contain an operator's comment or a failure code, see
// [RenameCause].
type RenameRequestView struct {
	Cause      RenameCause  `json:"cause"`
	Created    string       `json:"created"`
	ID         string       `json:"id"`
	Modified   string       `json:"modified"`
	Name       string       `json:"name"`
	OldName    string       `json:"oldName"`
	ResolvedAt string       `json:"resolvedAt"`
	Status     RenameStatus `json:"status"`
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
	return slog.GroupValue(slog.String("status", string(p.Status)))
}

// Format uses the same masked view as [PermissionRequestView.LogValue].
func (p PermissionRequestView) Format(f fmt.State, verb rune) { redact.Format(f, verb, p.LogValue()) }

// LogValue omits names, identifiers and operator comments.
func (r RenameRequestView) LogValue() slog.Value {
	return slog.GroupValue(slog.String("status", string(r.Status)))
}

// Format uses the same masked view as [RenameRequestView.LogValue].
func (r RenameRequestView) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// RenameCancel cancels the company's pending name change while it
// awaits a signature or review. If the bank is still preparing the
// document, it recommends trying again in a second.
//
// The request is sent once, without the client's automatic retries,
// even with monobank.WithUnsafeRetries: if the bank canceled the
// request and only the answer was lost, a retry could report a
// cancellation that worked as a failure. After a timeout or a 5xx the
// request may already be canceled: [Client.GetSettings] shows the state
// of the name change request in [Settings.RenameRequest].
//
// The spec promises renameRequest.status = canceled. An answer with another
// status, or without one (that error wraps monobank.ErrEmptyResponse), is an
// error that says that the change may have been canceled: look at GetSettings
// too. The result is returned beside it. The letter case does not matter. Another
// field of an unexpected JSON type reads as absent.
// https://api.monobank.ua/docs/corporate.html#tag/Korporativne-API:-avtorizaciya-ta-nalashtuvannya-kompaniyi/paths/~1personal~1corp~1rename~1cancel/post
func (c *Client) RenameCancel(ctx context.Context) (*ProviderInfo, error) {
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	req, err := http.NewRequestWithContext(noretry.With(ctx), http.MethodPost, "/personal/corp/rename/cancel", http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out ProviderInfo
	if err := c.do(req, c.authMaker.New(""), lenient.Into(&out).Once(), http.StatusOK); err != nil {
		return nil, err
	}

	const may = "the name change may have been canceled"
	if err := requireRename(seen, &out, may); err != nil {
		return &out, err
	}
	if !out.RenameRequest.Status.is(RenameCanceled) {
		seen.Drop()

		return &out, renameUnknown(jsonfield.Unusable(errors.New("corporate: the renameRequest of the response is not canceled")), may)
	}

	return &out, nil
}

// requireRename returns an error for an answer to a rename call without a
// request or without its status. may says what may have been done.
func requireRename(seen *undocopt.Answer, out *ProviderInfo, may string) error {
	path := "renameRequest"
	if out.RenameRequest != nil && *out.RenameRequest != (RenameRequestView{}) {
		if strings.TrimSpace(string(out.RenameRequest.Status)) != "" {
			return nil
		}
		path = "renameRequest.status"
	}

	return renameUnknown(seen.Missing(path, nofield.Error("corporate: the response has no "+path)), may)
}

func renameUnknown(err error, may string) error {
	return notsent.Openf("%w; %s, look at RenameRequest of GetSettings", err, may)
}
