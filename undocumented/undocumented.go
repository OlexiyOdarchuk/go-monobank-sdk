// Package undocumented sets how the SDK handles monobank API behaviour
// that the SDK does not describe: an enum value it does not know, a body
// that does not decode into its model, a status or an error body the
// spec does not list, a field the model does not have.
//
// For each such behaviour the SDK logs one warn per process, at level
// Warn, with a link to a prefilled issue. The link and the warn are
// built in the process and nothing is sent. A report holds names and
// JSON types only, never a value from a request or a response; the one
// exception is an unknown enum value that is a plain short word, which
// the local link and warn show.
//
// No client or handler produces reports yet: this version has the
// configuration and the [Report] type.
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
	// Autoreport, when set, is consent to send each report (names and
	// JSON types only, no values) in the background. It is accepted
	// now, but sending arrives later: for now the SDK only logs the
	// warn. Off by default.
	//
	// Reports go to the SDK's maintainers, not to the bank. The sender,
	// when it exists, identifies itself with the SDK's own User-Agent
	// ([monobank.UserAgent]) and never with the application's part set on
	// a client.
	Autoreport bool
	// OnReport, when set, is to receive every report, for applications
	// that collect reports themselves. It is accepted now, but it is
	// not called yet: it arrives with sending.
	OnReport func(Report)
	// Logger receives the warn and any message about the reports where
	// the code that noticed the behaviour has no logger of its own.
	// Nil: slog.Default(), read when the warn is logged. The warn is
	// logged synchronously, on the goroutine of the SDK call that saw the
	// behaviour, once per report. If the logger panics, the SDK stops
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
	// NewField is a field the SDK's model does not have.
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

// Message is the text of the warn the SDK logs for the report.
func (r Report) Message() string {
	rep := r.report()
	if rep == nil {
		return ""
	}

	return rep.Warn()
}

// JSON is the report's payload, as sending would send it: names and JSON
// types only. Each call returns a new copy.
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
