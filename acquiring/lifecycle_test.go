package acquiring_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
)

func TestClassifySubscription(t *testing.T) {
	cancelled := &acquiring.SubscriptionStatusResponse{Status: acquiring.SubscriptionCancelled}
	assert.Equal(t, acquiring.HealthCancelled, acquiring.ClassifySubscription(cancelled))

	walletDead := &acquiring.SubscriptionStatusResponse{
		Status:     acquiring.SubscriptionActive,
		WalletData: acquiring.SubscriptionWalletData{Status: acquiring.WalletFailed},
	}
	assert.Equal(t, acquiring.HealthWalletDead, acquiring.ClassifySubscription(walletDead))

	active := &acquiring.SubscriptionStatusResponse{
		Status:     acquiring.SubscriptionActive,
		WalletData: acquiring.SubscriptionWalletData{Status: acquiring.WalletCreated},
	}
	assert.Equal(t, acquiring.HealthAwaitingFirstPayment, acquiring.ClassifySubscription(active))
	active.Summary.TotalPaid = -1
	assert.Equal(t, acquiring.HealthAwaitingFirstPayment, acquiring.ClassifySubscription(active))
	active.Summary.TotalPaid = 1
	assert.Equal(t, acquiring.HealthActive, acquiring.ClassifySubscription(active))

	assert.Equal(t, acquiring.HealthUnknown, acquiring.ClassifySubscription(nil))
}

func TestClassifySubscription_cancelledBeatsWallet(t *testing.T) {
	// Скасування має пріоритет навіть якщо токен теж failed.
	st := &acquiring.SubscriptionStatusResponse{
		Status:     acquiring.SubscriptionCancelled,
		WalletData: acquiring.SubscriptionWalletData{Status: acquiring.WalletFailed},
	}
	assert.Equal(t, acquiring.HealthCancelled, acquiring.ClassifySubscription(st))
}

func TestClassifyCharge(t *testing.T) {
	// Wallet failed домінує над статусом платежу.
	assert.Equal(t, acquiring.HealthWalletDead,
		acquiring.ClassifyCharge(acquiring.SubscriptionPaymentFailed, acquiring.WalletFailed))

	// Платіж не пройшов, але токен живий -> тимчасово, дати grace.
	assert.Equal(t, acquiring.HealthChargeFailed,
		acquiring.ClassifyCharge(acquiring.SubscriptionPaymentFailed, acquiring.WalletCreated))

	assert.Equal(t, acquiring.HealthActive,
		acquiring.ClassifyCharge(acquiring.SubscriptionPaymentSuccess, ""))
	assert.Equal(t, acquiring.HealthActive,
		acquiring.ClassifyCharge(acquiring.SubscriptionPaymentNew, ""))
}

func TestSubscriptionHealth_decisions(t *testing.T) {
	assert.True(t, acquiring.HealthChargeFailed.GraceEligible())
	assert.False(t, acquiring.HealthUnknown.GraceEligible())
	assert.False(t, acquiring.HealthCancelled.GraceEligible())
	assert.False(t, acquiring.HealthWalletDead.GraceEligible())
	assert.False(t, acquiring.HealthUnknown.Terminal())
	assert.False(t, acquiring.HealthActive.Terminal())
	assert.False(t, acquiring.HealthActive.GraceEligible())

	assert.True(t, acquiring.HealthCancelled.Terminal())
	assert.True(t, acquiring.HealthWalletDead.Terminal())
	assert.False(t, acquiring.HealthChargeFailed.Terminal())

	// Grace-логіка: не відрізаємо доступ доки стан відновлюваний.
	assert.True(t, acquiring.HealthActive.RetainAccess())
	assert.True(t, acquiring.HealthChargeFailed.RetainAccess())
	assert.True(t, acquiring.HealthUnknown.RetainAccess())
	assert.False(t, acquiring.HealthCancelled.RetainAccess())
	assert.False(t, acquiring.HealthWalletDead.RetainAccess())
}

func TestFirstPayment(t *testing.T) {
	type health = acquiring.SubscriptionHealth
	const (
		active  = acquiring.HealthActive
		waiting = acquiring.HealthAwaitingFirstPayment
		dead    = acquiring.HealthWalletDead
	)
	for _, tc := range []struct {
		payment                   acquiring.SubscriptionPaymentStatus
		first, paid, failedWallet health
	}{
		{acquiring.SubscriptionPaymentSuccess, active, active, active},
		{acquiring.SubscriptionPaymentFailed, waiting, acquiring.HealthChargeFailed, dead},
		{acquiring.SubscriptionPaymentNew, waiting, active, dead},
		{"future", waiting, acquiring.HealthUnknown, dead},
	} {
		for _, wallet := range []acquiring.WalletStatus{acquiring.WalletCreated, acquiring.WalletFailed} {
			first, paid := tc.first, tc.paid
			if wallet == acquiring.WalletFailed {
				first, paid = tc.failedWallet, tc.failedWallet
			}
			assert.Equal(t, first, acquiring.ClassifyChargeWithPaid(tc.payment, wallet, 0))
			assert.Equal(t, first, acquiring.ClassifyChargeWithPaid(tc.payment, wallet, -1))
			assert.Equal(t, paid, acquiring.ClassifyChargeWithPaid(tc.payment, wallet, 1))
			assert.Equal(t, paid, acquiring.ClassifyCharge(tc.payment, wallet))
		}
	}
	assert.Equal(t, "awaiting_first_payment", string(waiting))
	assert.False(t, waiting.RetainAccess())
	assert.False(t, waiting.Terminal())
	assert.False(t, waiting.GraceEligible())
	assert.Equal(t, acquiring.HealthUnknown, acquiring.ClassifySubscription(&acquiring.SubscriptionStatusResponse{Status: "future"}))
}
