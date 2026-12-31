package monobanktest

import (
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/undocumented"
)

// maxReports is how many different reports one process makes.
const maxReports = 1024

// CaptureReports gives the reports of undocumented API behaviour that the
// SDK makes until the test ends, so that a test can see what
// [undocumented.Config].OnReport would get and, in
// [undocumented.Report.JSON], the exact payload Autoreport would send.
//
// A report is in the channel before the SDK call that made it returns, once
// for each behaviour, also when an earlier test saw the same one. The hourly
// limit does not apply. Nothing is sent, and the application's own OnReport
// is not called; its settings stay. The warn is logged as always. The
// channel is not closed.
//
// The reports belong to the process, so tests that call CaptureReports must
// not run in parallel: a second call before the first test has ended fails
// its test. Reports of other tests that run at the same time come into the
// channel too.
//
// The webhook handlers and the clients make reports. A key in a fake body that
// the SDK's model does not have gives one of the kind [undocumented.NewField].
func CaptureReports(t testing.TB) <-chan undocumented.Report {
	t.Helper()
	reports := make(chan undocumented.Report, maxReports)
	stop, ok := undoc.Capture(func(r *undoc.Report) { reports <- undoc.Public(r).(undocumented.Report) })
	if !ok {
		t.Fatalf("monobanktest: CaptureReports: another test captures the reports; do not run these tests in parallel")
	}
	t.Cleanup(stop)

	return reports
}
