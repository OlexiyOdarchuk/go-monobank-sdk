package openbanking

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/basecheck"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/readpost"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/reqtext"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/rowerr"
)

// certRequestPath is the test-certificate desk.
const certRequestPath = pathPrefix + "/test-integration/cert-request"

// CertificateStatus is the state of a test-certificate application.
type CertificateStatus string

// Possible CertificateStatus values.
const (
	// CertPending — the application is queued for review.
	CertPending CertificateStatus = "pending"
	// CertApproved — the certificate is issued and present in
	// [CertificateStatusResponse.Certificate].
	CertApproved CertificateStatus = "approved"
	// CertRejected — declined;
	// [CertificateStatusResponse.RejectReason] says why.
	CertRejected CertificateStatus = "rejected"
)

// CertificateRequest applies for a test QWAC. Every field is
// mandatory.
type CertificateRequest struct {
	// Organization is the applicant's legal name (max 500 chars).
	Organization string `json:"organization"`
	// ContactPerson is who to come back to (max 200 chars).
	ContactPerson string `json:"contactPerson"`
	// Phone of the contact person (max 50 chars).
	Phone string `json:"phone"`
	// Email of the contact person (max 200 chars).
	Email string `json:"email"`
	// Description explains the services and the purpose of the
	// integration (max 2000 chars); a human reads it.
	Description string `json:"description"`
	// EDRPOU is the organisation's ЄДРПОУ code (max 10 chars).
	EDRPOU string `json:"edrpou"`
	// CSRPEM is the certificate signing request, PEM-encoded and then
	// base64-encoded. The PEM itself is taken too, and the SDK encodes it.
	// Only a certificate request is accepted: one PEM block of the type
	// CERTIFICATE REQUEST or NEW CERTIFICATE REQUEST that parses. Text around
	// the block is left out. The spec requires the CSR to be signed with
	// ECDSA. Keep the exact string: it is also the lookup key of
	// [Client.TestCertificateStatus].
	CSRPEM string `json:"csrPem"`
}

// CertificateRequestResponse acknowledges a filed application.
type CertificateRequestResponse struct {
	// Status is [CertPending] on a fresh application. The spec does not
	// require it, so it may be empty: the application is filed all the same.
	Status CertificateStatus `json:"status"`
}

// CertificateStatusResponse reports on a filed application and, once
// approved, carries the issued certificate.
type CertificateStatusResponse struct {
	Status CertificateStatus `json:"status"`
	// Certificate is the issued certificate, present only for
	// [CertApproved]. The spec is ambiguous about its encoding: the
	// description says PEM, while the example is the base64 of PEM, as
	// csrPem is. [Client.TestCertificateStatus] accepts both and returns
	// PEM, ready for [MTLSConfig].CertPEM; a value that is neither is
	// returned as received.
	Certificate string `json:"certificate,omitempty"`
	// RejectReason is present only for [CertRejected].
	RejectReason string `json:"rejectReason,omitempty"`
}

func (r *CertificateStatusResponse) lacks() error {
	if r.Status == CertApproved && isBlank(r.Certificate) {
		return rowerr.At(noField("certificate"), "certificate", true)
	}

	return nil
}

// RequestTestCertificate files an application for a test QWAC.
//
// Sandbox only. This is the one pair of operations in the API that
// needs no mTLS — it is how a TPP obtains the certificate in the
// first place — and it lives on [BaseURLSandbox], so use a client of its
// own rather than the mTLS one:
//
//	onboarding := openbanking.NewSandbox()
//	_, err := onboarding.RequestTestCertificate(ctx, &openbanking.CertificateRequest{…})
//
// A client aimed at [BaseURLProduction] is refused with
// [ErrInvalidRequest], nothing sent: the spec has a server of its own for
// these requests.
//
// A 201 means that the application is filed, also without a body. One whose
// body is there and cannot be read is an [AcceptedError]: do not file the
// application again, read [Client.TestCertificateStatus].
//
// An operator reviews the application by hand, so expect
// [CertPending] for a while and poll [Client.TestCertificateStatus].
// The endpoint is rate limited: HTTP 429 (errors.Is against
// [monobank.ErrTooManyRequests]) means back off, not retry.
//
// A field that is blank or longer than its limit in [CertificateRequest],
// counted in characters, is [ErrInvalidRequest], nothing sent; the first
// such field is named. Blank is empty or whitespace only. That whitespace
// counts as empty is the SDK's own rule. A CSRPEM that is not a certificate
// request, or whose key is not ECDSA, which the spec asks for, is refused in
// the same way.
//
// Per the spec the issued test certificate carries the PSD2 roles
// PSP_AI and PSP_PI, is valid for two years, and works against
// [BaseURLStage]. The spec also names a test account:
// UA973220010000026204373247216, currency UAH.
func (c *Client) RequestTestCertificate(
	ctx context.Context, in *CertificateRequest,
) (*CertificateRequestResponse, error) {
	if in == nil {
		return nil, ErrNilRequest
	}
	if err := in.check(); err != nil {
		return nil, err
	}
	csr, err := csrBase64(in.CSRPEM, true)
	if err != nil {
		return nil, err
	}
	sent := *in
	sent.CSRPEM = csr
	body, err := reqtext.Marshal(sent, "openbanking", ErrInvalidRequest)
	if err != nil {
		return nil, err
	}
	ctx = basecheck.With(ctx, notProduction)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, certRequestPath, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	out, err := create[CertificateRequestResponse](c, req, "RequestTestCertificate")
	// The spec requires nothing in this body. The error is compared by itself: one
	// that matches monobank.ErrEmptyResponse may also come from the application's
	// own transport.
	if accepted, ok := err.(*AcceptedError); ok && accepted.Err == errEmptyBody { //nolint:errorlint // as said
		return out, nil
	}

	return out, err
}

// notProduction refuses the production host as the base URL.
func notProduction(base *url.URL) error {
	if strings.EqualFold("https://"+strings.TrimSuffix(base.Hostname(), "."), BaseURLProduction) {
		return refuse("the base URL", "must not be the production one for a test certificate: use NewSandbox")
	}

	return nil
}

// csrBase64 returns csr as the spec asks for it: the base64 of the PEM. csr is
// the PEM or its base64, and one that is already right is returned as it is.
// onlyECDSA refuses one with a key of another algorithm.
func csrBase64(csr string, onlyECDSA bool) (string, error) {
	const begin = "-----BEGIN "
	text, encoded := csr, false
	if !strings.Contains(csr, begin) {
		decoded, err := base64.StdEncoding.DecodeString(csr)
		if err != nil {
			return "", errNotCSR
		}
		text, encoded = string(decoded), true
	}
	// Counted by the marker, because pem.Decode passes over a block that is
	// broken.
	if strings.Count(text, begin) != 1 {
		return "", errNotCSR
	}
	start := strings.Index(text, begin)
	block, rest := pem.Decode([]byte(text[start:]))
	if block == nil || len(block.Headers) != 0 ||
		block.Type != "CERTIFICATE REQUEST" && block.Type != "NEW CERTIFICATE REQUEST" {
		return "", errNotCSR
	}
	request, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil {
		return "", errNotCSR
	}
	if onlyECDSA && request.PublicKeyAlgorithm != x509.ECDSA {
		return "", refuse("csrPem", "must have an ECDSA key")
	}
	switch {
	case start != 0 || !isBlank(string(rest)):
		text = string(pem.EncodeToMemory(block))
	case encoded:
		return csr, nil
	}

	return base64.StdEncoding.EncodeToString([]byte(text)), nil
}

var errNotCSR = refuse("csrPem", "must be one PEM block with a certificate request, or the base64 of it")

// TestCertificateStatus polls a test-certificate application and, on
// [CertApproved], returns the issued certificate.
//
// Sandbox only, and — like [Client.RequestTestCertificate] — served
// from [BaseURLSandbox] without mTLS. The application is identified
// by the very CSR that was submitted, so keep that string around;
// there is no application id. An unknown CSR comes back as HTTP 404
// (errors.Is against [monobank.ErrNotFound]).
//
// The call is a POST that only reads, so it is retried like a read, see
// [monobank.WithRetry]. The CSR is checked and encoded as in
// [CertificateRequest.CSRPEM].
//
// A CSR that is empty or only whitespace is [ErrEmptyID], nothing sent.
// That whitespace counts as empty is the SDK's own rule. The algorithm of the
// key is not checked here.
//
// [CertApproved] without a certificate is an error wrapping
// [monobank.ErrEmptyResponse].
func (c *Client) TestCertificateStatus(ctx context.Context, csrPEM string) (*CertificateStatusResponse, error) {
	if isBlank(csrPEM) {
		return nil, ErrEmptyID
	}
	csr, err := csrBase64(csrPEM, false)
	if err != nil {
		return nil, err
	}
	body, err := reqtext.Marshal(struct {
		CSRPEM string `json:"csrPem"`
	}{CSRPEM: csr}, "openbanking", ErrInvalidRequest)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, certRequestPath+"/status", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	readpost.Mark(req)

	out, err := read[CertificateStatusResponse](c, req, "status")
	if err != nil {
		return nil, err
	}
	out.Certificate = certificatePEM(out.Certificate)

	return out, nil
}

// certificatePEM decodes s if it is the base64 of PEM and returns it
// unchanged otherwise.
func certificatePEM(s string) string {
	if strings.HasPrefix(s, "-----BEGIN") {
		return s
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil {
		return s
	}
	if block, _ := pem.Decode(decoded); block == nil {
		return s
	}

	return string(decoded)
}
