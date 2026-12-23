package undoc_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
)

// fresh starts each test with the process state of a new process.
func fresh(t *testing.T) {
	t.Helper()
	undoc.ResetForTests()
	t.Cleanup(undoc.ResetForTests)
}

// records keeps every log record a test logger receives.
type records struct {
	mu   sync.Mutex
	recs []slog.Record
}

func (r *records) Enabled(context.Context, slog.Level) bool { return true }
func (r *records) Handle(_ context.Context, rec slog.Record) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.recs = append(r.recs, rec)

	return nil
}
func (r *records) WithAttrs([]slog.Attr) slog.Handler { return r }
func (r *records) WithGroup(string) slog.Handler      { return r }

func (r *records) len() int {
	r.mu.Lock()
	defer r.mu.Unlock()

	return len(r.recs)
}

// attr is the value of the attribute key in record i.
func (r *records) attr(i int, key string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out string
	r.recs[i].Attrs(func(a slog.Attr) bool {
		if a.Key == key {
			out = a.Value.String()
			return false
		}
		return true
	})

	return out
}

// panicky is a handler whose every record panics.
type panicky struct{ records }

func (p *panicky) Handle(context.Context, slog.Record) error { panic("handler") }

func unknownValue(value string) *undoc.Report {
	hit := undoc.NewEnumHit(undoc.PathOf("accounts", "[]", "type"), value)
	s := undoc.SeenParts{Client: undoc.ClientPersonal, Attempt: 1, Status: 200}

	return registry().Build(testEnv, undoc.UnknownValue, whereClientInfo, undoc.DecodedAsUnknown, s, &hit, nil)
}

func TestNotice_OncePerSignatureAndShownValue(t *testing.T) {
	fresh(t)
	var h records
	l := slog.New(&h)

	a, b := unknownValue("newCardA"), unknownValue("newCardB")
	require.Equal(t, a.Signature(), b.Signature(), "same class and length, one signature for the server")
	for range 3 {
		undoc.Notice(l, a)
		undoc.Notice(l, b)
	}
	require.Equal(t, 2, h.len(), "each shown value warns once")
	assert.Contains(t, h.attr(0, "issue"), "newCardA")
	assert.Contains(t, h.attr(1, "issue"), "newCardB")
	assert.Equal(t, "unknown-value", h.attr(0, "kind"))
	assert.Equal(t, whereClientInfo.String(), h.attr(0, "where"))
	assert.Contains(t, h.attr(0, "text"), "nothing has been sent")

	// Values the warn does not show give the same warn, so it is given once.
	undoc.Notice(l, unknownValue("1234567"))
	undoc.Notice(l, unknownValue("7654321"))
	assert.Equal(t, 3, h.len())
	assert.Equal(t, slog.LevelWarn, h.recs[2].Level)
	assert.Equal(t, undoc.WarnMessage, h.recs[2].Message)

	undoc.Notice(l, nil)
	assert.Equal(t, 3, h.len())
}

// word is the n-th distinct lowercase word of five letters.
func word(n int) string {
	b := []byte("aaaaa")
	for i := len(b) - 1; n > 0; i-- {
		b[i] = byte('a' + n%26)
		n /= 26
	}

	return string(b)
}

func TestNotice_BoundedWithOneLastWarn(t *testing.T) {
	fresh(t)
	var h records
	l := slog.New(&h)
	for i := range 1024 {
		undoc.Notice(l, unknownValue(word(i)))
	}
	require.Equal(t, 1024, h.len())
	require.False(t, undoc.Stopped())

	undoc.Notice(l, unknownValue(word(1024)))
	undoc.Notice(l, unknownValue(word(1025)))
	require.Equal(t, 1025, h.len(), "one last warn, then nothing")
	assert.Contains(t, h.attr(1024, "stopped"), "1024 distinct reports")
	assert.True(t, undoc.Stopped())

	ran := false
	undoc.Guard(l, func() { ran = true })
	assert.False(t, ran, "no report code runs once detection has stopped")
}

// call stands for an SDK call whose report code runs inside Guard.
func call(l *slog.Logger, report func()) (int, error) {
	n, err := 42, errors.New("the call's own error")
	undoc.Guard(l, report)

	return n, err
}

func TestGuard_PanicInReportCode(t *testing.T) {
	fresh(t)
	var h records
	n, err := call(slog.New(&h), func() { panic(errors.New("detail 7f3a")) })
	assert.Equal(t, 42, n)
	require.EqualError(t, err, "the call's own error")
	assert.True(t, undoc.Stopped())
	require.Equal(t, 1, h.len())
	assert.Equal(t, "*errors.errorString", h.attr(0, "panic"))
	var all strings.Builder
	h.recs[0].Attrs(func(a slog.Attr) bool { all.WriteString(a.String()); return true })
	assert.NotContains(t, all.String(), "7f3a", "only the panic's type is logged")

	// A second panic after the first is not logged: report code no longer runs.
	_, _ = call(slog.New(&h), func() { panic("again") })
	assert.Equal(t, 1, h.len())
}

func TestGuard_PanicInLogger(t *testing.T) {
	fresh(t)
	l := slog.New(&panicky{})
	n, err := call(l, func() { undoc.Notice(l, unknownValue("newCard")) })
	assert.Equal(t, 42, n)
	require.EqualError(t, err, "the call's own error")
	assert.True(t, undoc.Stopped())

	// Both the report code and the log of its panic panic.
	undoc.ResetForTests()
	assert.NotPanics(t, func() {
		_, _ = call(l, func() { panic("report") })
	})
	assert.True(t, undoc.Stopped())
}

func TestLogger(t *testing.T) {
	fresh(t)
	var def bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&def, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	// Nil everywhere: slog.Default(), read at the time of the call.
	undoc.Notice(nil, unknownValue("newCardA"))
	assert.Contains(t, def.String(), undoc.WarnMessage)

	var configured, client records
	undoc.Configure(&undoc.Settings{Logger: slog.New(&configured)})
	undoc.Notice(nil, unknownValue("newCardB"))
	undoc.Notice(slog.New(&client), unknownValue("newCardC"))
	assert.Equal(t, 1, configured.len())
	assert.Equal(t, 1, client.len(), "the caller's logger comes first")

	undoc.Configure(nil)
	_, _ = call(nil, func() { panic("x") })
	assert.Contains(t, def.String(), "panic=string", "a nil logger in Guard falls back too")
}

func TestConfigure(t *testing.T) {
	fresh(t)
	assert.Equal(t, undoc.Settings{}, undoc.Current())

	s := undoc.Settings{Autoreport: true}
	undoc.Configure(&s)
	s.Autoreport = false
	assert.True(t, undoc.Current().Autoreport, "Configure keeps a copy")

	var h records
	l := slog.New(&h)
	undoc.Notice(l, unknownValue("newCard"))
	undoc.Configure(nil)
	assert.Equal(t, undoc.Settings{}, undoc.Current())
	undoc.Notice(l, unknownValue("newCard"))
	assert.Equal(t, 1, h.len(), "a later Configure does not repeat warns")
}

func TestConcurrentUse(t *testing.T) {
	fresh(t)
	var h records
	l := slog.New(&h)
	reps := make([]*undoc.Report, 8)
	for i := range reps {
		reps[i] = unknownValue(fmt.Sprintf("value%c", 'a'+i))
	}
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			for j := range 50 {
				undoc.Configure(&undoc.Settings{Autoreport: j%2 == 0, Logger: l})
				_ = undoc.Current()
				undoc.Guard(nil, func() { undoc.Notice(nil, reps[(i+j)%len(reps)]) })
			}
		})
	}
	wg.Wait()
	assert.Equal(t, len(reps), h.len())
	assert.False(t, undoc.Stopped())
}
