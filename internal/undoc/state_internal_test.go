package undoc

import (
	"testing"
	"time"
)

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

func TestStartSend(t *testing.T) {
	ResetForTests()
	t.Cleanup(ResetForTests)
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	if !startSend("a", now) || startSend("a", now) {
		t.Fatal("a signature starts one send per process")
	}
	for i := 1; i < hourlyCap; i++ {
		if !startSend(string(rune('a'+i)), now) {
			t.Fatalf("send %d refused", i)
		}
	}
	if startSend("over", now) {
		t.Fatal("over the hourly cap")
	}
	if !startSend("over", now.Add(time.Hour)) {
		t.Fatal("refused in the next hour")
	}

	ResetForTests()
	st.sent = map[string]struct{}{}
	for i := range maxSeen {
		st.sent[string(rune(0x1000+i))] = struct{}{}
	}
	if startSend("new", now) {
		t.Fatal("the sent set is full")
	}
}
