package acquiring

import (
	"fmt"
	"time"
)

// Parse on demand so an unfamiliar date never prevents decoding a response.
func parseTimestamp(field, value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, fmt.Errorf("acquiring: %s is empty", field)
	}
	t, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}, fmt.Errorf("acquiring: %s is not an RFC 3339 timestamp", field)
	}
	if noDate(t) {
		return time.Time{}, fmt.Errorf("acquiring: %s is in year 1, which is no date", field)
	}
	return t, nil
}

// noDate reports whether t stands for "no date": some servers write year 1 for
// that. In a zone west of UTC it is year 0.
func noDate(t time.Time) bool { return t.Year() <= 1 }

// ExpiresAtTime parses ExpiresAt as RFC 3339 (portal example 2026-02-02T15:04:05+03:00).
// An empty or malformed value, one without a zone offset and one in year 1,
// which is no date, return an error.
func (v MonoPayKey) ExpiresAtTime() (time.Time, error) {
	return parseTimestamp("ExpiresAt", v.ExpiresAt)
}

// ExpiresAtTime parses ExpiresAt as RFC 3339 (portal example 2026-02-02T15:04:05+03:00).
// An empty or malformed value, one without a zone offset and one in year 1,
// which is no date, return an error.
func (v MonoPayKeyImportRequest) ExpiresAtTime() (time.Time, error) {
	return parseTimestamp("ExpiresAt", v.ExpiresAt)
}

// CreateTimeParsed parses CreateTime as RFC 3339 (portal example 2026-10-01T10:30:00Z).
// An empty or malformed value, one without a zone offset and one in year 1,
// which is no date, return an error.
func (v POSTransactionCancelStatusResponse) CreateTimeParsed() (time.Time, error) {
	return parseTimestamp("CreateTime", v.CreateTime)
}

// ModifyTimeParsed parses ModifyTime as RFC 3339 (portal example 2026-10-01T11:30:00Z).
// An empty or malformed value, one without a zone offset and one in year 1,
// which is no date, return an error.
func (v POSTransactionCancelStatusResponse) ModifyTimeParsed() (time.Time, error) {
	return parseTimestamp("ModifyTime", v.ModifyTime)
}

// StartDateTime parses StartDate as RFC 3339 (portal example 2024-06-01T14:15:22Z).
// An empty or malformed value, one without a zone offset and one in year 1,
// which is no date, return an error.
func (v SubscriptionStatusResponse) StartDateTime() (time.Time, error) {
	return parseTimestamp("StartDate", v.StartDate)
}

// EndDateTime parses EndDate as RFC 3339 (portal example 2024-06-20T09:30:15Z).
// An empty or malformed value, one without a zone offset and one in year 1,
// which is no date, return an error.
func (v SubscriptionStatusResponse) EndDateTime() (time.Time, error) {
	return parseTimestamp("EndDate", v.EndDate)
}

// NextChargeDateTime parses NextChargeDate as RFC 3339 (portal example 2024-07-01T14:15:22Z).
// An empty or malformed value, one without a zone offset and one in year 1,
// which is no date, return an error.
func (v SubscriptionStatusResponse) NextChargeDateTime() (time.Time, error) {
	return parseTimestamp("NextChargeDate", v.NextChargeDate)
}

// ChargedAtTime parses ChargedAt as RFC 3339 (portal example 2024-06-01T14:15:22Z).
// An empty or malformed value, one without a zone offset and one in year 1,
// which is no date, return an error.
func (v SubscriptionPayment) ChargedAtTime() (time.Time, error) {
	return parseTimestamp("ChargedAt", v.ChargedAt)
}

// StartDateTime parses StartDate as RFC 3339 (portal example 2024-06-01T14:15:22Z).
// An empty or malformed value, one without a zone offset and one in year 1,
// which is no date, return an error.
func (v SubscriptionListItem) StartDateTime() (time.Time, error) {
	return parseTimestamp("StartDate", v.StartDate)
}

// CreatedTime parses Created as RFC 3339 (portal example 2024-05-30T12:10:05Z).
// An empty or malformed value, one without a zone offset and one in year 1,
// which is no date, return an error.
func (v SubscriptionListItem) CreatedTime() (time.Time, error) {
	return parseTimestamp("Created", v.Created)
}

// NextChargeDateTime parses NextChargeDate as RFC 3339 (portal example 2024-07-01T14:15:22Z).
// An empty or malformed value, one without a zone offset and one in year 1,
// which is no date, return an error.
func (v SubscriptionListItem) NextChargeDateTime() (time.Time, error) {
	return parseTimestamp("NextChargeDate", v.NextChargeDate)
}

// EndDateTime parses EndDate as RFC 3339 (portal example 2024-09-01T14:15:22Z).
// An empty or malformed value, one without a zone offset and one in year 1,
// which is no date, return an error.
func (v SubscriptionListItem) EndDateTime() (time.Time, error) {
	return parseTimestamp("EndDate", v.EndDate)
}
