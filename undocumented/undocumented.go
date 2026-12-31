// Package undocumented sets how the SDK handles monobank API behaviour
// that the SDK does not describe: an enum value it does not know, a body
// that does not decode into its model, a status or an error body the
// spec does not list, a field the model does not have.
//
// For each such behaviour the SDK logs one warn per process, at level
// Warn, with a link to a prefilled issue. The link and the warn are
// built in the process. A report holds names and JSON types only, never a
// value from a request or a response; the one exception is an unknown enum
// value that is a plain short word, which the local link and warn show, and
// which is never sent. An unknown gender or kind of identity document is not
// shown either.
//
// Nothing is sent unless the application asks for it with
// [Config].Autoreport.
//
// The webhook handlers of webhook, acquiring, corporate
// (BankRequestHandler), installment and business make reports, and only of a
// delivery whose signature they verified. The clients of all packages make
// them of the answer to the last attempt of a call, after the call's hooks. A
// report changes neither the result of the call nor its error. An answer that
// the call cannot use and that has an errCode, an errorCode or an
// errorDescription is not reported: the code says why. Public jars have no
// published spec, so package jar reports no status and no error body.
//
// A webhook event whose currency number is no currency code gives no report;
// the clients do report such a number in an answer.
//
// An answer without a field that the call needs gives the warn only: a report
// has no form for it, so it is not sent and [Config].OnReport does not get it.
//
// A field the model does not have breaks nothing, so by default the SDK does
// not look for one. With [Config].OnReport or [Config].Autoreport it looks in
// the first successful answer of an endpoint, or event of a webhook, and then at
// most once an hour. The report gives the place and the JSON type; the name may
// itself be data, and no report, link or warn shows it. A field that is null in
// the whole body does not count, nor do the keys of a map.
package undocumented

import (
	"fmt"
	"log/slog"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
)

// Configure sets how the SDK handles undocumented API behaviour, for the
// whole process. Call it from main, once, before clients are used.
// Autoreport is the application's consent, so a library that imports
// this SDK must not call Configure.
//
// Configure is safe to call from several goroutines. A later call
// replaces the whole configuration, and a field left zero goes back to
// its default; the warns already given are not given again. Without
// Configure the SDK only logs the warn and sends nothing.
func Configure(c Config) {
	s := &undoc.Settings{Autoreport: c.Autoreport, Logger: c.Logger}
	if f := c.OnReport; f != nil {
		s.OnReport = func(r *undoc.Report) { f(wrap(r)) }
	}
	undoc.Configure(s)
}

// Config is the process-wide configuration that [Configure] sets.
type Config struct {
	// Autoreport is the application's consent to send each report (names
	// and JSON types only, no values; [Report.JSON] is the exact payload) to
	// https://monobank.ishawyha.dev/report/v1, the server of the SDK's
	// maintainer, not of the bank. The server stores the report, and once an
	// hour it opens public issues from the stored reports, at most five new
	// ones a day, or updates those there are. An issue counts the days on
	// which the behaviour was seen, not the reports. Off by default.
	//
	// A report is sent once per process, in the background, at most two at a
	// time and 20 an hour, each within 5 seconds. A report over a limit is
	// dropped, and may go when the SDK sees the behaviour again. The call
	// that saw it does not wait and is not changed. A failed send is not
	// repeated and is logged at level Debug only. The request goes through
	// an HTTP client of its own, with the proxy of the environment, and
	// identifies itself by the SDK's name and version. Like any request, it
	// shows the server the program's IP address.
	//
	// Withdrawing it with another [Configure] stops a send that has not
	// started.
	//
	// Not sent, and the warn then says why: a report from a test binary,
	// from a program that go run started or that is built for a debugger or
	// with a sanitizer, with an SDK version that is not a release (a
	// commit, a pre-release or a replaced module), of a client with a base
	// URL that the application set, even the same one, or with a changed HTTP
	// client, of a webhook receiver whose keys do not come from the SDK's own
	// client, of a webhook of business or a callback of installment, or with a
	// part the server does not know, such as an endpoint that is not in its
	// list. Production Open Banking needs a client certificate, so its HTTP
	// client is always a changed one and its reports are never sent; the warn
	// and OnReport work.
	//
	// The application gives the secrets that business and installment check,
	// so such an event may be its own and not the bank's. The warn and
	// OnReport stay.
	Autoreport bool
	// OnReport, when set, gets every report, for applications that collect
	// reports themselves, with or without Autoreport and also when the
	// report is not sent. The warn about a field that did not come is not a
	// report. OnReport is called once per report and process, in a
	// background goroutine and under the same limits: while it runs it holds
	// one of the two places, and reports are dropped while both are busy, so
	// keep it quick. If it panics, the SDK logs the panic's type at Warn and
	// goes on.
	OnReport func(Report)
	// Logger receives the warn and any message about the reports where
	// the code that noticed the behaviour has no logger of its own.
	// Nil: slog.Default(), read when the warn is logged. The warn is
	// logged once per report: for a webhook on a goroutine of its own, so
	// that a slow logger does not hold up the answer to the bank, and
	// otherwise synchronously, on the goroutine of the SDK call that saw the
	// behaviour. If the logger panics, the SDK stops
	// looking for undocumented behaviour for the rest of the process;
	// nothing else changes, and the call returns as it would have.
	Logger *slog.Logger
}

// Kind is the kind of an undocumented behaviour.
type Kind string

// The kinds of undocumented behaviour.
const (
	// UnknownValue is a value of an enum the SDK does not know.
	UnknownValue Kind = "unknown-value"
	// Unparsed is a body that does not decode into the SDK's model.
	Unparsed Kind = "unparsed"
	// UnexpectedStatus is a status, or an error body, the spec does not
	// list.
	UnexpectedStatus Kind = "unexpected-status"
	// NewField is a field the SDK's model does not have. It is looked for only
	// with [Config].OnReport or [Config].Autoreport.
	NewField Kind = "new-field"
)

// Report is one undocumented behaviour. It holds no value from a request
// or a response besides an unknown enum value that is a plain short
// word, and that only in IssueURL and Message. Only the SDK makes
// reports; the zero Report is empty, and its methods return zero
// values.
type Report struct {
	// get keeps the report behind a func, which fmt prints as an address
	// under every verb, wherever a Report is held.
	get func() *undoc.Report
}

// monobanktest gets the reports as this package gives them to OnReport.
func init() { undoc.Public = func(r *undoc.Report) any { return wrap(r) } }

func wrap(r *undoc.Report) Report { return Report{func() *undoc.Report { return r }} }

func (r Report) report() *undoc.Report {
	if r.get == nil {
		return nil
	}

	return r.get()
}

// Kind is the report's kind.
func (r Report) Kind() Kind {
	rep := r.report()
	if rep == nil {
		return ""
	}

	return Kind(rep.Kind().String())
}

// Where is where the SDK saw the behaviour: an endpoint as
// "METHOD /path/{param}", or "webhook:" and the webhook's name.
func (r Report) Where() string {
	rep := r.report()
	if rep == nil {
		return ""
	}

	return rep.Where().String()
}

// Signature identifies the behaviour: the same hex string in every
// process and build that sees it, for deduplication.
func (r Report) Signature() string {
	rep := r.report()
	if rep == nil {
		return ""
	}

	return rep.Signature()
}

// IssueURL is a link to a prefilled issue that describes the behaviour,
// at most 6 KiB long.
func (r Report) IssueURL() string {
	rep := r.report()
	if rep == nil {
		return ""
	}

	return rep.IssueURL()
}

// Message is the text of the warn the SDK logs for the report, which also
// says whether Autoreport may send it.
func (r Report) Message() string {
	rep := r.report()
	if rep == nil {
		return ""
	}

	return rep.Warn()
}

// JSON is the report's payload, exactly as Autoreport sends it: names and
// JSON types only. Each call returns a new copy.
func (r Report) JSON() []byte {
	rep := r.report()
	if rep == nil {
		return nil
	}

	return rep.JSON()
}

// LogValue implements [slog.LogValuer]: the kind, where, the signature
// and the issue link.
func (r Report) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("kind", string(r.Kind())),
		slog.String("where", r.Where()),
		slog.String("signature", r.Signature()),
		slog.String("issue", r.IssueURL()),
	)
}

// Format prints, for every verb, the view that [Report.LogValue] gives
// slog.
func (r Report) Format(f fmt.State, verb rune) { redact.Format(f, verb, r.LogValue()) }
