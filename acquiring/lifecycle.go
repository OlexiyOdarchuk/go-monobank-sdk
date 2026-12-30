package acquiring

// SubscriptionHealth is a coarse, action-oriented classification of a
// subscription's state, distilled from the raw status/wallet/charge
// enums. It exists to drive grace logic: a single failed charge on an
// otherwise active subscription is recoverable and should NOT revoke
// access immediately, whereas a dead card token or a cancellation is
// terminal for the current billing relationship.
type SubscriptionHealth string

// Possible [SubscriptionHealth] values.
const (
	// HealthAwaitingFirstPayment means no charge has succeeded yet.
	// Wait for payment before granting access.
	HealthAwaitingFirstPayment SubscriptionHealth = "awaiting_first_payment"

	// HealthActive means the charge succeeded or an existing paying
	// subscriber can keep access while a charge is pending.
	HealthActive SubscriptionHealth = "active"

	// HealthChargeFailed: the subscription is still active but a charge
	// failed for a transient reason (insufficient funds, issuer
	// decline). Mono does not document whether or when a failed charge
	// is retried. Keep access during a grace window only for
	// a subscriber who has paid at least once.
	HealthChargeFailed SubscriptionHealth = "charge_failed"

	// HealthWalletDead: walletData.status is [WalletFailed], which the
	// docs describe only as "the card could not be tokenized". They do
	// not say whether further charges are attempted, and no
	// subscription endpoint re-binds a card — creating a new
	// subscription is the only documented way to attach one. The SDK
	// treats this state as terminal; confirm with
	// [Client.SubscriptionStatus] before acting on it. Then cancel this
	// subscription ([Client.SubscriptionEdit] with [SubscriptionCancel])
	// and check that its Status is [SubscriptionCancelled] before you ask
	// the customer for a new one, so that they are not charged twice.
	HealthWalletDead SubscriptionHealth = "wallet_dead"

	// HealthCancelled: the subscription is cancelled. Terminal — revoke
	// access once the already-paid period elapses. The API does not
	// return that date after cancellation; use the NextChargeDate you
	// stored right after the last successful charge. Without it, count
	// Interval from ChargedAt of the latest [SubscriptionPaymentSuccess].
	// The docs do not state the order of the charges, and a page holds
	// 20 by default: read every page with
	// [Client.SubscriptionPaymentsAll] and compare ChargedAt. A charge of
	// any other status paid for nothing. If you refunded that charge, its
	// period is no longer paid.
	HealthCancelled SubscriptionHealth = "cancelled"

	// HealthUnknown: not enough signal to classify (nil input, unknown
	// enum). Treat conservatively — do not revoke on this alone.
	HealthUnknown SubscriptionHealth = "unknown"
)

// GraceEligible reports whether the state is a transient failure that
// warrants keeping access during a retry/grace window rather than
// revoking immediately. True only for [HealthChargeFailed].
func (h SubscriptionHealth) GraceEligible() bool { return h == HealthChargeFailed }

// Terminal reports whether the SDK treats the state as ending the
// billing relationship — [HealthCancelled] (cancelled) or
// [HealthWalletDead] (the card token failed; see its note on what
// the docs do and do not say).
func (h SubscriptionHealth) Terminal() bool {
	return h == HealthCancelled || h == HealthWalletDead
}

// RetainAccess reports whether a subscriber who has paid at least once
// should keep access. It knows only the state, not the dates: for
// [HealthCancelled] and [HealthWalletDead] it returns false at once, even
// if the period already paid for is not over. Before revoking, check that
// the paid period has ended; see [HealthCancelled] for how to find its
// end. An unknown state alone does not revoke access. Never grant initial
// access on a pending or failed charge.
func (h SubscriptionHealth) RetainAccess() bool {
	return h != HealthAwaitingFirstPayment && !h.Terminal()
}

// ClassifySubscription maps a [SubscriptionStatusResponse] (from
// [Client.SubscriptionStatus], typically fetched when the StatusURL
// callback fires) to a [SubscriptionHealth]. Precedence, most-terminal first:
//
//	cancelled               → HealthCancelled
//	wallet token failed     → HealthWalletDead
//	active, no payment yet  → HealthAwaitingFirstPayment
//	active, paid previously → HealthActive
//	anything else / nil     → HealthUnknown
//
// "No payment yet" is Summary.TotalPaid of zero or less. A response
// without summary decodes to 0 paid, so an active subscription in it is
// [HealthAwaitingFirstPayment].
//
// Summary.TotalFailed is cumulative and does not identify the most
// recent charge. Use [ClassifyChargeWithPaid] for individual charges.
func ClassifySubscription(st *SubscriptionStatusResponse) SubscriptionHealth {
	if st == nil {
		return HealthUnknown
	}
	if st.Status == SubscriptionCancelled {
		return HealthCancelled
	}
	if st.WalletData.Status == WalletFailed {
		return HealthWalletDead
	}
	if st.Status == SubscriptionActive {
		if st.Summary.TotalPaid <= 0 {
			return HealthAwaitingFirstPayment
		}
		return HealthActive
	}
	return HealthUnknown
}

// ClassifyCharge classifies a charge without payment history. A success
// takes precedence over a failed wallet. Only use this for subscribers
// known to have paid. For initial access use [ClassifyChargeWithPaid].
//
//	charge success, any wallet → HealthActive
//	otherwise, wallet failed   → HealthWalletDead
//	charge failed              → HealthChargeFailed (grace)
//	charge new                 → HealthActive
//	anything else              → HealthUnknown
//
// walletStatus may be "" when it is not at hand — the classification
// then falls back to the payment status alone.
func ClassifyCharge(payment SubscriptionPaymentStatus, walletStatus WalletStatus) SubscriptionHealth {
	return classifyCharge(payment, walletStatus, false)
}

// ClassifyChargeWithPaid uses Summary.TotalPaid from the subscription
// status. Success pays for this period even if the card cannot be used
// again. Otherwise a failed wallet is terminal, and a subscriber with no
// successful payment must wait before receiving access or grace.
//
//	charge success, any wallet            → HealthActive
//	otherwise, wallet failed              → HealthWalletDead
//	0 paid: charge failed, new or unknown → HealthAwaitingFirstPayment
//	1 or more paid: charge failed         → HealthChargeFailed (grace)
//	1 or more paid: charge new            → HealthActive
//	1 or more paid: anything else         → HealthUnknown
//
// A totalPaid of zero or less means none paid. A status response without
// summary decodes to 0 paid, so a charge that is not a success is then
// [HealthAwaitingFirstPayment] unless the wallet failed. walletStatus may
// be "" when it is not at hand.
//
// When [Client.SubscriptionPayments] returns no charges, first try an
// earlier DateFrom. Then pass "" as payment: with totalPaid of 1 or more
// the result is [HealthUnknown], which does not revoke access, or
// [HealthWalletDead]. totalPaid counts every charge ever made, so it does
// not show that the current period is paid.
//
// This function does not see a cancellation: check
// [SubscriptionStatusResponse].Status for [SubscriptionCancelled] first.
func ClassifyChargeWithPaid(payment SubscriptionPaymentStatus, walletStatus WalletStatus, totalPaid int) SubscriptionHealth {
	return classifyCharge(payment, walletStatus, totalPaid <= 0)
}

func classifyCharge(payment SubscriptionPaymentStatus, walletStatus WalletStatus, awaitingFirst bool) SubscriptionHealth {
	switch {
	case payment == SubscriptionPaymentSuccess:
		return HealthActive
	case walletStatus == WalletFailed:
		return HealthWalletDead
	case awaitingFirst:
		return HealthAwaitingFirstPayment
	case payment == SubscriptionPaymentFailed:
		return HealthChargeFailed
	case payment == SubscriptionPaymentNew:
		return HealthActive
	default:
		return HealthUnknown
	}
}
