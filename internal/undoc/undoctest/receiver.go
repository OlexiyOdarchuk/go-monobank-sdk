package undoctest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
)

// Serve gives r to h and returns the status answered and the reports made,
// as in a new process.
func Serve(t *testing.T, h http.Handler, r *http.Request) (status int, reports []*undoc.Report) {
	t.Helper()
	undoc.ResetForTests()
	stop, ok := undoc.Capture(func(rep *undoc.Report) { reports = append(reports, rep) })
	if !ok {
		t.Fatal("another test captures the reports")
	}
	defer stop()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)

	return w.Code, reports
}

// NoTrace gives r to h, which must answer want and leave nothing of it in
// what the process keeps of the reports.
func NoTrace(t *testing.T, h http.Handler, r *http.Request, want int) {
	t.Helper()
	undoc.ResetForTests()
	undoc.Configure(&undoc.Settings{OnReport: func(*undoc.Report) { t.Error("a report") }})
	t.Cleanup(undoc.ResetForTests)
	before := undoc.StateForTests()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	undoc.WaitForReceivers()
	if w.Code != want {
		t.Errorf("answered %d, want %d", w.Code, want)
	}
	if after := undoc.StateForTests(); after != before {
		t.Errorf("the state of the reports is %v, was %v", after, before)
	}
}

// Delivery is a body, the status its receiver answers when the bank signed
// it, and the reports of it as [Brief] writes them.
type Delivery struct {
	Body   string
	Status int
	Want   []string
}

// Signed is a [Delivery].
func Signed(body string, status int, want ...string) Delivery { return Delivery{body, status, want} }

// Brief is the kind, the path, the action and the answer of a report.
func Brief(rep *undoc.Report) string {
	var v struct {
		Kind, Where, Action string
		Expected            struct{ Path string }
		Webhook             struct{ Answer int }
	}
	if err := json.Unmarshal(rep.JSON(), &v); err != nil {
		return err.Error()
	}

	return fmt.Sprintf("%s %s %q %s %d", v.Where, v.Kind, v.Expected.Path, v.Action, v.Webhook.Answer)
}

// Receiver checks a webhook receiver. handler makes one, and signed a
// request with the bank's signature. A body may hold the word SECRET, which
// no report has. Each delivery that gives a report is also sent as each of the
// forgeries, which the bank did not sign: the answer is 401, and they leave no
// trace.
func Receiver(t *testing.T, handler func() http.Handler, signed func(body string) *http.Request,
	deliveries map[string]Delivery, forgeries map[string]func(body string) *http.Request,
) {
	t.Helper()
	for name, d := range deliveries {
		t.Run(name, func(t *testing.T) {
			status, reports := Serve(t, handler(), signed(d.Body))
			if status != d.Status {
				t.Errorf("answered %d, want %d", status, d.Status)
			}
			var got []string
			for _, rep := range reports {
				got = append(got, Brief(rep))
				if text := string(rep.JSON()) + rep.Warn() + rep.IssueURL(); strings.Contains(text, "SECRET") {
					t.Errorf("a value of the body is in the report: %s", text)
				}
				if err := rep.Validate(undoc.SharedVocab()); err != nil && !strings.Contains(err.Error(), "sdk") {
					t.Errorf("the report server refuses it: %v", err)
				}
			}
			if !slices.Equal(got, d.Want) {
				t.Errorf("reports %q, want %q", got, d.Want)
			}
			if len(d.Want) == 0 {
				return
			}
			for name, f := range forgeries {
				t.Run(name, func(t *testing.T) { NoTrace(t, handler(), f(d.Body), http.StatusUnauthorized) })
			}
		})
	}
}
