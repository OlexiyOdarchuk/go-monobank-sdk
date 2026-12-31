package openbanking

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/url"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/noretry"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/reqtext"
)

// consentsPath is the collection every consent operation hangs off.
const consentsPath = pathPrefix + "/v2/consents/account-access"

// CreateConsentRequest asks the PSU for access to a named set of
// accounts. Every field is mandatory.
type CreateConsentRequest struct {
	// Access lists the accounts and the rights wanted on each.
	Access AccountAccess `json:"access"`
	// ConsentType must be [ConsentDetailed]; the API accepts no
	// other value on creation.
	ConsentType ConsentType `json:"consentType"`
	// RecurringIndicator distinguishes a standing consent, reusable
	// until ValidTo, from a one-shot one.
	RecurringIndicator bool `json:"recurringIndicator"`
	// ValidTo is the last day the consent may be used.
	ValidTo Date `json:"validTo"`
	// FrequencyPerDay is the number of account-information calls per
	// day the TPP commits to, at least 1. The spec does not say how the bank
	// reacts once the budget is spent — see the package doc.
	FrequencyPerDay int `json:"frequencyPerDay"`
}

// ConsentLinks is the _links object of a freshly created consent.
type ConsentLinks struct {
	// StartAuthorisation is the URL behind
	// [Client.StartConsentAuthorisation]; it is informational, the
	// SDK builds the path itself.
	StartAuthorisation *Href `json:"startAuthorisation,omitempty"`
}

// CreateConsentResponse is the body of a successful
// [Client.CreateConsent].
type CreateConsentResponse struct {
	// ConsentID feeds [AccountOptions.ConsentID] once the consent
	// reaches [ConsentValid].
	ConsentID     string        `json:"consentId"`
	ConsentStatus ConsentStatus `json:"consentStatus"`
	Links         ConsentLinks  `json:"_links,omitzero"`
	// Location is the URI of the new consent, from the Location header. It
	// is not part of the body, so it is not in the JSON either.
	Location string `json:"-"`
}

// AuthorisationLinks is the _links object of a started
// authorisation, for both consents and payments.
type AuthorisationLinks struct {
	// SCARedirect is where the PSU must be sent. For a payment
	// authorisation the spec states it appears only under the
	// [SCARedirect] approach — a legal entity authorises in its own
	// app and gets no link. For a consent authorisation the spec
	// gives no such rule, so check for nil instead of inferring the
	// approach from it.
	SCARedirect *Href `json:"scaRedirect,omitempty"`
	// SCAStatus is the polling URL for the authorisation status. The
	// consent flow does not return it; the payment flow does.
	SCAStatus *Href `json:"scaStatus,omitempty"`
}

// StartAuthorisationResponse is the body returned when an
// authorisation process is started, for both consents and payments.
type StartAuthorisationResponse struct {
	AuthorisationID string             `json:"authorisationId"`
	SCAStatus       SCAStatus          `json:"scaStatus"`
	Links           AuthorisationLinks `json:"_links,omitzero"`
	// SCAApproach is the approach the bank chose, from the
	// ASPSP-SCA-Approach header; empty when there is none. This and Location
	// are not part of the body, so they are not in the JSON either.
	SCAApproach SCAApproach `json:"-"`
	// Location is the URI of the authorisation, from the Location header.
	// The spec lists it for a payment only.
	Location string `json:"-"`
}

// Consent is the stored state of an account-access consent.
type Consent struct {
	Access             AccountAccess `json:"access"`
	ConsentType        ConsentType   `json:"consentType"`
	RecurringIndicator bool          `json:"recurringIndicator"`
	ValidTo            Date          `json:"validTo"`
	FrequencyPerDay    int           `json:"frequencyPerDay"`
	ConsentStatus      ConsentStatus `json:"consentStatus"`
}

// ConsentStatusResponse is the lightweight status-only projection of
// a consent.
type ConsentStatusResponse struct {
	ConsentStatus ConsentStatus `json:"consentStatus"`
}

// CreateConsent registers an account-access consent and returns its
// id. The consent starts as [ConsentReceived] and is useless until
// the PSU authorises it — continue with
// [Client.StartConsentAuthorisation].
//
// The request is sent once, also with [monobank.WithUnsafeRetries]: a second
// consent may replace the first ([ConsentReplacedByTPP]). After a timeout or
// a 5xx the consent may be registered.
//
// After a 201 whose answer cannot be used or has an errCode, an errorCode or an
// errorDescription the error is an [AcceptedError],
// and the result has what could be read. Do not repeat the call then. When the
// result has no ConsentID, for example because the answer broke off, the
// consent id is only in the body, [AcceptedError.Body].
//
// opts.PSU.IPAddress is mandatory. Identify the customer through
// PSU.ID/IDType for a natural person or sole proprietor, and through
// PSU.CorporateID/CorporateIDType for a legal entity.
//
// Refused with [ErrInvalidRequest], nothing sent, in the order of the
// fields of the body, then the redirect address and the PSU:
//   - an account currency that is neither empty nor three capital letters,
//     and an IBAN that is not empty and does not match
//     [A-Z]{2}[0-9]{2}[a-zA-Z0-9]{1,30}, so one with spaces too;
//   - Rights without an element or with a value other than the
//     [AccessRight] constants;
//   - a ConsentType other than [ConsentDetailed] and a ValidTo that is not
//     set;
//   - a FrequencyPerDay below 1;
//   - an [InitiationOptions.TPPRedirectURI] that is not an absolute URI, and
//     a [PSU] with an address that is not IPv4 or an identifier that is not
//     an IBAN.
//
// Two of these are the SDK's own rules, for fields the spec requires and
// gives no minimum. A FrequencyPerDay of 0 is a field that was forgotten.
// Rights that are nil would go out as null and Rights that are empty as [];
// both ask for no access, so they get the same error.
//
// What else the spec does not limit is left to the bank: an Access without
// accounts and an account without an IBAN.
func (c *Client) CreateConsent(
	ctx context.Context, in *CreateConsentRequest, opts InitiationOptions,
) (*CreateConsentResponse, error) {
	if in == nil {
		return nil, ErrNilRequest
	}
	if opts.PSU.IPAddress == "" {
		return nil, ErrMissingPSUIPAddress
	}
	if err := in.check(); err != nil {
		return nil, err
	}
	opts, err := opts.check()
	if err != nil {
		return nil, err
	}
	body, err := reqtext.Marshal(in, "openbanking", ErrInvalidRequest)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(noretry.With(ctx), http.MethodPost, consentsPath, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	opts.PSU.apply(req.Header)
	setIfNotEmpty(req.Header, HeaderTPPRedirectURI, opts.TPPRedirectURI)

	out, err := create[createConsentWire](c, req, "CreateConsent", "consentId")

	return out.response(), err
}

// StartConsentAuthorisation opens the SCA process for a consent. The
// PSU then has to confirm it. When Links.SCARedirect is present, send
// them there; the spec defines only that link in the 201 response and
// gives no rule for when it is present (the "REDIRECT only" rule is
// stated for payment authorisation, not here).
//
// The request is sent once, also with [monobank.WithUnsafeRetries]:
// a repeat could start a second process. After a timeout or a 5xx the
// process may be started: read [Client.ConsentStatus].
//
// After a 201 whose answer cannot be used or has an errCode, an errorCode or an
// errorDescription the error is an [AcceptedError],
// and the result has what could be read. Do not repeat the call then. A
// scaRedirect link without an address is such an answer.
//
// Track the outcome with [Client.ConsentStatus] — the consent becomes
// usable at [ConsentValid].
func (c *Client) StartConsentAuthorisation(ctx context.Context, consentID string) (*StartAuthorisationResponse, error) {
	if badID(consentID) {
		return nil, ErrEmptyID
	}
	uri := consentsPath + "/" + url.PathEscape(consentID) + "/authorisations"
	req, err := http.NewRequestWithContext(noretry.With(ctx), http.MethodPost, uri, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	out, err := create[startAuthorisationWire](c, req, "StartConsentAuthorisation", "authorisationId", "scaStatus")

	return out.response(), err
}

// Consent reads back the full consent: the accounts and rights it
// covers, its validity and its current status. An answer without one of the
// fields of [Consent], all of which the spec requires, is an error wrapping
// [monobank.ErrEmptyResponse].
func (c *Client) Consent(ctx context.Context, consentID string) (*Consent, error) {
	if badID(consentID) {
		return nil, ErrEmptyID
	}
	uri := consentsPath + "/" + url.PathEscape(consentID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	return read[Consent](c, req, "access", "consentType", "recurringIndicator", "validTo", "frequencyPerDay", "consentStatus")
}

// ConsentStatus reads only the status of a consent. Prefer it to
// [Client.Consent] when polling an authorisation: the payload is a
// single field. The spec does not say which calls count against the
// consent's frequencyPerDay, so poll with a backoff rather than in a
// tight loop.
func (c *Client) ConsentStatus(ctx context.Context, consentID string) (*ConsentStatusResponse, error) {
	if badID(consentID) {
		return nil, ErrEmptyID
	}
	uri := consentsPath + "/" + url.PathEscape(consentID) + "/status"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	return read[ConsentStatusResponse](c, req, "consentStatus")
}

// RevokeConsent withdraws a consent. Call it when the customer
// unsubscribes — leaving a live consent behind is what turns into a
// data-protection complaint. The bank answers 204 with no body and
// the spec does not name the state the consent lands in;
// [ConsentTerminatedByTPP] is the plausible one, so read it back with
// [Client.ConsentStatus] if you need certainty.
//
// By default the request is repeated after a 5xx but 501 and 505, and after
// an attempt that got no answer ([monobank.WithRetry]). The first attempt may revoke the
// consent all the same, and the repeated one then gets a 4xx for a consent
// that is already revoked. So when a repeated attempt ends in a 4xx,
// RevokeConsent reads [Client.ConsentStatus]: [ConsentTerminatedByTPP] is
// success, any other status returns the bank's 4xx, and a failed read
// returns an error wrapping [ErrOutcomeUnknown], the 4xx
// [monobank.APIError] and the read's error. An id set with
// [ContextWithRequestID] goes with the DELETE; the read has its own. A 404
// of that read, after a 404 with an empty body or a JSON object too, is
// success. A 4xx is returned as it is on the first attempt and after
// attempts refused with 429. After any other error, a timeout or a 5xx
// included, the consent may or may not have been revoked: read its status
// before acting.
func (c *Client) RevokeConsent(ctx context.Context, consentID string) error {
	if badID(consentID) {
		return ErrEmptyID
	}
	uri := consentsPath + "/" + url.PathEscape(consentID)
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, uri, http.NoBody)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}

	return c.remove(req, func(ctx context.Context) (bool, error) {
		st, err := c.ConsentStatus(ctx, consentID)
		if err != nil {
			return false, err
		}

		return st.ConsentStatus == ConsentTerminatedByTPP, nil
	})
}
