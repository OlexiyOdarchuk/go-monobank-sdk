package corporate

import (
	"fmt"
	"log/slog"
	"strconv"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// monoKEP signers and registration applicants are people, so the types
// that carry their names, tax numbers, phones and e-mails implement
// [slog.LogValuer] and [fmt.Formatter] with the same masked view.
// slog does not consult the LogValue of a nested field, so the types
// that hold documents mask themselves as a whole too.
//
// Their JSON is the wire format and is not masked.

// LogValue implements [slog.LogValuer]. The tax number, the company
// code and the certificate serial identify the signer and are hidden;
// the name and the company are masked; the signature is logged as its
// length, which its format sets and not the signer, and which shows an
// empty or a cut one.
func (s Signer) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("name", redact.Name(s.Name)),
		slog.String("tin", redact.ID(s.TIN)),
		slog.String("certSerial", redact.Secret(s.CertSerial)),
		slog.Int("signatureLen", len(s.Signature)),
		slog.String("date", s.Date),
		slog.String("edrpou", redact.ID(s.EDRPOU)),
		slog.String("company", redact.Name(s.Company)),
		slog.Bool("postSet", s.Post != ""),
	)
}

// Format prints, for every verb, the masked view that
// [Signer.LogValue] gives slog.
func (s Signer) Format(f fmt.State, verb rune) { redact.Format(f, verb, s.LogValue()) }

// listValue renders a list of n masked values as a group keyed by
// index ("0", "1", ...). slog has no list kind, and the JSON handler
// writes a []slog.Value as [{}], because slog.Value has no exported
// fields. Like any empty group, an empty list is left out of the record.
func listValue(n int, at func(i int) slog.Value) slog.Value {
	attrs := make([]slog.Attr, n)
	for i := range attrs {
		attrs[i] = slog.Attr{Key: strconv.Itoa(i), Value: at(i)}
	}

	return slog.GroupValue(attrs...)
}

// LogValue implements [slog.LogValuer]. A document name often carries
// the name of a party, and a link can carry an access token in its
// path, so both are masked.
func (d Document) LogValue() slog.Value {
	signers := listValue(len(d.Signers), func(i int) slog.Value { return d.Signers[i].LogValue() })

	return slog.GroupValue(
		slog.String("name", redact.Name(d.Name)),
		slog.String("hash", d.Hash),
		slog.String("hashType", string(d.HashType)),
		slog.String("type", d.Type),
		slog.String("link", redact.URL(d.Link)),
		slog.String("status", string(d.Status)),
		slog.Attr{Key: "signers", Value: signers},
	)
}

// Format prints, for every verb, the masked view that
// [Document.LogValue] gives slog.
func (d Document) Format(f fmt.State, verb rune) { redact.Format(f, verb, d.LogValue()) }

func documentsValue(docs []Document) slog.Value {
	return listValue(len(docs), func(i int) slog.Value { return docs[i].LogValue() })
}

// LogValue implements [slog.LogValuer].
func (r SignatureCreateRequest) LogValue() slog.Value {
	attrs := []slog.Attr{{Key: "documents", Value: documentsValue(r.Documents)}}
	if r.OneSigner != nil {
		attrs = append(attrs, slog.Bool("oneSigner", *r.OneSigner))
	}

	return slog.GroupValue(append(attrs,
		slog.String("callbackUrl", redact.URL(r.CallbackURL)),
		slog.String("redirectUrl", redact.URL(r.RedirectURL)),
	)...)
}

// Format prints, for every verb, the masked view that
// [SignatureCreateRequest.LogValue] gives slog.
func (r SignatureCreateRequest) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer]. The request identifier is
// hidden; the documents are masked as in [Document.LogValue].
func (r SignatureStatusResponse) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("requestId", redact.Secret(r.RequestID)),
		slog.Attr{Key: "documents", Value: documentsValue(r.Documents)},
	)
}

// Format prints, for every verb, the masked view that
// [SignatureStatusResponse.LogValue] gives slog.
func (r SignatureStatusResponse) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer]. The request identifier is
// hidden and the link keeps only its scheme and host (only the scheme,
// if it is not a web address).
func (r SignatureCreateResponse) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("requestId", redact.Secret(r.RequestID)),
		slog.String("deeplink", redact.URL(r.Deeplink)),
	)
}

// Format prints, for every verb, the masked view that
// [SignatureCreateResponse.LogValue] gives slog.
func (r SignatureCreateResponse) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }

// LogValue implements [slog.LogValuer]. The name keeps its first letter,
// like the contact person's: the applicant can be a sole proprietor,
// whose registered name is a person's, and [Settings] and
// [RenameRequestView] do not show it either. The phone and the e-mail are
// hidden; the public key and the logo are logged as their length.
func (r RegistrationRequest) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Int("pubkeyBytes", len(r.Pubkey)),
		slog.String("name", redact.Name(r.Name)),
		slog.Bool("descriptionSet", r.Description != ""),
		slog.String("contactPerson", redact.Name(r.ContactPerson)),
		slog.String("phone", redact.Phone(r.Phone)),
		slog.String("email", redact.Email(r.Email)),
		slog.Int("logoBytes", len(r.Logo)),
	)
}

// Format prints, for every verb, the masked view that
// [RegistrationRequest.LogValue] gives slog.
func (r RegistrationRequest) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }
