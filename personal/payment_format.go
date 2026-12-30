package personal

import (
	"fmt"
	"log/slog"
	"strconv"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// LogValue omits personal and payment details from logs.
func (p PaymentReceiver) LogValue() slog.Value {
	return slog.GroupValue(slog.String("type", string(p.Type)))
}

// Format applies the same masking as LogValue for every verb.
func (p PaymentReceiver) Format(f fmt.State, verb rune) { redact.Format(f, verb, p.LogValue()) }

// LogValue omits personal and payment details from logs.
func (p PaymentCreateRequest) LogValue() slog.Value {
	return slog.GroupValue(slog.String("externalId", redact.ID(p.ExternalID)), slog.Any("receiver", p.Receiver), slog.Bool("callback", p.CallbackURL != ""))
}

// Format applies the same masking as LogValue for every verb.
func (p PaymentCreateRequest) Format(f fmt.State, verb rune) { redact.Format(f, verb, p.LogValue()) }

// LogValue omits personal and payment details from logs.
func (p PaymentPayer) LogValue() slog.Value {
	return slog.GroupValue(slog.String("type", string(p.Type)))
}

// Format applies the same masking as LogValue for every verb.
func (p PaymentPayer) Format(f fmt.State, verb rune) { redact.Format(f, verb, p.LogValue()) }

// LogValue omits personal and payment details from logs.
func (p PaymentReceiverInfo) LogValue() slog.Value {
	return slog.GroupValue(slog.String("maskedName", redact.Secret(p.MaskedName)))
}

// Format applies the same masking as LogValue for every verb.
func (p PaymentReceiverInfo) Format(f fmt.State, verb rune) { redact.Format(f, verb, p.LogValue()) }

// LogValue omits personal and payment details from logs.
func (p PaymentCreateResponse) LogValue() slog.Value {
	return slog.GroupValue(slog.String("paymentId", redact.ID(p.PaymentID)), slog.String("status", string(p.Status)))
}

// Format applies the same masking as LogValue for every verb.
func (p PaymentCreateResponse) Format(f fmt.State, verb rune) { redact.Format(f, verb, p.LogValue()) }

// LogValue omits personal and payment details from logs.
func (p PaymentLeg) LogValue() slog.Value {
	return slog.GroupValue(slog.String("status", string(p.Status)))
}

// Format applies the same masking as LogValue for every verb.
func (p PaymentLeg) Format(f fmt.State, verb rune) { redact.Format(f, verb, p.LogValue()) }

// LogValue implements [slog.LogValuer] for the slice: slog does not
// reach through a slice to the element's LogValuer. The legs are a group
// keyed by index, as in [bank.Accounts.LogValue].
func (ls PaymentLegs) LogValue() slog.Value {
	attrs := make([]slog.Attr, len(ls))
	for i := range ls {
		attrs[i] = slog.Attr{Key: strconv.Itoa(i), Value: ls[i].LogValue()}
	}

	return slog.GroupValue(attrs...)
}

// Format prints, for every verb, the masked views of the elements: [a b].
func (ls PaymentLegs) Format(f fmt.State, verb rune) { redact.FormatList(f, verb, ls) }

// LogValue omits personal and payment details from logs.
func (p PaymentStatusReceiver) LogValue() slog.Value {
	return slog.GroupValue(slog.String("type", string(p.Type)))
}

// Format applies the same masking as LogValue for every verb.
func (p PaymentStatusReceiver) Format(f fmt.State, verb rune) { redact.Format(f, verb, p.LogValue()) }

// LogValue omits personal and payment details from logs.
func (p PaymentStatus) LogValue() slog.Value {
	return slog.GroupValue(slog.String("paymentId", redact.ID(p.PaymentID)), slog.String("status", string(p.Status)), slog.Int("legs", len(p.Legs)))
}

// Format applies the same masking as LogValue for every verb.
func (p PaymentStatus) Format(f fmt.State, verb rune) { redact.Format(f, verb, p.LogValue()) }
