package corporate

import (
	"bytes"
	"context"
	"fmt"
	"net/http"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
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
// After a timeout or a 5xx the request may already be open. So it may after an
// answer without renameRequest, which is an error wrapping
// monobank.ErrEmptyResponse: [Client.GetSettings] shows the request in
// [Settings.RenameRequest]. Another field of an unexpected JSON type reads as
// absent.
//
// A nil error means only that the bank took the call. The request in the answer can be one
// that was declined, so check
// [RenameRequestView.Status] of the result.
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

	return &out, requireRename(seen, &out, "the name change may have been requested")
}
