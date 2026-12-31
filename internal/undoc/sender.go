package undoc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"regexp"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ReportURL is where reports go with Autoreport: the Worker of monobank-rs.
// It only stores a report; a job of its own opens or updates the issues once
// an hour, at most five new ones a day. It answers 503 when its queue is full
// or it could not store the report.
const ReportURL = "https://monobank.ishawyha.dev/report/v1"

// reportURL is ReportURL but in this package's own tests, which replace it
// so that no mistake in them can reach the server.
var reportURL = ReportURL

const (
	// sendTimeout bounds one send, from the dial to the end of the answer.
	sendTimeout = 5 * time.Second
	// maxAnswer is how much of the server's answer is read. Nothing in it is
	// used.
	maxAnswer = 1 << 10
)

// SendMessage is the message of the Debug record of a failed send.
const SendMessage = "monobank: a report of undocumented API behaviour was not sent"

// slots are the goroutines that deliver reports: two at a time.
var slots = make(chan struct{}, 2)

// program is what kind of build is running, as far as sending depends on
// it.
type program struct {
	// test is a test binary, goRun one that go run started, and debug one
	// built for a debugger or with the race, memory or address sanitizer.
	test, goRun, debug bool
}

var thisProgram = sync.OnceValue(func() program {
	info, _ := debug.ReadBuildInfo()
	exe, _ := os.Executable()

	return programOf(info, exe, flag.Lookup("test.v") != nil)
})

var (
	// go run builds into $GOTMPDIR/go-build<number>/b001/exe/, or, since Go
	// 1.24, may take the program from the build cache, where its directory
	// is named after a hash.
	goRunPath = regexp.MustCompile(`[/\\]go-build\d+[/\\].*[/\\]exe[/\\][^/\\]+$|[/\\][0-9a-f]{64}-d[/\\][^/\\]+$`)
	// noOptimisation is -N in -gcflags, as debuggers build.
	noOptimisation = regexp.MustCompile(`(^|[\s=])-N($|\s)`)
)

func programOf(info *debug.BuildInfo, exe string, testFlags bool) program {
	p := program{
		test:  testFlags || strings.HasSuffix(strings.TrimSuffix(exe, ".exe"), ".test"),
		goRun: goRunPath.MatchString(exe),
	}
	if info == nil {
		return p
	}
	p.test = p.test || strings.HasSuffix(info.Path, ".test")
	for _, s := range info.Settings {
		switch s.Key {
		case "-gcflags":
			p.debug = p.debug || noOptimisation.MatchString(s.Value)
		case "-race", "-msan", "-asan":
			p.debug = p.debug || s.Value == "true"
		}
	}

	return p
}

// Via is what a report does not say about where it comes from. It is zero
// for a client's call, whose options are in the report.
type Via struct {
	// Options are those of the client a webhook receiver fetches its keys
	// with.
	Options Options
	// KeysFromBank is set by a webhook receiver whose bodies are known to
	// be the bank's: it takes its keys from the SDK's own client. Options
	// must then have what that client was built with, since a changed base
	// URL or HTTP client holds the report back. With a key provider or a
	// secret of the application it stays false, since anyone may be behind
	// that. A webhook's report without it is not sent.
	KeysFromBank bool
}

// held says why rep is not sent though Autoreport is on, or "" when it may
// be. These are all the conditions; the slots and the limits of [begin]
// come on top. The texts are for the warn and hold nothing of the report.
func held(rep *Report, via Via, p program) string {
	opts := rep.options | via.Options
	switch {
	case p.test:
		return "the program is a test binary"
	case p.goRun:
		return "the program was started by go run"
	case p.debug:
		return "the program is a debug build"
	case !validSDK(rep.env.sdk()):
		return "the SDK's version is not a release"
	case opts&(OptBaseURL|OptInsecureBaseURL) != 0:
		return "the application set the client's base URL"
	case opts&OptHTTPClient != 0:
		return "the client's HTTP client is changed"
	case rep.where == WebhookBusiness || rep.where == WebhookInstallment:
		return "the application gives the secret that the receiver checks"
	case rep.webhook() && !via.KeysFromBank:
		return "the receiver's keys do not come from the SDK's own client"
	case outside(rep):
		return "a part of it is outside the shared vocabulary"
	default:
		return ""
	}
}

// validated counts the calls of Validate in outside, for the tests.
var validated atomic.Int64

// outside reports whether the report server would refuse rep, and
// remembers the payloads it would: the same call may bring one again and
// again.
func outside(rep *Report) bool {
	key := sha256.Sum256(rep.payload)
	mu.Lock()
	_, known := st.outside[key]
	mu.Unlock()
	if known {
		return true
	}
	validated.Add(1)
	if rep.Validate(SharedVocab()) == nil {
		return false
	}
	mu.Lock()
	defer mu.Unlock()
	if st.outside == nil {
		st.outside = map[[sha256.Size]byte]struct{}{}
	}
	if len(st.outside) < maxSeen {
		st.outside[key] = struct{}{}
	}

	return true
}

// sending is what the warn says about sending.
type sending struct {
	// on is Autoreport, and held the reason the report is not sent.
	on   bool
	held string
}

// process is what [Publish] takes from the running process; tests give
// another.
type process struct {
	program program
	url     string
	now     time.Time
	timeout time.Duration
}

// Publish gives rep to everyone who should have it: the warn, once per
// process (see [Notice]), then, as the [Settings] say, OnReport and the
// report server. Call it inside [Guard], on the goroutine of the SDK call,
// with every report: it leaves out the repeats itself.
//
// l is the logger of the client, or nil. via is zero for a client's call. A
// webhook receiver must fill it: its report is sent only with
// [Via].KeysFromBank, and not with a changed base URL or HTTP client in
// [Via].Options; [held] has the other conditions.
//
// It never waits. OnReport and the send run in a goroutine of their own, at
// most two at a time, and at most 20 start in an hour. A report over a
// limit is dropped, and may go when it is seen again. With Autoreport and
// OnReport both off there is no goroutine.
func Publish(l *slog.Logger, rep *Report, via Via) {
	publish(thisProcess(), l, rep, via)
}

func thisProcess() process {
	return process{program: thisProgram(), url: reportURL, now: time.Now(), timeout: sendTimeout}
}

// publish returns why the report is not sent, "" when it may be or when
// that did not have to be found out.
func publish(p process, l *slog.Logger, rep *Report, via Via) (heldBy string) {
	if rep == nil || stopped.Load() {
		return ""
	}
	s, sig := Current(), rep.Signature()
	// Most calls end here: with a behaviour the bank repeats in every
	// answer, all is done the first time.
	todo := pending(sig, rep.value, p.now, s)
	if todo == (work{}) {
		return ""
	}
	// A copy: the warn's text depends on the settings of this moment.
	out := *rep
	out.sending.on = s.Autoreport
	if s.Autoreport && (todo.warn || todo.send) {
		out.sending.held = held(rep, via, p.program)
	}
	Notice(l, &out)
	if rep.missing || stopped.Load() || capture(&out) {
		return out.sending.held
	}
	call, send := todo.call && s.OnReport != nil, todo.send && out.sending.held == ""
	if !call && !send {
		return out.sending.held
	}
	select {
	case slots <- struct{}{}:
	default:
		return out.sending.held
	}
	if call, send = begin(sig, p.now, call, send); !call && !send {
		<-slots

		return out.sending.held
	}
	started.Store(true)
	go deliver(p, Logger(l), &out, s.OnReport, call, send)

	return out.sending.held
}

// deliver runs in a goroutine of its own and frees its slot however it
// ends. The send goes first: it is bounded in time, and OnReport is not.
func deliver(p process, l *slog.Logger, rep *Report, onReport func(*Report), call, send bool) {
	defer func() { <-slots }()
	switch {
	case !send:
	case !Current().Autoreport: // withdrawn since publish looked
		unsend(rep.Signature())
	default:
		if failure := post(p, rep); failure != nil {
			logQuietly(l, slog.LevelDebug, SendMessage, failure...)
		}
	}
	if !call {
		return
	}
	defer func() {
		if v := recover(); v != nil {
			logQuietly(l, slog.LevelWarn, "monobank: OnReport panicked", panicType(v))
		}
	}()
	onReport(rep)
}

// panicType is all that is logged of a panic: its value may hold anything.
func panicType(v any) slog.Attr { return slog.String("panic", fmt.Sprintf("%T", v)) }

// reportClient sends the reports. Nothing of the application is in it: not
// http.DefaultTransport, which the application may have changed, no hooks
// and no cookies. The proxy of the environment is used, as by the SDK's
// clients. A redirect is not followed and no connection is kept.
var reportClient = &http.Client{
	Transport: &http.Transport{
		Proxy:                  http.ProxyFromEnvironment,
		DisableKeepAlives:      true,
		DisableCompression:     true,
		MaxResponseHeaderBytes: 64 << 10,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// post sends the payload and says how it failed, if it did: the class of
// the error, the status or the type of a panic. An error's text may name a
// proxy, so it is left out.
func post(p process, rep *Report) (failure []slog.Attr) {
	defer func() {
		if v := recover(); v != nil {
			failure = []slog.Attr{slog.String("failure", "panic"), panicType(v)}
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), p.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.url, bytes.NewReader(rep.payload))
	if err != nil {
		return []slog.Attr{slog.String("failure", failureClass(err))}
	}
	req.Header.Set("Content-Type", "application/json")
	// Only what the payload says too: the clients' User-Agent has the Go
	// version, and may have the application's name.
	req.Header.Set("User-Agent", sdkName+"/"+strings.TrimPrefix(rep.env.version, "v"))
	resp, err := reportClient.Do(req)
	if err != nil {
		return []slog.Attr{slog.String("failure", failureClass(err))}
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.CopyN(io.Discard, resp.Body, maxAnswer)
	if resp.StatusCode/100 != 2 {
		return []slog.Attr{slog.String("failure", "status"), slog.Int("status", resp.StatusCode)}
	}

	return nil
}

func failureClass(err error) string {
	var (
		dns     *net.DNSError
		cert    *tls.CertificateVerificationError
		record  tls.RecordHeaderError
		alert   tls.AlertError
		timeout net.Error
	)
	switch {
	case errors.As(err, &dns):
		return "dns"
	case errors.As(err, &cert), errors.As(err, &record), errors.As(err, &alert):
		return "tls"
	case errors.As(err, &timeout) && timeout.Timeout():
		return "timeout"
	default:
		return "connection"
	}
}
