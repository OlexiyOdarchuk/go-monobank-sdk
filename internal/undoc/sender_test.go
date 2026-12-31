package undoc_test

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
)

var (
	sendDay = time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	silent  = slog.New(slog.DiscardHandler)
)

// reportServer is a report server on a local address that keeps what it
// got.
type reportServer struct {
	*httptest.Server
	mu        sync.Mutex
	raw, body []string
}

func newReportServer(t *testing.T, answer http.HandlerFunc) *reportServer {
	t.Helper()
	s := &reportServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := httputil.DumpRequest(r, false)
		body, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.raw = append(s.raw, string(raw))
		s.body = append(s.body, string(body))
		s.mu.Unlock()
		if answer != nil {
			answer(w, r)
		}
	}))
	t.Cleanup(s.Close)

	return s
}

func (s *reportServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return slices.Clone(s.raw)
}

func (s *reportServer) bodies() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return slices.Clone(s.body)
}

// process is a released program that sends to s.
func (s *reportServer) process() undoc.Process {
	return undoc.Process{URL: s.URL + "/report/v1", Now: sendDay, Timeout: time.Minute}
}

func autoreport(on func(*undoc.Report)) {
	undoc.Configure(&undoc.Settings{Autoreport: true, OnReport: on})
}

// numbered is a report with a signature of its own.
func numbered(n int) *undoc.Report {
	hit := undoc.NewEnumHit(undoc.PathOf(undoc.SharedFields()[n]), "newCard")
	s := undoc.SeenParts{Client: undoc.ClientPersonal, Attempt: 1, Status: 200}

	return registry().Build(testEnv, undoc.UnknownValue, whereClientInfo, undoc.DecodedAsUnknown, s, &hit, nil)
}

func TestPublish_PostsThePayload(t *testing.T) {
	fresh(t)
	srv := newReportServer(t, nil)
	var h records
	autoreport(nil)
	rep := snapshotReports()["unknown-value"]
	for range 3 {
		srv.process().Publish(slog.New(&h), rep, undoc.Via{})
		undoc.WaitIdle()
	}
	require.Equal(t, []string{string(rep.JSON())}, srv.bodies(), "once per process, byte for byte")
	assert.Equal(t, "POST /report/v1 HTTP/1.1\r\nHost: "+strings.TrimPrefix(srv.URL, "http://")+
		"\r\nConnection: close\r\nContent-Length: "+fmt.Sprint(len(rep.JSON()))+
		"\r\nContent-Type: application/json\r\nUser-Agent: go-monobank-sdk/2.4.0\r\n\r\n", srv.requests()[0], "no other header")
	require.Equal(t, 1, h.len(), "a send that worked is not logged")
	assert.Contains(t, h.attr(0, "text"), "Autoreport is on, so the SDK may send this report, within its limits")
	assert.NotContains(t, h.attr(0, "text"), "nothing has been sent")
}

func TestPublish_SendsEveryKind(t *testing.T) {
	fresh(t)
	srv := newReportServer(t, nil)
	autoreport(nil)
	var want []string
	for kind, rep := range snapshotReports() {
		if kind == "unexpected-status" {
			continue // its client has an HTTP client of the application
		}
		srv.process().Publish(silent, rep, undoc.Via{})
		undoc.WaitIdle()
		want = append(want, string(rep.JSON()))
	}
	assert.ElementsMatch(t, want, srv.bodies())
}

func TestPublish_Held(t *testing.T) {
	hit := undoc.NewEnumHit(undoc.PathOf("accounts", "[]", "type"), "newCard")
	parts := undoc.SeenParts{Client: undoc.ClientPersonal, Attempt: 1, Status: 200}
	build := func(version string, where undoc.Where, s undoc.SeenParts, hit undoc.EnumHit) *undoc.Report {
		env := testEnv
		env.Version = version

		return registry().Build(env, undoc.UnknownValue, where, undoc.DecodedAsUnknown, s, &hit, nil)
	}
	version := func(v string) *undoc.Report { return build(v, whereClientInfo, parts, hit) }
	good := version("v2.4.0")
	withOptions := func(o undoc.Options) *undoc.Report {
		s := parts
		s.Options = o

		return build("v2.4.0", whereClientInfo, s, hit)
	}
	unparsed := parts
	unparsed.Body = []byte("not json")
	webhook := parts
	webhook.Client, webhook.Status, webhook.Answer = 0, 0, 200
	event := build("v2.4.0", undoc.WebhookStatement, webhook, hit)
	const (
		keys    = "the receiver's keys do not come from the SDK's own client"
		secret  = "the application gives the secret that the receiver checks"
		release = "the SDK's version is not a release"
		baseURL = "the application set the client's base URL"
		client  = "the client's HTTP client is changed"
		vocab   = "a part of it is outside the shared vocabulary"
	)
	for name, tt := range map[string]struct {
		rep  *undoc.Report
		via  undoc.Options
		keys bool
		prog undoc.Program
		why  string
	}{
		"released": {rep: good},
		"other options": {rep: withOptions(undoc.OptRetry | undoc.OptUserAgent | undoc.OptLogger | undoc.OptRequestHook),
			via: undoc.OptRateLimiter | undoc.OptUnsafeRetries | undoc.OptResponseHook | undoc.OptMaxResponseSize},
		"no version":                        {rep: version("(devel)"), why: release},
		"empty version":                     {rep: version(""), why: release},
		"pre-release":                       {rep: version("v2.4.0-rc.1"), why: release},
		"pseudo-version":                    {rep: version("v2.4.1-0.20261218101010-abcdefabcdef"), why: release},
		"build metadata":                    {rep: version("v2.4.0+dirty"), why: release},
		"v0.0.0":                            {rep: version("v0.0.0"), why: release},
		"five digits":                       {rep: version("v10000.0.0"), why: release},
		"four digits":                       {rep: version("v9999.0.0")},
		"test":                              {rep: good, prog: undoc.Program{Test: true}, why: "the program is a test binary"},
		"go run":                            {rep: good, prog: undoc.Program{GoRun: true}, why: "the program was started by go run"},
		"debug":                             {rep: good, prog: undoc.Program{Debug: true}, why: "the program is a debug build"},
		"base URL":                          {rep: withOptions(undoc.OptBaseURL), why: baseURL},
		"insecure base URL":                 {rep: withOptions(undoc.OptInsecureBaseURL), why: baseURL},
		"HTTP client":                       {rep: withOptions(undoc.OptHTTPClient), why: client},
		"receiver, base URL":                {rep: good, via: undoc.OptBaseURL, why: baseURL},
		"receiver, insecure":                {rep: good, via: undoc.OptInsecureBaseURL, why: baseURL},
		"receiver, client":                  {rep: good, via: undoc.OptHTTPClient, why: client},
		"webhook, keys of the SDK's client": {rep: event, keys: true},
		"webhook, other keys":               {rep: event, why: keys},
		"webhook, keys of a client with another base URL": {rep: event, keys: true, via: undoc.OptBaseURL, why: baseURL},
		"webhook of business":                             {rep: build("v2.4.0", undoc.WebhookBusiness, webhook, hit), keys: true, why: secret},
		"callback of installment":                         {rep: build("v2.4.0", undoc.WebhookInstallment, webhook, hit), keys: true, why: secret},
		"webhook of acquiring":                            {rep: build("v2.4.0", undoc.WebhookAcquiring, webhook, hit), keys: true},
		"unlisted endpoint":                               {rep: build("v2.4.0", undoc.UnlistedEndpoint, parts, hit), why: vocab},
		"name not shared":                                 {rep: build("v2.4.0", whereClientInfo, parts, undoc.NewEnumHit(undoc.PathOf("IvanPetrenko"), "newCard")), why: vocab},
		"no type": {rep: registry().Build(testEnv, undoc.Unparsed, whereClientInfo, undoc.ReturnedDecodeError, unparsed, nil, nil),
			why: vocab},
	} {
		t.Run(name, func(t *testing.T) {
			fresh(t)
			srv := newReportServer(t, nil)
			var h records
			var got []*undoc.Report
			autoreport(func(r *undoc.Report) { got = append(got, r) })
			p := srv.process()
			p.Program = tt.prog
			p.Publish(slog.New(&h), tt.rep, undoc.Via{Options: tt.via, KeysFromBank: tt.keys})
			undoc.WaitIdle()
			require.Equal(t, 1, h.len())
			require.Len(t, got, 1, "OnReport gets a report that is not sent too")
			assert.Equal(t, tt.rep.JSON(), got[0].JSON())
			assert.Equal(t, h.attr(0, "text"), got[0].Warn(), "the message OnReport sees is the one logged")
			if tt.why == "" {
				assert.Len(t, srv.bodies(), 1)
				assert.NotContains(t, got[0].Warn(), "nothing has been sent")

				return
			}
			assert.Empty(t, srv.bodies())
			assert.Contains(t, got[0].Warn(), "nothing has been sent")
			assert.Contains(t, got[0].Warn(), "Autoreport is on, but this report is not sent this time: "+tt.why)
		})
	}
}

// Publish in this very process never sends: it is a test binary, and the
// SDK is not a dependency with a version.
func TestPublish_NotFromTests(t *testing.T) {
	fresh(t)
	var h records
	autoreport(nil)
	require.NotEqual(t, undoc.ReportURL, undoc.CurrentReportURL(), "see TestMain")
	undoc.Publish(slog.New(&h), snapshotReports()["unknown-value"], undoc.Via{})
	assert.False(t, undoc.Started())
	require.Equal(t, 1, h.len())
	assert.Contains(t, h.attr(0, "text"), "this report is not sent this time: the program is a test binary")
	assert.Equal(t, "https://monobank.ishawyha.dev/report/v1", undoc.ReportURL)
	assert.Equal(t, 5*time.Second, undoc.SendTimeout)
}

func TestPublish_NothingRunsWhenBothAreOff(t *testing.T) {
	fresh(t)
	srv := newReportServer(t, nil)
	var h records
	for i := range 50 {
		srv.process().Publish(slog.New(&h), numbered(i), undoc.Via{})
		require.False(t, undoc.Started(), "no goroutine")
	}
	assert.Empty(t, srv.bodies())
	assert.Equal(t, 50, h.len())
	assert.Contains(t, h.attr(0, "text"), "nothing has been sent")
	srv.process().Publish(slog.New(&h), nil, undoc.Via{})
	assert.Equal(t, 50, h.len())
}

func TestPublish_HourlyCap(t *testing.T) {
	fresh(t)
	srv := newReportServer(t, nil)
	autoreport(nil)
	p := srv.process()
	for i := range 25 {
		p.Now = sendDay.Add(time.Duration(i) * time.Minute)
		p.Publish(silent, numbered(i), undoc.Via{})
		undoc.WaitIdle()
	}
	require.Len(t, srv.bodies(), 20)
	p.Now = sendDay.Add(time.Hour)
	p.Publish(silent, numbered(24), undoc.Via{})
	undoc.WaitIdle()
	assert.Len(t, srv.bodies(), 21, "one that the cap refused goes when it is seen again")
}

func TestPublish_FullSlots(t *testing.T) {
	fresh(t)
	release := make(chan struct{})
	started := make(chan struct{}, 10)
	srv := newReportServer(t, func(http.ResponseWriter, *http.Request) {
		started <- struct{}{}
		<-release
	})
	autoreport(nil)
	begin := time.Now()
	for i := range 5 {
		srv.process().Publish(silent, numbered(i), undoc.Via{})
	}
	assert.Less(t, time.Since(begin), 20*time.Second, "the call does not wait for the server")
	<-started
	<-started
	assert.Equal(t, 2, undoc.Busy())
	assert.Empty(t, started, "at most two at a time")
	close(release)
	undoc.WaitIdle()
	require.Len(t, srv.bodies(), 2)
	srv.process().Publish(silent, numbered(0), undoc.Via{})
	srv.process().Publish(silent, numbered(4), undoc.Via{})
	undoc.WaitIdle()
	assert.Len(t, srv.bodies(), 3, "a dropped report is not marked as sent, a sent one is")
}

func TestPublish_HangingServer(t *testing.T) {
	fresh(t)
	srv := newReportServer(t, func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	var h records
	autoreport(nil)
	p := srv.process()
	p.Timeout = 50 * time.Millisecond
	p.Publish(slog.New(&h), numbered(1), undoc.Via{})
	undoc.WaitIdle()
	require.Equal(t, 2, h.len())
	assert.Equal(t, slog.LevelDebug, h.recs[1].Level)
	assert.Equal(t, undoc.SendMessage+" failure=timeout", logText(&h))
	p.Publish(slog.New(&h), numbered(1), undoc.Via{})
	undoc.WaitIdle()
	assert.Equal(t, 2, h.len(), "a failed send is not repeated")
}

func TestPublish_Answers(t *testing.T) {
	var followed sync.Map
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { followed.Store(r.Method, true) }))
	t.Cleanup(other.Close)
	status := func(code int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", "0")
			http.Error(w, "secret-answer", code)
		}
	}
	redirect := func(code int) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL, code) }
	}
	for name, tt := range map[string]struct {
		answer http.HandlerFunc
		status int
	}{
		"202": {status(202), 0},
		"299": {status(299), 0},
		"400": {status(400), 400},
		"429": {status(429), 429},
		"503": {status(503), 503},
		"302": {redirect(302), 302},
		"307": {redirect(307), 307},
		"endless": {func(w http.ResponseWriter, r *http.Request) {
			for r.Context().Err() == nil {
				if _, err := w.Write(make([]byte, 64<<10)); err != nil {
					return
				}
			}
		}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			fresh(t)
			srv := newReportServer(t, tt.answer)
			var h records
			autoreport(nil)
			begin := time.Now()
			srv.process().Publish(slog.New(&h), numbered(1), undoc.Via{})
			undoc.WaitIdle()
			assert.Less(t, time.Since(begin), 30*time.Second, "at most 1 KiB of the answer is read")
			assert.Len(t, srv.bodies(), 1, "no retry")
			if tt.status == 0 {
				require.Equal(t, 1, h.len())

				return
			}
			require.Equal(t, 2, h.len())
			assert.Equal(t, slog.LevelDebug, h.recs[1].Level)
			assert.Equal(t, fmt.Sprintf("%s failure=status status=%d", undoc.SendMessage, tt.status), logText(&h))
		})
	}
	followed.Range(func(k, _ any) bool {
		t.Errorf("the redirect was followed with %v", k)

		return true
	})
}

// logText is the message and the attributes of every record after the
// first, the warn.
func logText(h *records) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var b strings.Builder
	for _, r := range h.recs[1:] {
		b.WriteString(r.Message)
		r.Attrs(func(a slog.Attr) bool { b.WriteString(" " + a.String()); return true })
	}

	return b.String()
}

// hangsUp is the URL of a listener that closes every connection at once. It
// stays open for the test: another process may get the port of a closed one.
func hangsUp(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	t.Cleanup(func() {
		_ = l.Close()
		<-done
	})

	return "http://" + l.Addr().String()
}

func TestPublish_FailureNamesOnlyItsClass(t *testing.T) {
	fresh(t)
	secure := httptest.NewUnstartedServer(http.NotFoundHandler())
	secure.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, slog.LevelDebug)
	secure.StartTLS()
	t.Cleanup(secure.Close)
	for i, tt := range []struct{ url, want string }{
		{secure.URL, "tls"}, {hangsUp(t), "connection"}, {"http://a b.invalid/", "connection"},
	} {
		var h records
		autoreport(nil)
		undoc.Process{URL: tt.url, Now: sendDay, Timeout: time.Minute}.Publish(slog.New(&h), numbered(i), undoc.Via{})
		undoc.WaitIdle()
		require.Equal(t, 2, h.len(), tt.url)
		assert.Equal(t, undoc.SendMessage+" failure="+tt.want, logText(&h))
	}
	for _, tt := range []struct {
		err  error
		want string
	}{
		{&net.OpError{Op: "dial", Err: &net.DNSError{Err: "no such host", Name: "h", IsTimeout: true}}, "dns"},
		{context.DeadlineExceeded, "timeout"},
		{&tls.CertificateVerificationError{Err: errors.New("x")}, "tls"},
		{tls.RecordHeaderError{Msg: "x"}, "tls"},
		{tls.AlertError(40), "tls"},
		{errors.New("anything else"), "connection"},
	} {
		assert.Equal(t, tt.want, undoc.FailureClass(&url.Error{Op: "Post", URL: "u", Err: tt.err}))
	}
}

type tripper struct{ used bool }

func (r *tripper) RoundTrip(*http.Request) (*http.Response, error) {
	r.used = true

	return nil, errors.New("the application's transport")
}

// The application may change http.DefaultTransport and http.DefaultClient;
// a report goes through neither.
func TestPublish_OwnHTTPClient(t *testing.T) {
	fresh(t)
	var mine tripper
	oldT, oldC := http.DefaultTransport, http.DefaultClient
	http.DefaultTransport, http.DefaultClient = &mine, &http.Client{Transport: &mine}
	t.Cleanup(func() { http.DefaultTransport, http.DefaultClient = oldT, oldC })
	srv := newReportServer(t, func(w http.ResponseWriter, _ *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "id", Value: "1"})
	})
	autoreport(nil)
	for i := range 2 {
		srv.process().Publish(silent, numbered(i), undoc.Via{})
		undoc.WaitIdle()
	}
	assert.False(t, mine.used)
	require.Len(t, srv.requests(), 2)
	assert.NotContains(t, srv.requests()[1], "Cookie", "an answer changes nothing in the next request")
}

func TestPublish_OnReport(t *testing.T) {
	fresh(t)
	srv := newReportServer(t, nil)
	got := make(chan *undoc.Report, 10)
	undoc.Configure(&undoc.Settings{OnReport: func(r *undoc.Report) { got <- r }})
	rep := numbered(1)
	for range 2 {
		srv.process().Publish(silent, rep, undoc.Via{})
		undoc.WaitIdle()
	}
	require.Len(t, got, 1, "once per report")
	assert.Equal(t, rep.JSON(), (<-got).JSON())
	assert.Empty(t, srv.bodies(), "OnReport is not consent to send")

	// Consent given later: what only OnReport got was not sent.
	undoc.Configure(&undoc.Settings{Autoreport: true, OnReport: func(r *undoc.Report) { got <- r }})
	srv.process().Publish(silent, rep, undoc.Via{})
	undoc.WaitIdle()
	assert.Len(t, srv.bodies(), 1)
	assert.Empty(t, got)
}

func TestPublish_OnReportThatPanics(t *testing.T) {
	for name, f := range map[string]func(*undoc.Report){
		"panic":  func(*undoc.Report) { panic(errors.New("detail 7f3a")) },
		"Goexit": func(*undoc.Report) { runtime.Goexit() },
	} {
		t.Run(name, func(t *testing.T) {
			fresh(t)
			srv := newReportServer(t, nil)
			var h records
			autoreport(f)
			for i := range 5 {
				srv.process().Publish(slog.New(&h), numbered(i), undoc.Via{})
				undoc.WaitIdle()
			}
			assert.Len(t, srv.bodies(), 5, "the slot is free again, and the report was sent before")
			assert.False(t, undoc.Stopped(), "the application's bug does not stop detection")
			assert.NotContains(t, logText(&h), "7f3a", "only the panic's type is logged")
			assert.Equal(t, name == "panic", strings.Contains(logText(&h), "panic=*errors.errorString"))
		})
	}
}

// warnOnly is a handler that takes the warn of a report and panics on
// every other record.
type warnOnly struct{ records }

func (*warnOnly) Handle(_ context.Context, r slog.Record) error {
	warn := false
	r.Attrs(func(a slog.Attr) bool { warn = warn || a.Key == "text"; return true })
	if !warn {
		panic("handler")
	}

	return nil
}

func TestPublish_LoggerThatPanicsInTheBackground(t *testing.T) {
	fresh(t)
	srv := newReportServer(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	autoreport(func(*undoc.Report) { panic("callback") })
	for i := range 3 {
		srv.process().Publish(slog.New(&warnOnly{}), numbered(i), undoc.Via{})
		undoc.WaitIdle()
	}
	assert.Len(t, srv.bodies(), 3)
}

func TestPublish_OnReportHoldsItsSlot(t *testing.T) {
	fresh(t)
	srv := newReportServer(t, nil)
	release := make(chan struct{})
	entered := make(chan struct{}, 10)
	undoc.Configure(&undoc.Settings{OnReport: func(*undoc.Report) { entered <- struct{}{}; <-release }})
	for i := range 5 {
		srv.process().Publish(silent, numbered(i), undoc.Via{})
	}
	<-entered
	<-entered
	assert.Equal(t, 2, undoc.Busy())
	close(release)
	undoc.WaitIdle()
	assert.Empty(t, entered)
}

func TestPublish_StopsWithDetection(t *testing.T) {
	fresh(t)
	srv := newReportServer(t, nil)
	autoreport(nil)
	undoc.Guard(silent, func() { panic("x") })
	srv.process().Publish(silent, numbered(1), undoc.Via{})
	undoc.WaitIdle()
	assert.Empty(t, srv.bodies())
}

func TestPublish_Concurrent(t *testing.T) {
	fresh(t)
	srv := newReportServer(t, nil)
	var mu sync.Mutex
	calls := map[string]int{}
	autoreport(func(r *undoc.Report) {
		mu.Lock()
		defer mu.Unlock()
		calls[r.Signature()]++
	})
	reps := make([]*undoc.Report, 8)
	for i := range reps {
		reps[i] = numbered(i)
	}
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			for j := range 50 {
				undoc.Guard(silent, func() { srv.process().Publish(silent, reps[(i+j)%len(reps)], undoc.Via{}) })
			}
		})
	}
	wg.Wait()
	undoc.WaitIdle()
	bodies := srv.bodies()
	require.NotEmpty(t, bodies)
	slices.Sort(bodies)
	assert.Len(t, slices.Compact(slices.Clone(bodies)), len(bodies), "none is sent twice")
	for sig, n := range calls {
		assert.Equal(t, 1, n, sig)
	}
	assert.False(t, undoc.Stopped())
}

// Nothing of a request or an answer reaches the network, the log or
// OnReport, whatever the report is about.
func TestPublish_NoValueFromTheInput(t *testing.T) {
	fresh(t)
	srv := newReportServer(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadRequest) })
	var log, got strings.Builder
	l := slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug, ReplaceAttr: noTime.ReplaceAttr}))
	autoreport(func(r *undoc.Report) { got.WriteString(string(r.JSON()) + r.Warn() + r.IssueURL()) })
	p := srv.process()
	for _, rep := range leakyReports(t) {
		p.Now = p.Now.Add(time.Hour)
		p.Publish(l, rep, undoc.Via{Options: undoc.OptUserAgent, KeysFromBank: true})
		undoc.WaitIdle()
	}
	require.NotEmpty(t, srv.bodies())
	assertNoMarker(t, "request", strings.ReplaceAll(strings.Join(srv.requests(), "\n"), srv.Listener.Addr().String(), "host"))
	assertNoMarker(t, "body", strings.Join(srv.bodies(), "\n"))
	assertNoMarker(t, "log", log.String())
	assertNoMarker(t, "OnReport", got.String())
}

// FuzzSent: every string of a payload that may be sent is in a list shared
// with the report server, whatever the input was.
func FuzzSent(f *testing.F) {
	f.Add([]byte(clientInfoBody), uint8(0), uint16(200), "newCard", "/personal/client-info")
	f.Add([]byte(`{"accounts":[{"type":"IvanPetrenko","iban":1}]}`), uint8(1), uint16(4), "UA213223130000026007233566001", "/bank/jar/x")
	f.Add([]byte(`[{"amount":1.5,"Петро":{"k":[1,null]}}]`), uint8(2), uint16(409), "a b", "/ext/v1/accounts/UA21")
	f.Add([]byte(`{"name":{"clientId":[{"iban":true}]}}`), uint8(3), uint16(0), "", "/personal/statement/a/1")
	r := fuzzRegistry()
	shared := map[string]bool{"?": true, "go-monobank-sdk 2.4.0": true, testEnv.Date: true}
	for _, list := range [][]string{undoc.SharedWhere(), undoc.SharedFields(), undoc.Vocabulary()} {
		for _, v := range list {
			shared[v] = true
		}
	}
	names := map[string]bool{"?": true}
	for _, v := range undoc.SharedFields() {
		names[strings.ToLower(v)] = true
	}
	actions := map[undoc.Kind]undoc.Action{
		undoc.UnknownValue: undoc.DecodedAsUnknown, undoc.Unparsed: undoc.ReturnedDecodeError,
		undoc.UnexpectedStatus: undoc.ReturnedAPIError, undoc.NewField: undoc.DecodedAsUnknown,
	}
	f.Fuzz(func(t *testing.T, body []byte, kind uint8, n uint16, value, path string) {
		k := undoc.Kind(kind%4 + 1)
		client := undoc.Client(n%8 + 1)
		where := undoc.EndpointOf(client, []string{"GET", "POST"}[n%2], path).Where()
		rt := fuzzRoots[int(n)%len(fuzzRoots)]
		s := undoc.SeenParts{
			Client: client, Options: undoc.Options(n), Attempt: int(n), Status: 100 + int(n)%500,
			Query: url.Values{value: {value}, "from": {value}}, Header: http.Header{value: {value}, "Content-Type": {value}},
			RequestType: rt, RequestBody: body, BodyType: rt, Body: body,
		}
		hit, field := undoc.NewEnumHitAs(undoc.PathOf("accounts", "[]", "type"), value, []undoc.JSONType{undoc.String, undoc.Integer}[n%2]), undoc.NewFieldHit(undoc.PathOf(value), undoc.Object)
		rep := r.Build(testEnv, k, where, actions[k], s, &hit, &field)
		if undoc.Held(rep, undoc.Via{}, undoc.Program{}) != "" {
			return
		}
		if bad := strangers(t, rep.JSON(), func(str string, _ bool) bool {
			_, types := undoc.ParseTypes(str)

			return shared[str] || types || pathOfNames(str, names)
		}); len(bad) > 0 {
			t.Fatalf("a payload that would be sent holds %q: %s", bad, rep.JSON())
		}
	})
}

func TestProgramOf(t *testing.T) {
	info := func(path string, kv ...string) *debug.BuildInfo {
		b := &debug.BuildInfo{Path: path}
		for i := 0; i < len(kv); i += 2 {
			b.Settings = append(b.Settings, debug.BuildSetting{Key: kv[i], Value: kv[i+1]})
		}

		return b
	}
	const app, bin = "example.com/app", "/usr/local/bin/app"
	hash := strings.Repeat("0a", 32)
	for name, tt := range map[string]struct {
		info  *debug.BuildInfo
		exe   string
		flags bool
		want  undoc.Program
	}{
		"released":        {info(app, "-buildmode", "exe", "-ldflags", "-s -w -N", "-gcflags", "-m -Nope", "-trimpath", "true"), bin, false, undoc.Program{}},
		"no build info":   {nil, bin, false, undoc.Program{}},
		"test flags":      {info(app), bin, true, undoc.Program{Test: true}},
		"test, by path":   {info(app + ".test"), bin, false, undoc.Program{Test: true}},
		"test, by name":   {info(app), "/tmp/app.test", false, undoc.Program{Test: true}},
		"test on Windows": {info(app), `C:\tmp\app.test.exe`, false, undoc.Program{Test: true}},
		"go run":          {info(app), "/tmp/go-build4251378961/b001/exe/app", false, undoc.Program{GoRun: true}},
		"go run, Windows": {info(app), `C:\Temp\go-build42\b001\exe\app.exe`, false, undoc.Program{GoRun: true}},
		"go run, cached":  {info(app), "/home/x/.cache/go-build/0a/" + hash + "-d/app", false, undoc.Program{GoRun: true}},
		"in an exe dir":   {info(app), "/srv/exe/app", false, undoc.Program{}},
		"debugger":        {info(app, "-gcflags", "all=-N -l"), bin, false, undoc.Program{Debug: true}},
		"-N last":         {info(app, "-gcflags", "-l -N"), bin, false, undoc.Program{Debug: true}},
		"race":            {info(app, "-race", "true"), bin, false, undoc.Program{Debug: true}},
		"asan":            {info(app, "-asan", "true"), bin, false, undoc.Program{Debug: true}},
		"msan":            {info(app, "-msan", "true"), bin, false, undoc.Program{Debug: true}},
		"race off":        {info(app, "-race", "false"), bin, false, undoc.Program{}},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.want, undoc.ProgramOf(tt.info, tt.exe, tt.flags))
		})
	}
	assert.True(t, undoc.ThisProgram().Test, "this is a test binary")
}

func TestCapture(t *testing.T) {
	fresh(t)
	app := 0
	srv := newReportServer(t, nil)
	var h records
	l := slog.New(&h)
	autoreport(func(*undoc.Report) { app++ })
	undoc.Notice(l, numbered(0))

	var got, want []string
	stop, ok := undoc.Capture(func(r *undoc.Report) { got = append(got, r.Signature()) })
	require.True(t, ok)
	assert.True(t, undoc.Current().Autoreport, "the settings are the application's")
	_, again := undoc.Capture(func(*undoc.Report) { t.Error("the second capture got a report") })
	assert.False(t, again, "one at a time")
	for i := range 30 {
		srv.process().Publish(l, numbered(i), undoc.Via{})
		srv.process().Publish(l, numbered(i), undoc.Via{})
		want = append(want, numbered(i).Signature())
	}
	assert.Equal(t, want, got, "at once, in order, each once, without the limits")
	assert.False(t, undoc.Started())
	undoc.Guard(l, func() { panic("x") })
	require.True(t, undoc.Stopped())

	stop()
	assert.False(t, undoc.Stopped(), "what happened in between is forgotten")
	n := h.len()
	undoc.Notice(l, numbered(0))
	assert.Equal(t, n, h.len(), "what happened before is not")
	srv.process().Publish(l, numbered(1), undoc.Via{})
	undoc.WaitIdle()
	assert.Len(t, srv.bodies(), 1)
	assert.Equal(t, 1, app)
	assert.Equal(t, want, got)
}

// The warn links to this section of the README.
func TestReadmeHasTheSection(t *testing.T) {
	readme, err := os.ReadFile(filepath.Join("..", "..", "README.en.md"))
	require.NoError(t, err)
	heading := "\n### " + strings.ReplaceAll(undoc.ReadmeAnchor, "-", " ") + "\n"
	assert.Contains(t, strings.ToLower(string(readme)), heading)
	assert.Contains(t, string(readme), undoc.ReportURL)
}

// The panic may come from an odd proxy setting or a broken platform; the
// program must not end with it.
func TestPublish_SendThatPanics(t *testing.T) {
	fresh(t)
	undoc.SetReportTransport(t, panics{})
	var h records
	calls := 0
	autoreport(func(*undoc.Report) { calls++ })
	srv := newReportServer(t, nil)
	for i := range 3 {
		srv.process().Publish(slog.New(&h), numbered(i), undoc.Via{})
		undoc.WaitIdle()
	}
	assert.Equal(t, 3, calls, "OnReport runs all the same, and the slot is free again")
	assert.False(t, undoc.Stopped())
	assert.Contains(t, logText(&h), undoc.SendMessage+" failure=panic panic=*errors.errorString")
	assert.NotContains(t, logText(&h), "7f3a")
}

type panics struct{}

func (panics) RoundTrip(*http.Request) (*http.Response, error) { panic(errors.New("detail 7f3a")) }

// The warn is given once, so it must stay true when the same behaviour is
// treated another way later.
func TestPublish_WarnPromisesNothing(t *testing.T) {
	fresh(t)
	srv := newReportServer(t, nil)
	var h records
	autoreport(nil)
	p := srv.process()
	p.Publish(slog.New(&h), numbered(0), undoc.Via{Options: undoc.OptHTTPClient})
	undoc.WaitIdle()
	require.Empty(t, srv.bodies())
	p.Publish(slog.New(&h), numbered(0), undoc.Via{})
	undoc.WaitIdle()
	require.Len(t, srv.bodies(), 1, "sent the second time")
	require.Equal(t, 1, h.len())
	assert.Contains(t, h.attr(0, "text"), "is not sent this time")

	for i := 1; i < 25; i++ {
		p.Publish(slog.New(&h), numbered(i), undoc.Via{})
		undoc.WaitIdle()
	}
	require.Len(t, srv.bodies(), 20)
	assert.Contains(t, h.attr(24, "text"), "may send this report, within its limits", "the limit dropped it")
}

// A repeat is told by its signature: the payload is not parsed again.
func TestPublish_RepeatsAreCheap(t *testing.T) {
	fresh(t)
	srv := newReportServer(t, nil)
	autoreport(func(*undoc.Report) {})
	p := srv.process()
	publish := func(rep *undoc.Report) (validated int) {
		before := undoc.Validated()
		p.Publish(silent, rep, undoc.Via{})
		undoc.WaitIdle()

		return undoc.Validated() - before
	}
	assert.Equal(t, 1, publish(numbered(0)))
	undoc.ForgetStarted()
	assert.Zero(t, publish(numbered(0)), "already sent")
	assert.False(t, undoc.Started(), "and no goroutine")

	hit := undoc.NewEnumHit(undoc.PathOf("IvanPetrenko"), "newCard")
	outside := registry().Build(testEnv, undoc.UnknownValue, whereClientInfo, undoc.DecodedAsUnknown,
		undoc.SeenParts{Client: undoc.ClientPersonal, Attempt: 1, Status: 200}, &hit, nil)
	assert.Equal(t, 1, publish(outside))
	assert.Zero(t, publish(outside), "found outside the vocabulary before")

	for i := 1; i < 30; i++ {
		publish(numbered(i))
	}
	require.Len(t, srv.bodies(), 18+1, "two of the twenty places went to the reports above")
	assert.Zero(t, publish(numbered(29)), "the hour is full")
	p.Now = sendDay.Add(time.Hour)
	assert.Equal(t, 1, publish(numbered(29)))
	assert.Len(t, srv.bodies(), 20)
}

// Consent withdrawn between the decision and the send: a goroutine may
// start late.
func TestDeliver_ConsentWithdrawn(t *testing.T) {
	fresh(t)
	srv := newReportServer(t, nil)
	rep := numbered(0)
	autoreport(nil)
	require.True(t, srv.process().Begin(rep))
	undoc.Configure(nil)
	srv.process().Deliver(silent, rep)
	assert.Empty(t, srv.bodies())

	autoreport(nil)
	srv.process().Publish(silent, rep, undoc.Via{})
	undoc.WaitIdle()
	assert.Len(t, srv.bodies(), 1, "not marked as sent, so it goes once there is consent again")
}

// Publish itself uses the real clock for the hour.
func TestPublish_Now(t *testing.T) {
	fresh(t)
	undoc.Configure(&undoc.Settings{OnReport: func(*undoc.Report) {}})
	before := time.Now()
	undoc.Publish(silent, numbered(0), undoc.Via{})
	undoc.WaitIdle()
	at := undoc.WindowStart()
	assert.False(t, at.Before(before) || at.After(time.Now()), "%s", at)
}

// The environment is read once per process, so the send runs in another
// one. The host does not exist: only a proxy can answer for it.
func TestPublish_ProxyOfTheEnvironment(t *testing.T) {
	const child = "UNDOC_TEST_PROXY_CHILD"
	if os.Getenv(child) != "" {
		undoc.ResetForTests()
		autoreport(nil)
		undoc.Process{URL: "http://reports.invalid/report/v1", Now: sendDay, Timeout: time.Minute}.
			Publish(silent, numbered(0), undoc.Via{})
		undoc.WaitIdle()

		return
	}
	proxy := newReportServer(t, nil)
	cmd := exec.Command(os.Args[0], "-test.run=^TestPublish_ProxyOfTheEnvironment$")
	// With -race a process sleeps a second before it ends.
	cmd.Env = append(os.Environ(), child+"=1", "GORACE=atexit_sleep_ms=0", "HTTP_PROXY="+proxy.URL, "http_proxy="+proxy.URL, "NO_PROXY=", "no_proxy=")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	require.Len(t, proxy.requests(), 1)
	assert.Contains(t, proxy.requests()[0], "POST http://reports.invalid/report/v1 HTTP/1.1")
	assert.Equal(t, []string{string(numbered(0).JSON())}, proxy.bodies())
}
