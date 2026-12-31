package corporate

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
)

// ErrNoMonoIDData is returned by [Client.MonoID] when the bank answered 200
// but every field that the spec marks "Лише monoID" (monoID only) is absent,
// empty or blank. These are all fields of [MonoIDInfo] except ClientID, which
// other grants can return too. The spec does not return these fields without
// permission d, so check the scope of the grant: whether it was requested
// with auth.PermMonoID. The data of any other grant is read by
// [Client.ClientInfo].
var ErrNoMonoIDData = errors.New("corporate: response has no monoID data, check that the grant has permission d")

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
//
// The spec gives inn as text. [Client.MonoID] also takes a JSON number, which
// cannot have leading zeros: an INN with fewer than 10 digits has lost them.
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

// monoIDWire is the JSON of a [MonoIDInfo]. A type of its own, because an
// UnmarshalJSON of the public one would be promoted into structs that embed
// it.
type monoIDWire struct {
	MonoIDInfo
	// Shallower than MonoIDInfo.INN, so encoding/json fills this one.
	INN textOrNumber `json:"inn"`
}

func (w monoIDWire) info() MonoIDInfo {
	w.MonoIDInfo.INN = string(w.INN)

	return w.MonoIDInfo
}

func (w monoIDWire) LogValue() slog.Value { return w.info().LogValue() }

func (w monoIDWire) Format(f fmt.State, verb rune) { redact.Format(f, verb, w.LogValue()) }

// empty reports whether every monoID field is blank. ClientID does not count.
func (v MonoIDInfo) empty() bool {
	return strings.TrimSpace(v.FirstName+v.LastName+v.MiddleName+v.BirthDay+string(v.Gender)+v.INN+
		string(v.DocumentType)+v.PassportNumber+v.PassportSeries+v.AddressOfBirth+v.AddressOfRegistration+
		v.PhoneNumber+v.Email) == ""
}

// LogValue hides the entire identity, including optional fields.
func (MonoIDInfo) LogValue() slog.Value { return slog.StringValue("***") }

// Format uses the same masked view as [MonoIDInfo.LogValue].
func (v MonoIDInfo) Format(f fmt.State, verb rune) { redact.Format(f, verb, v.LogValue()) }

// MonoID reads identity data for a grant with permission d (auth.PermMonoID).
// A request ID that is empty, blank, or has spaces at its ends or a control
// character returns [ErrEmptyID] locally.
// The bank approves this permission separately. For ordinary grants use
// [Client.ClientInfo]: here their response is [ErrNoMonoIDData].
//
// The spec documents HTTP 500 when the client has no registered address.
// The default retry policy cannot tell it from a temporary failure and
// repeats the request, as for a 5xx but 501 and 505 on a GET, before the
// [github.com/OlexiyOdarchuk/go-monobank-sdk/v2.APIError] is returned.
//
// https://api.monobank.ua/docs/corporate.html#tag/Korporativne-API:-kliyentski-personalni-dani/paths/~1personal~1client-info/get
func (c *Client) MonoID(ctx context.Context, requestID string) (*MonoIDInfo, error) {
	var wire monoIDWire
	ctx, seen := undocopt.Watch(ctx)
	defer seen.Done()
	if err := c.clientInfo(ctx, requestID, &wire); err != nil {
		return nil, err
	}
	out := wire.info()
	if out.empty() {
		seen.Drop()

		return nil, ErrNoMonoIDData
	}
	return &out, nil
}
