package undoc

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
)

// The issue form the links open: the SDK repository's form for
// undocumented API behaviour (.github/ISSUE_TEMPLATE/undocumented.yml,
// the same form monobank-rs uses), filled by its field ids.
const (
	IssueBaseURL     = "https://github.com/OlexiyOdarchuk/go-monobank-sdk/issues/new"
	IssueTemplate    = "undocumented.yml"
	IssueTitlePrefix = "Undocumented behaviour: "
	// MaxIssueURL bounds a link. Browsers, proxies and GitHub accept a
	// few KiB of URL.
	MaxIssueURL = 6 << 10
)

// ReadmeAnchor is the anchor of the README section on these reports, in
// README.en.md. The warn links to it, so the section's heading must keep
// it.
const ReadmeAnchor = "undocumented-behaviour-reports"

// readmeURL is the README section on these reports.
const readmeURL = "https://github.com/OlexiyOdarchuk/go-monobank-sdk/blob/main/README.en.md#" + ReadmeAnchor

// WarnMessage is the message of the warn record.
const WarnMessage = "monobank: undocumented API behaviour"

// maxTitlePath bounds the field path in the title.
const maxTitlePath = 100

// Title is the issue's title: "Undocumented behaviour: <kind> <where>",
// then " (<path>)" when the path is at most 100 bytes of the SDK's names
// joined by ".", with no array element and no unknown key, as
// webhook.Unparsed writes it.
func (rep *Report) Title() string {
	t := IssueTitlePrefix + rep.kind.String() + " " + rep.where.s
	p := rep.path.String()
	if p == "" || len(p) > maxTitlePath || strings.Contains(p, "[") {
		return t
	}
	for seg := range strings.SplitSeq(p, ".") {
		if !nameRe.MatchString(seg) {
			return t
		}
	}

	return t + " (" + p + ")"
}

// Reason is one sentence on what happened, from the where, the expected
// and the got parts and the action, such as "GET /personal/client-info
// answered 200, and accounts[].type was "newCard", which the SDK does
// not know; decoded as unknown."
func (rep *Report) Reason() string {
	var b strings.Builder
	b.WriteString(rep.where.s)
	if rep.where == UnlistedEndpoint {
		b.Reset()
		b.WriteString("An endpoint the SDK does not list")
	}
	if rep.webhook() {
		b.WriteString(" delivered an event")
	} else {
		b.WriteString(" answered ")
		b.WriteString(strconv.Itoa(rep.status))
	}
	path := rep.path.String()
	if path == "" {
		path = "the body"
	}
	switch rep.kind {
	case UnknownValue:
		b.WriteString(", and " + path + " was ")
		if rep.value == unknownSeg || rep.value == "" {
			b.WriteString("a value")
		} else {
			b.WriteString(rep.quoted())
		}
		b.WriteString(", which the SDK does not know")
	case Unparsed:
		switch {
		case rep.missing:
			b.WriteString(", and " + path + " was missing")
		case rep.got == 0 && rep.respBody == nil:
			b.WriteString(", and the body is not JSON the SDK can read")
		case rep.got == 0:
			b.WriteString(", and the SDK could not tell which field differs")
		default:
			where := path
			if rep.inMap {
				where = "a value in " + path
			}
			if rep.hidden {
				b.WriteString(", and " + where + " was a value, which the SDK could not read")

				break
			}
			b.WriteString(", and " + where + " was " + rep.got.article() + " where the SDK expects " +
				rep.expected.article())
		}
	case UnexpectedStatus:
		b.WriteString(", a status or an error body the SDK does not expect")
	case NewField:
		obj := strings.TrimSuffix(strings.TrimSuffix(path, unknownSeg), ".")
		if obj == "" {
			obj = "the body"
		}
		b.WriteString(", and " + obj + " had a field the SDK does not know, holding " + rep.got.article())
	}
	if a := name(actionText[:], int(rep.action)); a != "" {
		b.WriteString("; " + a)
	}
	b.WriteByte('.')

	return b.String()
}

// quoted is the value in quotes. Only letters, digits and underscores get
// here, or "?", so they are the same as JSON's.
func (rep *Report) quoted() string { return fmt.Sprintf("%q", rep.value) }

// IssueURL is a link that opens the issue form with the report's fields
// filled in: the title, the SDK, the platform, the kind, the where, the
// reason and the shape. It is at most MaxIssueURL bytes: the response's
// body shape is cut first, then the request's. Opening it sends
// nothing.
func (rep *Report) IssueURL() string {
	respDepth, reqDepth := rep.respDepth, rep.reqDepth
	for {
		link := rep.link(rep.linkShape(respDepth, reqDepth))
		switch {
		case len(link) <= MaxIssueURL:
			return link
		case respDepth > 0:
			respDepth--
		case reqDepth > 0:
			reqDepth--
		default:
			return rep.link("")
		}
	}
}

func (rep *Report) link(shape string) string {
	return IssueBaseURL + "?" + url.Values{
		"template": {IssueTemplate},
		"title":    {rep.Title()},
		"sdk":      {rep.env.sdk()},
		"platform": {rep.env.platformField()},
		"kind":     {rep.kind.String()},
		"where":    {rep.where.s},
		"reason":   {rep.Reason()},
		"shape":    {shape},
	}.Encode()
}

// linkShape is the form's shape field: one JSON object with the
// request, the response, and the expected and got parts, each on a
// line. The form renders the field as JSON, so it holds no Markdown.
func (rep *Report) linkShape(respDepth, reqDepth int) string {
	w := rep.wire(respDepth, reqDepth)
	var b strings.Builder
	b.WriteString("{\n")
	if w.Webhook != nil {
		b.WriteString(`  "webhook": ` + string(marshal(w.Webhook)) + ",\n")
	} else {
		b.WriteString(`  "request": ` + string(marshal(w.Request)) + ",\n")
	}
	b.WriteString(`  "response": ` + string(marshal(w.Response)) + ",\n")
	b.WriteString(`  "expected": ` + string(marshal(w.Expected)) + ",\n")
	got := linkGot{Type: w.Got.Type}
	if rep.value != "" {
		got.Value = json.RawMessage(rep.quoted())
	}
	b.WriteString(`  "got": ` + string(marshal(got)) + "\n}")

	return b.String()
}

// Warn is the text of the warn record: the reason, the link, and whether
// the report may be sent. It is logged once and before the send, so it says
// nothing that a limit, or the same behaviour seen by another client, could
// make untrue.
func (rep *Report) Warn() string {
	nothing := ", nothing has been sent"
	hint := "To send such reports automatically (names and types only, no values), see " + readmeURL + "."
	switch {
	case rep.missing:
		hint = "The SDK never sends a report of a missing field by itself."
	case rep.sending.on && rep.sending.held == "":
		nothing = ""
		hint = "Autoreport is on, so the SDK may send this report, within its limits (names and types only, no values), see " + readmeURL + "."
	case rep.sending.on:
		hint = "Autoreport is on, but this report is not sent this time: " + rep.sending.held + ", see " + readmeURL + "."
	}

	return "monobank did something this SDK does not describe: " + rep.Reason() +
		" Report it here" + nothing + ": " + rep.IssueURL() + ". " + hint
}

// LogAttrs are the attributes of the warn record.
func (rep *Report) LogAttrs() []slog.Attr {
	return []slog.Attr{
		slog.String("kind", rep.kind.String()),
		slog.String("where", rep.where.s),
		slog.String("issue", rep.IssueURL()),
	}
}
