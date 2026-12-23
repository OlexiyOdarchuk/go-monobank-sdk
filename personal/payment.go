package personal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

// ErrInvalidPaymentAmount means the amount is below 100 kopiykas or
// a currency other than UAH was specified. No request was sent.
var ErrInvalidPaymentAmount = errors.New("personal: payment requires at least 100 kopiykas in UAH")

// PaymentReceiverType identifies the recipient details to send.
type PaymentReceiverType string

const (
	PaymentReceiverIBAN  PaymentReceiverType = "iban"
	PaymentReceiverCard  PaymentReceiverType = "card"
	PaymentReceiverPhone PaymentReceiverType = "phone"
)

// PaymentReceiver is the destination of a personal payment. Supply only
// the details for Type. Name and Code are optional for an IBAN destination
// and must match the company's records if supplied.
type PaymentReceiver struct {
	Type  PaymentReceiverType `json:"type"`
	IBAN  string              `json:"iban,omitempty"`
	Name  string              `json:"name,omitempty"`
	Code  string              `json:"code,omitempty"`
	Card  string              `json:"card,omitempty"`
	Phone string              `json:"phone,omitempty"`
}

// PaymentCreateRequest asks the bank to send a confirmation prompt.
// The bank rejects reuse of ExternalID by the same client for 24 hours.
// Purpose is required and must have 3 to 420 characters.
type PaymentCreateRequest struct {
	ExternalID string          `json:"externalId"`
	Receiver   PaymentReceiver `json:"receiver"`
	Amount     money.Money     `json:"amount"`
	// Currency defaults to Amount.Code, then to the bank's default UAH.
	Currency currency.Code `json:"ccy,omitempty"`
	Purpose  string        `json:"purpose"`
	// CallbackURL receives the final PaymentStatus as a POST. When omitted,
	// the bank uses the token's webhook if configured.
	CallbackURL string `json:"callbackUrl,omitempty"`
}

// PaymentState is a payment's status. A bank may add new states.
type PaymentState string

const (
	PaymentAwaitingConfirmation PaymentState = "awaiting_confirmation"
	PaymentConfirmed            PaymentState = "confirmed"
	PaymentProcessing           PaymentState = "processing"
	PaymentSuccess              PaymentState = "success"
	PaymentPartiallyCompleted   PaymentState = "partially_completed"
	PaymentFailed               PaymentState = "failed"
	PaymentDeclined             PaymentState = "declined"
	PaymentExpired              PaymentState = "expired"
	PaymentCancelled            PaymentState = "cancelled"
)

// PaymentCardType identifies the payer's card in the creation response.
type PaymentCardType string

const (
	PaymentCardIron     PaymentCardType = "iron"
	PaymentCardPlatinum PaymentCardType = "platinum"
	PaymentCardPersonal PaymentCardType = "personal"
	PaymentCardOther    PaymentCardType = "other"
)

// PaymentPayer describes the card selected by the bank.
type PaymentPayer struct {
	MaskedPAN string          `json:"maskedPan"`
	Type      PaymentCardType `json:"type"`
}

// PaymentReceiverInfo is the recipient as shown on creation.
type PaymentReceiverInfo struct {
	MaskedName string `json:"maskedName"`
}

// PaymentCreateResponse describes a payment awaiting confirmation.
// ExpiresAt is the deadline for the client to confirm it in the app.
type PaymentCreateResponse struct {
	PaymentID string              `json:"paymentId"`
	Status    PaymentState        `json:"status"`
	ExpiresAt time.Time           `json:"expiresAt"`
	Payer     PaymentPayer        `json:"payer"`
	Receiver  PaymentReceiverInfo `json:"receiver"`
}

// PaymentLegState is the state of one card debit.
type PaymentLegState string

const (
	PaymentLegPlanned    PaymentLegState = "planned"
	PaymentLegProcessing PaymentLegState = "processing"
	PaymentLegSuccess    PaymentLegState = "success"
	PaymentLegFailed     PaymentLegState = "failed"
)

// PaymentLeg is the part of the payment charged to one card.
type PaymentLeg struct {
	MaskedPAN string          `json:"maskedPan"`
	Amount    money.Money     `json:"amount"`
	Status    PaymentLegState `json:"status"`
}

// PaymentLegs is a slice of [PaymentLeg].
type PaymentLegs []PaymentLeg

// PaymentStatusReceiver is the recipient in a payment status or callback.
type PaymentStatusReceiver struct {
	Type       PaymentReceiverType `json:"type"`
	Masked     string              `json:"masked"`
	MaskedName string              `json:"maskedName"`
}

// PaymentStatus is returned by [Client.PaymentStatus] and [Client.CancelPayment].
// It is also the body of a final payment callback.
type PaymentStatus struct {
	PaymentID  string                `json:"paymentId"`
	ExternalID string                `json:"externalId"`
	Status     PaymentState          `json:"status"`
	Amount     money.Money           `json:"amount"`
	Currency   currency.Code         `json:"ccy"`
	Purpose    string                `json:"purpose"`
	Receiver   PaymentStatusReceiver `json:"receiver"`
	Legs       PaymentLegs           `json:"legs"`
	ExpiresAt  time.Time             `json:"expiresAt"`
	Modified   time.Time             `json:"modified"`
}

// UnmarshalJSON applies the payment currency to every card debit too.
func (p *PaymentStatus) UnmarshalJSON(data []byte) error {
	type wire PaymentStatus
	var v wire
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	v.Amount.Code = v.Currency
	for i := range v.Legs {
		v.Legs[i].Amount.Code = v.Currency
	}
	*p = PaymentStatus(v)
	return nil
}

// CreatePayment asks the bank to create a payment and prompt the client
// for confirmation. Enable payments for the token at https://api.monobank.ua/
// first. Creation does not mean the money has been transferred.
// [ErrInvalidPaymentAmount] is returned locally. The bank validates
// the recipient, purpose and external ID.
// https://api.monobank.ua/docs/index.html#tag/Platezhi-kliyenta/paths/~1personal~1payment~1create/post
func (c *Client) CreatePayment(ctx context.Context, p PaymentCreateRequest) (*PaymentCreateResponse, error) {
	if p.Currency == 0 {
		p.Currency = p.Amount.Code
	}
	if p.Amount.Minor < 100 || (p.Currency != 0 && p.Currency != currency.UAH) || (p.Amount.Code != 0 && p.Amount.Code != p.Currency) {
		return nil, ErrInvalidPaymentAmount
	}
	var out PaymentCreateResponse
	if err := c.postPayment(ctx, "/personal/payment/create", p, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// PaymentStatus reads a payment created by this client. The bank returns
// HTTP 400 for an unknown payment ID or one belonging to another client.
// https://api.monobank.ua/docs/index.html#tag/Platezhi-kliyenta/paths/~1personal~1payment~1status/post
func (c *Client) PaymentStatus(ctx context.Context, paymentID string) (*PaymentStatus, error) {
	return c.paymentByID(ctx, "/personal/payment/status", paymentID)
}

// CancelPayment cancels a payment still awaiting confirmation. The bank
// returns its updated status. A prompt already sent may remain in the app.
// https://api.monobank.ua/docs/index.html#tag/Platezhi-kliyenta/paths/~1personal~1payment~1cancel/post
func (c *Client) CancelPayment(ctx context.Context, paymentID string) (*PaymentStatus, error) {
	return c.paymentByID(ctx, "/personal/payment/cancel", paymentID)
}

func (c *Client) paymentByID(ctx context.Context, path, id string) (*PaymentStatus, error) {
	var out PaymentStatus
	if err := c.postPayment(ctx, path, map[string]string{"paymentId": id}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) postPayment(ctx context.Context, path string, in, out any) error {
	data, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("marshal payment: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, path, bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("create payment request: %w", err)
	}
	return c.c.Do(req, out, http.StatusOK)
}
