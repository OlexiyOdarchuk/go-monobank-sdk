package acquiring_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
)

func TestPortalTimestamps(t *testing.T) {
	for _, tc := range []struct {
		name  string
		field string
		parse func(string) (time.Time, error)
	}{
		{"MonoPayKey.ExpiresAtTime", "ExpiresAt", func(s string) (time.Time, error) { return (acquiring.MonoPayKey{ExpiresAt: s}).ExpiresAtTime() }},
		{"MonoPayKeyImportRequest.ExpiresAtTime", "ExpiresAt", func(s string) (time.Time, error) {
			return (acquiring.MonoPayKeyImportRequest{ExpiresAt: s}).ExpiresAtTime()
		}},
		{"POSTransactionCancelStatusResponse.CreateTimeParsed", "CreateTime", func(s string) (time.Time, error) {
			return (acquiring.POSTransactionCancelStatusResponse{CreateTime: s}).CreateTimeParsed()
		}},
		{"POSTransactionCancelStatusResponse.ModifyTimeParsed", "ModifyTime", func(s string) (time.Time, error) {
			return (acquiring.POSTransactionCancelStatusResponse{ModifyTime: s}).ModifyTimeParsed()
		}},
		{"SubscriptionStatusResponse.StartDateTime", "StartDate", func(s string) (time.Time, error) {
			return (acquiring.SubscriptionStatusResponse{StartDate: s}).StartDateTime()
		}},
		{"SubscriptionStatusResponse.EndDateTime", "EndDate", func(s string) (time.Time, error) {
			return (acquiring.SubscriptionStatusResponse{EndDate: s}).EndDateTime()
		}},
		{"SubscriptionStatusResponse.NextChargeDateTime", "NextChargeDate", func(s string) (time.Time, error) {
			return (acquiring.SubscriptionStatusResponse{NextChargeDate: s}).NextChargeDateTime()
		}},
		{"SubscriptionPayment.ChargedAtTime", "ChargedAt", func(s string) (time.Time, error) {
			return (acquiring.SubscriptionPayment{ChargedAt: s}).ChargedAtTime()
		}},
		{"SubscriptionListItem.StartDateTime", "StartDate", func(s string) (time.Time, error) {
			return (acquiring.SubscriptionListItem{StartDate: s}).StartDateTime()
		}},
		{"SubscriptionListItem.CreatedTime", "Created", func(s string) (time.Time, error) { return (acquiring.SubscriptionListItem{Created: s}).CreatedTime() }},
		{"SubscriptionListItem.NextChargeDateTime", "NextChargeDate", func(s string) (time.Time, error) {
			return (acquiring.SubscriptionListItem{NextChargeDate: s}).NextChargeDateTime()
		}},
		{"SubscriptionListItem.EndDateTime", "EndDate", func(s string) (time.Time, error) { return (acquiring.SubscriptionListItem{EndDate: s}).EndDateTime() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, s := range []string{"0002-01-01T00:00:00Z", "2024-06-01T14:15:22Z", "2026-02-02T15:04:05+03:00", "2026-10-01T10:30:00.123456789Z"} {
				got, err := tc.parse(s)
				require.NoError(t, err)
				require.Equal(t, s, got.Format(time.RFC3339Nano))
			}
			for _, s := range []string{"", "invalid", "2024-02-30T10:00:00Z", "2024-06-01T14:15:22",
				// Some servers write year 1 for "no date".
				"0001-01-01T00:00:00Z", "0001-01-01T00:00:00+02:00", "0000-12-31T21:58:00-02:02"} {
				got, err := tc.parse(s)
				require.ErrorContains(t, err, "acquiring: "+tc.field+" ")
				require.True(t, got.IsZero())
				if s != "" {
					require.NotContains(t, err.Error(), s)
				}
			}
		})
	}
}
