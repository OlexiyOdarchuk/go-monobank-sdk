package acquiring

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/noretry"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/reqtext"
)

// MonoPayKey is the merchant's public key used to sign requests to
// the monopay widget (a different flow from /api/merchant/pubkey,
// which returns the bank's key for verifying webhooks).
type MonoPayKey struct {
	KeyID     string `json:"keyId"`
	KeyValue  string `json:"keyValue,omitempty"`
	KeyName   string `json:"keyName,omitempty"`
	ExpiresAt string `json:"expiresAt,omitempty"`
}

// MonoPayKeyImportRequest is the body of
// POST /api/merchant/monopay/pubkey-import. KeyValue is a
// base64-encoded PEM containing a public key in the x.509
// SubjectPublicKeyInfo format.
type MonoPayKeyImportRequest struct {
	KeyValue  string `json:"keyValue"`
	KeyName   string `json:"keyName,omitempty"`
	ExpiresAt string `json:"expiresAt,omitempty"`
}

// MonoPayKeyImportResponse wraps the import result.
type MonoPayKeyImportResponse struct {
	Result struct {
		KeyID string `json:"keyId"`
	} `json:"result"`
}

// check needs the id that the call returns.
func (r *MonoPayKeyImportResponse) check() error {
	if blankID(r.Result.KeyID) {
		return incomplete("the answer has no result.keyId").at("result.keyId", true)
	}

	return nil
}

// MonoPayKeyDeleteRequest is the body of
// POST /api/merchant/monopay/pubkey-delete.
type MonoPayKeyDeleteRequest struct {
	KeyID string `json:"keyId"`
}

// MonoPayKeyListResponse is the response of
// GET /api/merchant/monopay/pubkey-list.
type MonoPayKeyListResponse struct {
	Result []MonoPayKey `json:"result"`
}

// MonoPayKeyImport imports the merchant's public key used to sign
// requests to the monopay widget. A blank KeyValue returns
// [ErrInvalidRequest] before the request.
//
// The request is sent once, also with [monobank.WithUnsafeRetries]: a
// repeat could add the key a second time. After a lost response look for
// the key in [Client.MonoPayKeyList].
//
// An answer with an errCode, an errorCode or an errorDescription is an error,
// and so is one that broke off. If the keyId came all the same, it is returned
// with the error: the key may have been added.
func (c *Client) MonoPayKeyImport(ctx context.Context, in *MonoPayKeyImportRequest) (string, error) {
	if in == nil {
		return "", ErrNilRequest
	}
	if strings.TrimSpace(in.KeyValue) == "" {
		return "", invalid("MonoPayKeyImportRequest.KeyValue is required")
	}
	body, err := reqtext.Marshal(in, "acquiring", ErrInvalidRequest)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(noretry.With(ctx), http.MethodPost,
		"/api/merchant/monopay/pubkey-import", bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("create request: %w", err)
	}
	out, err := readWrite(c, req, new(MonoPayKeyImportResponse), askedFor{}, "result")
	if err != nil {
		if out == nil || blankID(out.Result.KeyID) {
			return "", err
		}

		return out.Result.KeyID, err
	}

	return out.Result.KeyID, nil
}

// MonoPayKeyDelete removes a previously imported key by its keyId.
//
// The request is sent once, also with [monobank.WithUnsafeRetries]: a
// repeat could report a deletion that worked as a failure. After a lost
// response [Client.MonoPayKeyList] shows whether the key is still there.
//
// An empty or blank keyID returns [ErrEmptyID] before the request.
func (c *Client) MonoPayKeyDelete(ctx context.Context, keyID string) error {
	if blankID(keyID) {
		return emptyID("keyID")
	}
	body, err := reqtext.Marshal(MonoPayKeyDeleteRequest{KeyID: keyID}, "acquiring", ErrInvalidRequest)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(noretry.With(ctx), http.MethodPost,
		"/api/merchant/monopay/pubkey-delete", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	// A list in result is not looked at: it may be the keys that are left.
	return c.sendWrite(req, askedFor{field: "keyId", id: keyID, part: "result"})
}

// MonoPayKeyList returns every imported merchant key.
//
// A slog JSON handler writes this slice as wire JSON. To keep the
// mask, log individual elements or just the count.
func (c *Client) MonoPayKeyList(ctx context.Context) ([]MonoPayKey, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"/api/merchant/monopay/pubkey-list", http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	return readList(c, req, askedFor{}, "result", true, func(rows []MonoPayKey) *MonoPayKeyListResponse { return &MonoPayKeyListResponse{Result: rows} })
}
