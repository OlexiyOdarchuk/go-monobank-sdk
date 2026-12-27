package acquiring_test

import (
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestPortalTimestamps(t *testing.T) {
	for _, tc := range []struct {
		name  string
		parse func(string) (time.Time, error)
	}{
		{"MonoPayKey.ExpiresAtTime", func(s string) (time.Time, error) { return (acquiring.MonoPayKey{ExpiresAt: s}).ExpiresAtTime() }},
		{"MonoPayKeyImportRequest.ExpiresAtTime", func(s string) (time.Time, error) {
			return (acquiring.MonoPayKeyImportRequest{ExpiresAt: s}).ExpiresAtTime()
		}},
		{"POSTransactionCancelStatusResponse.CreateTimeParsed", func(s string) (time.Time, error) {
			return (acquiring.POSTransactionCancelStatusResponse{CreateTime: s}).CreateTimeParsed()
		}},
		{"POSTransactionCancelStatusResponse.ModifyTimeParsed", func(s string) (time.Time, error) {
			return (acquiring.POSTransactionCancelStatusResponse{ModifyTime: s}).ModifyTimeParsed()
		}},
		{"SubscriptionStatusResponse.StartDateTime", func(s string) (time.Time, error) {
			return (acquiring.SubscriptionStatusResponse{StartDate: s}).StartDateTime()
		}},
		{"SubscriptionStatusResponse.EndDateTime", func(s string) (time.Time, error) {
			return (acquiring.SubscriptionStatusResponse{EndDate: s}).EndDateTime()
		}},
		{"SubscriptionStatusResponse.NextChargeDateTime", func(s string) (time.Time, error) {
			return (acquiring.SubscriptionStatusResponse{NextChargeDate: s}).NextChargeDateTime()
		}},
		{"SubscriptionPayment.ChargedAtTime", func(s string) (time.Time, error) {
			return (acquiring.SubscriptionPayment{ChargedAt: s}).ChargedAtTime()
		}},
		{"SubscriptionListItem.StartDateTime", func(s string) (time.Time, error) {
			return (acquiring.SubscriptionListItem{StartDate: s}).StartDateTime()
		}},
		{"SubscriptionListItem.CreatedTime", func(s string) (time.Time, error) { return (acquiring.SubscriptionListItem{Created: s}).CreatedTime() }},
		{"SubscriptionListItem.NextChargeDateTime", func(s string) (time.Time, error) {
			return (acquiring.SubscriptionListItem{NextChargeDate: s}).NextChargeDateTime()
		}},
		{"SubscriptionListItem.EndDateTime", func(s string) (time.Time, error) { return (acquiring.SubscriptionListItem{EndDate: s}).EndDateTime() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, s := range []string{"2024-06-01T14:15:22Z", "2026-02-02T15:04:05+03:00", "2026-10-01T10:30:00.123456789Z"} {
				got, err := tc.parse(s)
				require.NoError(t, err)
				require.Equal(t, s, got.Format(time.RFC3339Nano))
			}
			for _, s := range []string{"", "invalid", "2024-02-30T10:00:00Z"} {
				got, err := tc.parse(s)
				require.Error(t, err)
				require.True(t, got.IsZero())
				if s != "" {
					require.NotContains(t, err.Error(), s)
				}
			}
		})
	}
}
