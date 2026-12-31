package bank

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/errcode"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/keyfetch"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/nofield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
)

// Client is a wrapper around the base [monobank.Client] that exposes
// two public (unauthorized) endpoints: currency rates and the server
// key for webhook verification. Typically a caller creates one
// [Client] per application and shares it between Rates calls and as
// a KeyProvider for [webhook.Handler].
type Client struct {
	c monobank.Client
}

// New returns a [Client] for the unauthorized endpoints. Options
// (HTTP client, retry policy, base URL for tests) are forwarded to
// the base [monobank.New].
//
//	cli := bank.New()
//	rates, err := cli.Rates(ctx)
func New(opts ...monobank.Option) *Client {
	c := &Client{c: monobank.New(opts...)}
	undocopt.Install(&c.c, undocumented)

	return c
}

// Close releases the client's background resources (see
// [monobank.Client.Close]).
func (c *Client) Close() error { return c.c.Close() }

// Rates fetches the current exchange-rate table from /bank/currency.
// Per the spec the data "кешується та оновлюється не частіше 1 разу на
// 5 хвилин", so cache the result for at least 5 minutes: fetching more
// often returns the same table and invites 429. The corporate spec
// describes the same endpoint with a limit of 1 request per minute from
// one IP address. An answer of null instead of the table is an error
// wrapping [monobank.ErrEmptyResponse]. A row that is no object, or whose
// currency code cannot be read, is left out, and a [monobank.RowError] comes
// beside the others.
// Docs: https://api.monobank.ua/docs/#operation/getCurrency
func (c *Client) Rates(ctx context.Context) (Rates, error) {
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/bank/currency", http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out ratesAnswer
	if err := c.do(req, &out, http.StatusOK); err != nil {
		return nil, err
	}
	// null leaves out nil, [] does not. Here and not in Rates: that type
	// also decodes what callers store.
	if out.rows == nil {
		return nil, nofield.Error("bank: the rates are null, not a list")
	}

	return out.rows, seen.Rows(out.lostRows())
}

// ServerKey fetches the bank's current public key from /bank/sync.
// It is used to verify the signature of incoming webhooks. Cache the
// result and refetch only when an incoming X-Key-Id stops matching
// [ServerKey.ID]. [webhook.Handler] does this automatically.
// Docs: https://api.monobank.ua/docs/#operation/getServerKey
func (c *Client) ServerKey(ctx context.Context) (*ServerKey, error) {
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "/bank/sync", http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	keyfetch.Bind(req)
	var raw bankSyncResponse
	if err := c.do(req, lenient.Into(&raw, "serverKeyId", "serverPubKey"), http.StatusOK); err != nil {
		return nil, err
	}
	key, err := raw.asServerKey()
	switch {
	case raw.ServerPubKey == "":
		return nil, seen.Missing("serverPubKey", err)
	case strings.TrimSpace(raw.ServerKeyID) == "":
		return nil, seen.Missing("serverKeyId", err)
	case err != nil:
		seen.Drop()

		return nil, err
	}

	return key, nil
}

// do is [monobank.Client.Do] of this package: an errCode, an errorCode or an
// errorDescription in the answer is an error whatever stands beside it, see
// package errcode.
func (c *Client) do(req *http.Request, v any, statuses ...int) error {
	*req = *req.WithContext(errcode.Strict(req.Context()))

	return c.c.Do(req, v, statuses...)
}
