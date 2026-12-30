package undoc

import (
	"os"
	"testing"
	"time"
)

// No test of this package may reach the report server, even when a
// condition that holds a report back is broken.
func TestMain(m *testing.M) {
	reportURL = "http://127.0.0.1:0/report/v1"
	os.Exit(m.Run())
}

func TestWindow(t *testing.T) {
	t0 := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	var w window
	for i := range 3 {
		if !w.take(t0.Add(time.Duration(i)*time.Minute), 3) {
			t.Fatalf("send %d refused", i)
		}
	}
	if w.take(t0.Add(59*time.Minute), 3) {
		t.Fatal("a fourth send within the hour")
	}
	if !w.take(t0.Add(time.Hour), 3) {
		t.Fatal("no new window after an hour")
	}
	if w.start != t0.Add(time.Hour) || w.count != 1 {
		t.Fatalf("window %v %d", w.start, w.count)
	}
}

func TestWindow_ClockGoesBack(t *testing.T) {
	t0 := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	var w window
	for range 3 {
		if !w.take(t0, 3) {
			t.Fatal("send refused")
		}
	}
	// The window is full. Without a new window, a clock set back would
	// keep it closed until the clock passes the old start plus an hour.
	back := t0.Add(-time.Minute)
	if !w.take(back, 3) {
		t.Fatal("a clock that went back does not open a new window")
	}
	if w.start != back || w.count != 1 {
		t.Fatalf("window %v %d", w.start, w.count)
	}
}

func TestBegin(t *testing.T) {
	ResetForTests()
	t.Cleanup(ResetForTests)
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	check := func(sig string, at time.Time, call, send, wantCall, wantSend bool) {
		t.Helper()
		if c, s := begin(sig, at, call, send); c != wantCall || s != wantSend {
			t.Fatalf("%s: call %t, send %t", sig, c, s)
		}
	}
	check("a", now, false, false, false, false)
	check("a", now, false, true, false, true)
	check("a", now, false, true, false, false)
	check("a", now, true, true, true, false)
	check("a", now, true, true, false, false)
	check("b", now, true, true, true, true)
	if st.window.count != 3 {
		t.Fatalf("%d places taken; a call and a send together take one", st.window.count)
	}
	for i := st.window.count; i < 20; i++ {
		check(string(rune('a'+i)), now, false, true, false, true)
	}
	check("over", now, true, true, false, false)
	check("over", now.Add(time.Hour), true, true, true, true)

	for _, call := range []bool{true, false} {
		ResetForTests()
		full := map[string]struct{}{}
		for i := range maxSeen {
			full[string(rune(0x1000+i))] = struct{}{}
		}
		if call {
			st.called = full
		} else {
			st.sent = full
		}
		check("new", now, true, true, !call, call)
	}
}

func TestPending(t *testing.T) {
	ResetForTests()
	t.Cleanup(ResetForTests)
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	both := Settings{Autoreport: true, OnReport: func(*Report) {}}
	check := func(value string, s Settings, want work) {
		t.Helper()
		if got := pending("a", value, now, s); got != want {
			t.Fatalf("%+v, want %+v", got, want)
		}
	}
	check("v", Settings{}, work{warn: true})
	check("v", both, work{warn: true, call: true, send: true})
	put(&st.warned, warnKey("a", "v"))
	check("v", both, work{call: true, send: true})
	begin("a", now, true, false)
	check("v", both, work{send: true})
	begin("a", now, false, true)
	check("v", both, work{})
	check("another value", both, work{warn: true})
}
