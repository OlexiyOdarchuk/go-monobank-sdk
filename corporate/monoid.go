package corporate

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// MonoIDDocumentType identifies a document returned by monoID.
// The bank can also return an empty string.
type MonoIDDocumentType string

const (
	MonoIDPassport        MonoIDDocumentType = "passport"
	MonoIDForeignPassport MonoIDDocumentType = "zpassport"
	MonoIDCard            MonoIDDocumentType = "idpassport"
	MonoIDResidencePermit MonoIDDocumentType = "ident"
)

// MonoIDGender is empty when the bank does not know the client's gender.
type MonoIDGender string

const (
	MonoIDMan   MonoIDGender = "man"
	MonoIDWoman MonoIDGender = "woman"
)

// MonoIDInfo is the separate client-info response for permission d.
// JSON contains the original personal data. Do not log its encoding.
type MonoIDInfo struct {
	ClientID              string             `json:"clientId,omitempty"` // Only for service keys with payment permission g.
	FirstName             string             `json:"fName"`
	LastName              string             `json:"lName"`
	MiddleName            string             `json:"mName"`
	BirthDay              string             `json:"birthDay"` // DD.MM.YYYY
	Gender                MonoIDGender       `json:"gender"`
	INN                   string             `json:"inn"`
	DocumentType          MonoIDDocumentType `json:"documentType"`
	PassportNumber        string             `json:"passportNumber"`
	PassportSeries        string             `json:"passportSeries"`
	AddressOfBirth        string             `json:"addressOfBirth"` // Reserved, currently empty.
	AddressOfRegistration string             `json:"addressOfRegistration"`
	PhoneNumber           string             `json:"phoneNumber"`
	Email                 string             `json:"email"`
}

// LogValue hides the entire identity, including optional fields.
func (MonoIDInfo) LogValue() slog.Value { return slog.StringValue("***") }

// Format uses the same masked view as [MonoIDInfo.LogValue].
func (v MonoIDInfo) Format(f fmt.State, verb rune) { redact.Format(f, verb, v.LogValue()) }

// MonoID reads identity data for a grant with permission d (auth.PermMonoID).
// A missing or whitespace-only request ID returns [ErrEmptyID] locally.
// The bank approves this permission separately and documents HTTP 500
// when the client has no registered address. For ordinary grants use
// [Client.ClientInfo]. A successful decode alone does not prove permission d.
// https://api.monobank.ua/docs/corporate.html#tag/Korporativne-API:-kliyentski-personalni-dani/paths/~1personal~1client-info/get
func (c *Client) MonoID(ctx context.Context, requestID string) (*MonoIDInfo, error) {
	if strings.TrimSpace(requestID) == "" {
		return nil, fmt.Errorf("%w: requestID", ErrEmptyID)
	}
	var out MonoIDInfo
	if err := c.clientInfo(ctx, requestID, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
