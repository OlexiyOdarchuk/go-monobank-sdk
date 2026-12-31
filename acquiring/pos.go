package acquiring

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/url"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/noretry"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/reqtext"
)

// DefaultPOSLanguage is the Accept-Language sent on
// POST /api/merchant/pos-transaction-cancel when
// [POSTransactionCancelRequest.Language] is empty.
const DefaultPOSLanguage = POSLanguageUkrainian

// Possible values of [POSTransactionCancelRequest.Language].
const (
	POSLanguageUkrainian = "uk"
	POSLanguageEnglish   = "en"
)

// POSTransactionCancelRequest is the body of
// POST /api/merchant/pos-transaction-cancel. RRN is the reference
// retrieval number of the original POS transaction — the only
// identifier this endpoint accepts. Amount is the refund in minor
// units and must not exceed what is left of the transaction after the
// refunds already made against it.
type POSTransactionCancelRequest struct {
	RRN    string `json:"rrn"`
	Amount int64  `json:"amount"`
	// Language goes out as the Accept-Language header, which the docs
	// mark as required: the language of the response,
	// [POSLanguageUkrainian] or [POSLanguageEnglish]; the docs allow no
	// other, and one returns [ErrInvalidRequest] before the request. Empty
	// means [DefaultPOSLanguage]. It is not part of the body.
	Language string `json:"-"`
}

// POSTransactionCancelResponse is the 200 body of
// POST /api/merchant/pos-transaction-cancel: the refund was initiated,
// not completed.
type POSTransactionCancelResponse struct {
	// Status is the status of initiating the refund (the docs' sample
	// sends "ok").
	Status string `json:"status"`
	// TranID identifies the refund transaction. Optional in the docs.
	TranID string `json:"tranId,omitempty"`
}

// POSRefundStatus is the state of a POS refund as reported by
// [Client.POSTransactionCancelStatus].
type POSRefundStatus string

// Possible POSRefundStatus values, as documented. The docs do not say
// which of them are final.
const (
	POSRefundNew        POSRefundStatus = "new"
	POSRefundProcessing POSRefundStatus = "processing"
	POSRefundSuccess    POSRefundStatus = "success"
	POSRefundRejected   POSRefundStatus = "rejected"
	POSRefundReversed   POSRefundStatus = "reversed"
)

// POSTransactionCancelStatusResponse is the response of
// GET /api/merchant/pos-transaction-cancel/status. Every field is
// optional in the docs.
type POSTransactionCancelStatusResponse struct {
	// Amount is the refund in minor units.
	Amount int64 `json:"amount"`
	// CancelRef is the cancel request's id the refund was found by.
	CancelRef string `json:"cancelRef"`
	// CreateTime and ModifyTime are RFC 3339 date-times.
	CreateTime string `json:"createTime"`
	ModifyTime string `json:"modifyTime"`
	// OriginalTranID identifies the transaction being refunded.
	OriginalTranID string `json:"originalTranId"`
	// RRN is the original transaction's RRN, the one sent in the
	// cancel request.
	RRN    string          `json:"rrn"`
	Status POSRefundStatus `json:"status"`
}

// POSTransactionCancel refunds a transaction made on a physical POS
// terminal and discards the response body. Amount is checked as in
// [Client.POSTransactionCancelWithResponse].
//
// A 200 with anything but JSON in it, such as a page of a proxy, is an error
// that says the refund may have been done.
//
// Deprecated: use [Client.POSTransactionCancelWithResponse], which
// returns the documented 200 body (the refund transaction id and the
// initiation status). Like it, this method sends the request once.
func (c *Client) POSTransactionCancel(ctx context.Context, in *POSTransactionCancelRequest) error {
	_, err := c.posTransactionCancel(ctx, in, false)

	return err
}

// POSTransactionCancelWithResponse refunds a transaction made on a
// physical POS terminal, addressing it by the RRN of the original
// operation. A POS sale does not go through [Client.CreateInvoice],
// so it has no invoiceId for [Client.CancelInvoice] to work with.
//
// https://monobank.ua/api-docs/acquiring/methods/pos/post--api--merchant--pos-transaction-cancel
//
// A 200 means the refund was initiated; the final outcome comes later.
// The docs refer to a pos_refund webhook for it but publish no schema
// for that webhook, and offer [Client.POSTransactionCancelStatus] for
// when it was not received.
//
// A 200 with no body at all is a success with an empty response. An answer
// without a status, or with an errCode, an errorCode or an errorDescription,
// gives an error that says the refund may have been done, together with what could be read.
//
// Partial refunds are allowed: Amount must not exceed what remains
// after previous refunds. A zero or negative Amount returns
// [ErrInvalidAmount] and nothing is sent. Documented errors: 400 (invalid parameters,
// the transaction belongs to another merchant, the amount exceeds the
// remainder, or the merchant's balance is insufficient), 404
// ([IsNotFound]: no transaction with this RRN), 429
// ([IsTooManyRequests]).
//
// The request is sent once, also with [monobank.WithUnsafeRetries]:
// it moves money outward, and monobank documents no idempotency key for
// it, so a repeat could refund twice. A retry layer of your own must not
// repeat it either.
//
// After a lost response, check [Client.POSTransactionCancelStatus].
// A missing record alone cannot justify another refund. If you have no
// cancelRef, or it finds nothing, a person checks with the bank before
// another refund.
//
// An empty or blank RRN returns [ErrEmptyID] before the request.
func (c *Client) POSTransactionCancelWithResponse(
	ctx context.Context, in *POSTransactionCancelRequest,
) (*POSTransactionCancelResponse, error) {
	return c.posTransactionCancel(ctx, in, true)
}

func (c *Client) posTransactionCancel(
	ctx context.Context, in *POSTransactionCancelRequest, readBody bool,
) (*POSTransactionCancelResponse, error) {
	if in == nil {
		return nil, ErrNilRequest
	}
	if blankID(in.RRN) {
		return nil, emptyID("RRN")
	}
	if err := requirePositiveAmount("POSTransactionCancelRequest.Amount", in.Amount); err != nil {
		return nil, err
	}
	switch in.Language {
	case "", POSLanguageUkrainian, POSLanguageEnglish:
	default:
		return nil, invalid("POSTransactionCancelRequest.Language must be uk or en")
	}
	body, err := reqtext.Marshal(in, "acquiring", ErrInvalidRequest)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(noretry.With(ctx), http.MethodPost,
		"/api/merchant/pos-transaction-cancel", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	lang := in.Language
	if lang == "" {
		lang = DefaultPOSLanguage
	}
	req.Header.Set("Accept-Language", lang)
	if !readBody {
		// The spec has no RRN in the answer, so there is none to compare: it could
		// be the refund's own.
		return nil, c.sendWrite(req, askedFor{id: in.RRN})
	}
	a, err := c.send(req)
	if err != nil {
		o := beside[POSTransactionCancelResponse](err)
		o.asText("tranId")
		out, _ := decode[POSTransactionCancelResponse](o)
		err = noteRefusal(err, operation(in.RRN))
		if blankID(string(out.Status)) && blankID(out.TranID) {
			return nil, err
		}

		return &out, err
	}
	if a.cut == nil && len(bytes.TrimSpace(a.body)) == 0 {
		// A 200 says that the refund has been started. An error here could
		// make the caller refund twice.
		return &POSTransactionCancelResponse{}, nil
	}
	o, err := parseAnswer[POSTransactionCancelResponse](a.body, a.cut)
	if len(o) == 0 && err != nil {
		report[POSTransactionCancelResponse](a, nil, err)

		return nil, mayBeDone(in.RRN, err)
	}
	o.asText("tranId")
	out, bad := decode[POSTransactionCancelResponse](o)
	if err == nil {
		err = o.need(bad, fieldStatus)
	}
	report(a, &out, err)

	return &out, mayBeDone(in.RRN, err)
}

// POSTransactionCancelStatus returns a refund created by
// [Client.POSTransactionCancelWithResponse], looked up by its
// cancelRef. It searches only this merchant's refunds and only over a
// recent window whose length the docs leave unrendered (the page says
// "за останні PosRefundMaxDays днів"). The docs position it as the way
// to learn the final status when the pos_refund webhook was not
// received.
//
// https://monobank.ua/api-docs/acquiring/methods/pos/get--api--merchant--pos-transaction-cancel--status
//
// The docs do not say where cancelRef comes from: the cancel request
// carries only rrn and amount, and its response only status and
// tranId. Whether tranId is the cancelRef is not stated (the samples
// on the two pages use different values), so verify it against your
// own refunds before relying on it.
//
// A 404 ([IsNotFound]) means no refund with this cancelRef exists for
// this merchant.
//
// Status and Amount may be absent and are then empty. One that is there and
// cannot be read is an error.
//
// An empty or blank cancelRef returns [ErrEmptyID] before the request.
func (c *Client) POSTransactionCancelStatus(ctx context.Context, cancelRef string) (*POSTransactionCancelStatusResponse, error) {
	if blankID(cancelRef) {
		return nil, emptyID("cancelRef")
	}
	q := url.Values{}
	q.Set("cancelRef", cancelRef)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"/api/merchant/pos-transaction-cancel/status?"+q.Encode(), http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	return fetch(c, req, askedFor{field: "cancelRef", id: cancelRef}, func(o object) (*POSTransactionCancelStatusResponse, error) {
		o.asText("cancelRef", "originalTranId", "rrn")
		out, bad := decode[POSTransactionCancelStatusResponse](o)
		// The spec requires no field, but without any of these the answer is
		// not about a refund.
		if err := o.needAny(bad, fieldStatus, "cancelRef", "originalTranId", "rrn", fieldAmount); err != nil {
			return nil, err
		}
		// Left empty, they would say that none came.
		if err := unreadable(bad, fieldStatus, fieldAmount); err != nil {
			return nil, err
		}

		return &out, nil
	})
}
