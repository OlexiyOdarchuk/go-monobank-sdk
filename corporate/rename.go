package corporate

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/jsonfield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/nofield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/noretry"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/reqtext"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
)

// Rename requests a new company name (up to 200 characters). The
// current name stays in effect until the owner signs in the app and
// the bank approves the request. Use [Client.RenameCancel] to cancel.
// An empty or blank name and one over 200 characters return
// [ErrInvalidCompanyName], and nothing is sent. The bank answers 400 for
// a name that is already taken or equal to the current one, a
// request that is already open, or a rename that is not available.
//
// The request is sent once, without the client's automatic retries,
// even with monobank.WithUnsafeRetries: if the bank opened the request
// and only the answer was lost, a retry would be refused with 400 as a
// second open request and report work that was done as a failure.
// After a timeout or a 5xx the request may already be open:
// [Client.GetSettings] shows it in [Settings.RenameRequest].
//
// The spec promises the company with an open renameRequest, so other answers
// are errors, with the result beside them:
//   - renameRequest, its status or its name is missing, or the name is another
//     one, spaces aside: it may be an older request. The error wraps
//     monobank.ErrEmptyResponse and says that the change may have been requested,
//     so look at GetSettings.
//   - The status is [RenameDeclined], [RenameSignRejected], [RenameCanceled],
//     [RenameExpired] or [RenameFailed], in any letter case. The error names it,
//     and [RenameRequestView.Cause] of the result may say why.
//
// Read [RenameRequestView.Status] after a nil error too: it is normally
// [RenameWaitSign] or [RenameReview], but [RenameApproved] and a status that the
// SDK does not know are no errors either, and the latter may be a refusal.
// Another field of an unexpected JSON type reads as absent.
// https://api.monobank.ua/docs/corporate.html#tag/Korporativne-API:-avtorizaciya-ta-nalashtuvannya-kompaniyi/paths/~1personal~1corp~1rename/post
func (c *Client) Rename(ctx context.Context, name string) (*ProviderInfo, error) {
	if err := checkCompanyName(name); err != nil {
		return nil, err
	}
	body, err := reqtext.Marshal(struct {
		Name string `json:"name"`
	}{name}, "corporate", ErrInvalidCompanyName)
	if err != nil {
		return nil, err
	}
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	req, err := http.NewRequestWithContext(noretry.With(ctx), http.MethodPost, "/personal/corp/rename", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out ProviderInfo
	if err := c.do(req, c.authMaker.New(""), lenient.Into(&out).Once(), http.StatusOK); err != nil {
		return nil, err
	}

	const may = "the name change may have been requested"
	if err := requireRename(seen, &out, may); err != nil {
		return &out, err
	}
	// The name comes before the status: the refusal of an older request says
	// nothing of this one. The bank may tidy up spaces.
	got, asked := strings.Fields(out.RenameRequest.Name), strings.Fields(name)
	if len(got) == 0 {
		return &out, renameUnknown(seen.Missing("renameRequest.name",
			nofield.Error("corporate: the response has no renameRequest.name")), may)
	}
	if !slices.Equal(got, asked) {
		seen.Drop()

		return &out, renameUnknown(nofield.Error("corporate: the renameRequest of the response has another name"), may)
	}
	for _, refused := range []RenameStatus{RenameDeclined, RenameSignRejected, RenameCanceled, RenameExpired, RenameFailed} {
		if out.RenameRequest.Status.is(refused) {
			seen.Drop()

			return &out, jsonfield.Unusable(fmt.Errorf(
				"corporate: the response has a renameRequest with the status %s, not an open one", refused))
		}
	}

	return &out, nil
}
