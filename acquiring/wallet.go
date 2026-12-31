package acquiring

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/url"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/errcode"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/noretry"
)

// Wallet returns the list of cards stored under the given walletID.
// The published specs do not mark walletId as required and do not say what
// the bank answers without it; the SDK omits an empty one.
//
// Pass the walletId the bank returned in [WalletData] once its status
// is "created", not the one you sent: if the card was already
// tokenized, the bank keeps the walletId of the first token and
// ignores yours (see [SaveCardData.WalletID]).
// https://monobank.ua/api-docs/acquiring/extras/tokens/get--api--merchant--wallet
//
// A slog JSON handler writes this slice as wire JSON. To keep the
// mask, log individual elements or just the count.
//
// A card that is null or has no CardToken or MaskedPan is left out, and the
// others come together with a [monobank.RowError].
func (c *Client) Wallet(ctx context.Context, walletID string) ([]WalletCard, error) {
	q := url.Values{}
	if walletID != "" {
		q.Set("walletId", walletID)
	}
	uri := "/api/merchant/wallet"
	if s := q.Encode(); s != "" {
		uri += "?" + s
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	var out WalletResponse
	asked := askedFor{field: "walletId", id: walletID, rows: "wallet", secret: true}
	_, err = fetch(c, req, asked, func(o object) (*WalletResponse, error) {
		rows, err := o.list("wallet", true)
		if err != nil {
			return nil, err
		}
		// A card has no field that may stand in an error.
		out.Wallet, err = readRows("wallet", "", asked, rows, readWalletCard)

		return &out, err
	}, "wallet")

	return out.Wallet, err
}

// DeleteCard removes a tokenized card from a wallet. Afterwards its
// CardToken becomes invalid for [Client.WalletPayment].
//
// The request is sent once, without the client's automatic retries: if
// the bank removed the card and only the answer was lost, a retry could
// report a deletion that worked as a failure. After a timeout, a 408 or a
// 5xx the card may already be gone; [Client.Wallet] shows whether
// it is.
// https://monobank.ua/api-docs/acquiring/extras/tokens/delete--api--merchant--wallet--card
//
// An empty or blank cardToken returns [ErrEmptyID] before the request.
func (c *Client) DeleteCard(ctx context.Context, cardToken string) error {
	if blankID(cardToken) {
		return emptyID("cardToken")
	}
	q := url.Values{}
	q.Set("cardToken", cardToken)
	uri := "/api/merchant/wallet/card?" + q.Encode()
	req, err := http.NewRequestWithContext(noretry.With(ctx), http.MethodDelete, uri, http.NoBody)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	return c.sendWrite(req, askedFor{field: "cardToken", id: cardToken, secret: true})
}

// checkWalletTokens refuses a token of whitespace only. An empty one is
// left out of the request.
func checkWalletTokens(in *WalletPaymentRequest) error {
	switch {
	case in.CardToken != "" && blankID(in.CardToken):
		return emptyID("CardToken")
	case in.GToken != "" && blankID(in.GToken):
		return emptyID("GToken")
	case in.AToken != "" && blankID(in.AToken):
		return emptyID("AToken")
	}

	return nil
}

// WalletPayment charges a previously tokenized card (CardToken), or a
// raw Google Pay / Apple Pay token (GToken / AToken, per the wallet
// guides). InitiationKind ("merchant" or "client") is required by the
// schema: "merchant" — a merchant-initiated charge the client does not
// confirm (for example, recurring); "client" — the client pays with a
// saved card on demand. PaymentType accepts debit (default) or hold;
// [PaymentVerification] returns [ErrInvalidPaymentType] and nothing is
// sent. A client in [ModeTest] refuses a basket with split lines; see
// [ErrTestMode]. A zero or negative Amount returns [ErrInvalidAmount]
// and nothing is sent.
//
// The limits that the spec states are checked after those three errors, and
// the first fault gives the error, in this order: [ErrDestinationTooLong],
// [ErrCommentTooLong], [ErrTooManyMetadata], [ErrInvalidDiscount], as for
// [Client.CreateInvoice]. After them, a CardToken, GToken or AToken of
// whitespace only returns [ErrEmptyID]; an empty one is left out of the
// request. Last, [ErrInvalidRequest]: exactly one of the three tokens has
// to be set, since with two it is not known which card is charged, and
// Currency and InitiationKind are required. RedirectURL may be empty for "client" too: the
// spec describes it only as the return address after 3DS.
//
// Set the X-Cms / X-Cms-Version headers with [WithCMS] if you build a
// payment module for a CMS.
// https://monobank.ua/api-docs/acquiring/extras/tokens/post--api--merchant--wallet--payment
//
// Check the response Status before TDSUrl; see [PaymentDirectResponse].
//
// The request is sent once, also with [monobank.WithUnsafeRetries].
// After a lost response do not charge again; see "Unknown outcomes" in the
// package documentation.
func (c *Client) WalletPayment(ctx context.Context, in *WalletPaymentRequest) (*WalletPaymentResponse, error) {
	if in == nil {
		return nil, ErrNilRequest
	}
	if err := checkDirectPaymentType(in.PaymentType); err != nil {
		return nil, err
	}
	if err := c.guardSplitLines("WalletPayment", in.MerchantPaymInfo); err != nil {
		return nil, err
	}
	if err := requirePositiveAmount("WalletPaymentRequest.Amount", in.Amount); err != nil {
		return nil, err
	}
	if err := checkOrderData(in.MerchantPaymInfo); err != nil {
		return nil, err
	}
	if err := checkWalletTokens(in); err != nil {
		return nil, err
	}
	if err := checkWalletPayment(in); err != nil {
		return nil, err
	}
	body, err := marshalOrder(in, in.MerchantPaymInfo)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(errcode.Data(noretry.With(ctx)), http.MethodPost,
		"/api/merchant/wallet/payment", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	return readWrite(c, req, new(WalletPaymentResponse), askedFor{}, fieldInvoiceID, fieldStatus)
}
