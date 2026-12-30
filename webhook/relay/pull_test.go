package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
)

const pathNext = "/relay/v1/events/next"

// pullRelay is a relay of the account "jar" with an API and no targets,
// and a key whose scope is that account.
func pullRelay(t *testing.T, api APIOptions, onError func(error)) (r *Relay, key, id string) {
	t.Helper()
	api.IngressURL = "https://relay.example/mono/hook"
	api.AdminSecret = NewSecret(adminSecret)
	r, err := New(Options{Accounts: []string{"jar", "other"}, API: &api, OnError: onError})
	require.NoError(t, err)
	key = issueForTarget(t, r, 1)
	id, _ = parseKey(key)

	return r, key, id
}

// pullNow is a pull answered without a wait.
func pullNow(t *testing.T, r *Relay, key, query string) *httptest.ResponseRecorder {
	t.Helper()

	return call(t, r.APIHandler(), http.MethodGet, pathNext+"?"+query, key, "")
}

func cursorOf(rec *httptest.ResponseRecorder) string { return rec.Header().Get("X-Mono-Relay-Cursor") }

// bankSends forwards an event of account and returns its body.
func bankSends(t *testing.T, r *Relay, account, id string) string {
	t.Helper()
	body := stmt(account, id, 100)
	require.NoError(t, r.Forward(context.Background(), delivery(t, body)))

	return body
}

// refused checks an error answer to a pull.
func refusedPull(t *testing.T, rec *httptest.ResponseRecorder, status int, code, text string) {
	t.Helper()
	assert.Equal(t, status, rec.Code)
	assert.JSONEq(t, fmt.Sprintf(`{"errCode":%q,"errText":%q}`, code, text), rec.Body.String())
	assert.Empty(t, cursorOf(rec))
}

func TestInfoNamesThePullFeature(t *testing.T) {
	r, _, _ := pullRelay(t, APIOptions{}, nil)
	rec := call(t, r.APIHandler(), http.MethodGet, "/relay/v1/info", "", "")
	assert.JSONEq(t, `{"protocol":"relay/1","features":["pull"]}`, rec.Body.String())
}

func TestOnlyARelayKeyPulls(t *testing.T) {
	r, key, _ := pullRelay(t, APIOptions{}, nil)
	refusedPull(t, pullNow(t, r, "", ""), 401, "UNAUTHORIZED", "X-Token is missing")
	refusedPull(t, pullNow(t, r, "something", ""), 403, "FORBIDDEN", "the credential is not accepted")
	refusedPull(t, pullNow(t, r, adminSecret, ""), 403, "FORBIDDEN", "only a relay key can pull events")
	refusedPull(t, pullNow(t, r, adminSecret, "wait=99"), 403, "FORBIDDEN", "only a relay key can pull events")
	assert.Empty(t, r.api.mail.keys(), "no mailbox for any of them")
	assert.Equal(t, http.StatusNoContent, pullNow(t, r, key, "").Code)
}

func TestTheAccountsTokenDoesNotPull(t *testing.T) {
	fake := &fakeBank{}
	var errs []error
	r := accountRelay(t, fake, &errs)
	refusedPull(t, pullNow(t, r, ownerToken, ""), 403, "FORBIDDEN", "only a relay key can pull events")
}

func TestPullQueryErrorsOverHTTP(t *testing.T) {
	r, key, id := pullRelay(t, APIOptions{}, nil)
	for query, text := range map[string]string{
		"x=%ff":                              textEscape,
		"wait=99&after=x&y=%zz":              textEscape,
		"wait=99&after=x":                    textAfter,
		"after=" + epoch1 + ".%2B1":          textAfter,
		"after=" + epoch1 + ".1;&wait=0":     textAfter,
		"wait=26":                            textWait,
		"wait=":                              textWait,
		"wait=1;x=2":                         textWait,
		"after=" + epoch1 + ".1&wait=0&wait": textWait,
	} {
		refusedPull(t, pullNow(t, r, key, query), 400, "BAD_REQUEST", text)
	}
	assert.NotContains(t, r.api.mail.keys(), id, "a refused query makes no mailbox")
	assert.Equal(t, http.StatusNoContent, pullNow(t, r, key, "a=1;b&wait=00").Code)
}

func TestPullsComeOneAtATimeByteForByte(t *testing.T) {
	var got errs
	r, key, _ := pullRelay(t, APIOptions{}, got.add)
	bankSends(t, r, "jar", "before")
	first := pullNow(t, r, key, "")
	assert.Equal(t, http.StatusNoContent, first.Code)
	assert.Empty(t, first.Body.String())
	assert.Empty(t, first.Header().Get("Content-Type"))
	start, ok := parseCursor(cursorOf(first))
	require.True(t, ok, cursorOf(first))
	assert.Zero(t, start.seq, "nothing from before the first pull")

	one := bankSends(t, r, "jar", "1")
	bankSends(t, r, "other", "out of scope")
	two := bankSends(t, r, "jar", "2")
	require.NoError(t, r.Forward(context.Background(), delivery(t, two)), "the bank repeats it")
	require.NoError(t, r.Forward(context.Background(), delivery(t, stmt("jar", "hops", 1), "4")))
	require.NoError(t, r.Forward(context.Background(), delivery(t, stmt("stranger", "3", 1))))

	at := func(seq uint64) string { return cursor{start.epoch, seq}.String() }
	for _, query := range []string{"", "after=" + at(0), "after=" + epoch1 + ".9"} {
		rec := pullNow(t, r, key, query)
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, one, rec.Body.String(), "until it is acknowledged")
		assert.Equal(t, at(1), cursorOf(rec))
		h := rec.Header()
		assert.Equal(t, "c2lnbg==", h.Get("X-Sign"))
		assert.Equal(t, "k1", h.Get("X-Key-Id"))
		assert.Equal(t, "application/json", h.Get("Content-Type"))
		assert.Equal(t, strconv.Itoa(len(one)), h.Get("Content-Length"))
		assert.Equal(t, "no-store", h.Get("Cache-Control"))
		assert.NotContains(t, h, HopsHeader)
	}
	rec := pullNow(t, r, key, "after="+at(1))
	assert.Equal(t, two, rec.Body.String())
	assert.Equal(t, at(2), cursorOf(rec))
	refusedPull(t, pullNow(t, r, key, "after="+at(3)), 400, "BAD_REQUEST", "the cursor is ahead of the relay")
	rec = pullNow(t, r, key, "after="+at(2)+"&wait=0")
	assert.Equal(t, http.StatusNoContent, rec.Code)
	assert.Equal(t, at(2), cursorOf(rec))
	assert.Empty(t, got.text())
}

func TestPulledEventWithoutAKeyID(t *testing.T) {
	r, key, _ := pullRelay(t, APIOptions{}, nil)
	pullNow(t, r, key, "")
	d := delivery(t, stmt("jar", "1", 1))
	d.Header.Del("X-Key-Id")
	require.NoError(t, r.Forward(context.Background(), d))
	rec := pullNow(t, r, key, "")
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.NotContains(t, rec.Header(), "X-Key-Id")
}

// A pushed target and two mailboxes share one copy of an event.
func TestMailboxesAndTargetsGetTheSameEvent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &attemptLog{answer: answerWith(ok200)}
		r := newRelay(t, Options{API: &APIOptions{IngressURL: "https://relay.example/hook"}}, l)
		k1, k2 := issueForTarget(t, r, 1), issueForTarget(t, r, 1)
		pullNow(t, r, k1, "")
		pullNow(t, r, k2, "")
		body := bankSends(t, r, "jar", "1")
		synctest.Wait()
		require.Equal(t, 1, l.count())
		assert.Equal(t, map[*forward]int{l.forwards[0]: 2}, r.api.mail.holders)
		assert.Equal(t, body, pullNow(t, r, k1, "").Body.String())
		assert.Equal(t, body, pullNow(t, r, k2, "").Body.String())
	})
}

// The accounts of the owner are read for an event that only a mailbox
// wants, and not for one that nobody does.
func TestMailboxAloneIsReasonToReadTheAccounts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		info := &fakeInfo{answer: ownerInfo}
		r, err := New(Options{Owner: info, API: &APIOptions{IngressURL: "https://relay.example/hook"}})
		require.NoError(t, err)
		key := issueForTarget(t, r, 1)
		bankSends(t, r, "jar", "1")
		assert.Zero(t, info.reads.Load(), "no target and no mailbox")
		pullNow(t, r, key, "")
		bankSends(t, r, "other", "2")
		assert.Zero(t, info.reads.Load(), "out of the key's scope")
		body := bankSends(t, r, "jar", "3")
		assert.Equal(t, int32(1), info.reads.Load())
		assert.Equal(t, body, pullNow(t, r, key, "").Body.String())
	})
}

func TestLongPollIsAnsweredByTheNextEvent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, key, _ := pullRelay(t, APIOptions{}, nil)
		start := time.Now()
		p := begin(r, http.MethodGet, pathNext+"?wait=25", key)
		time.Sleep(3 * time.Second)
		assert.False(t, p.returned())
		busy := pullNow(t, r, key, "")
		refusedPull(t, busy, 409, "PULL_IN_PROGRESS", "the key already has a pull waiting")
		assert.Equal(t, "1", busy.Header().Get("Retry-After"))
		bankSends(t, r, "other", "out of scope")
		assert.False(t, p.returned())

		body := bankSends(t, r, "jar", "1")
		<-p.done
		assert.Equal(t, 3*time.Second, time.Since(start))
		assert.Equal(t, http.StatusOK, p.rec.Code)
		assert.Equal(t, body, p.rec.Body.String())

		// The turn is free again.
		assert.Equal(t, http.StatusOK, pullNow(t, r, key, "").Code)
	})
}

func TestLongPollEndsAtExactlyItsWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, key, _ := pullRelay(t, APIOptions{}, nil)
		for query, wait := range map[string]time.Duration{
			"": 0, "wait=0": 0, "wait=1": time.Second, "wait=07": 7 * time.Second, "wait=25": 25 * time.Second,
		} {
			start := time.Now()
			rec := pullNow(t, r, key, query)
			assert.Equal(t, http.StatusNoContent, rec.Code, query)
			assert.Equal(t, wait, time.Since(start), query)
			assert.True(t, strings.HasSuffix(cursorOf(rec), ".0"), cursorOf(rec))
		}
	})
}

// The mailbox is looked at once more when the wait ends: here an event is
// put in it without the signal.
func TestLongPollLooksOnceMoreAtItsEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, key, id := pullRelay(t, APIOptions{}, nil)
		start := time.Now()
		p := begin(r, http.MethodGet, pathNext+"?wait=25", key)
		m := r.api.mail
		m.mu.Lock()
		body := stmt("jar", "1", 1)
		m.add(m.boxes[id], &forward{body: []byte(body), event: readEvent([]byte(body))})
		m.mu.Unlock()
		assert.False(t, p.returned())
		<-p.done
		assert.Equal(t, http.StatusOK, p.rec.Code)
		assert.Equal(t, 25*time.Second, time.Since(start))
	})
}

// The same when the request's context ends first.
func TestLongPollLooksOnceMoreWhenItsContextEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, key, id := pullRelay(t, APIOptions{}, nil)
		start := time.Now()
		p := begin(r, http.MethodGet, pathNext+"?wait=25", key)
		body := stmt("jar", "1", 1)
		m := r.api.mail
		m.mu.Lock()
		m.add(m.boxes[id], &forward{body: []byte(body), event: readEvent([]byte(body))})
		m.mu.Unlock()
		assert.False(t, p.returned())
		p.leave()
		<-p.done
		assert.Equal(t, http.StatusOK, p.rec.Code)
		assert.Equal(t, body, p.rec.Body.String())
		assert.Zero(t, time.Since(start))
	})
}

// An OnError that does not return holds up neither the answer of the pull
// that reports nor the next pull of the key.
func TestSlowOnErrorDoesNotKeepTheTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		called, release := make(chan struct{}), make(chan struct{})
		r, key, id := pullRelay(t, APIOptions{}, func(error) { close(called); <-release })
		pullNow(t, r, key, "")
		bankSends(t, r, "jar", "1")
		_, err := r.UpdateKey(context.Background(), id, KeyUpdate{Scope: &Filter{Accounts: []string{"other"}}})
		require.NoError(t, err)
		body := bankSends(t, r, "other", "2")
		p := begin(r, http.MethodGet, pathNext, key)
		<-called
		assert.False(t, p.returned())
		assert.True(t, p.rec.Flushed)
		assert.Equal(t, body, p.rec.Body.String())
		rec := pullNow(t, r, key, "after="+cursorOf(p.rec))
		assert.Equal(t, http.StatusNoContent, rec.Code)
		close(release)
		<-p.done
	})
}

// A pull that is refused because another waits may still have removed the
// idle mailbox of another key.
func TestRefusedPullReportsTheIdleMailboxItRemoved(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var got errs
		r, key, _ := pullRelay(t, APIOptions{}, got.add)
		idle := issueForTarget(t, r, 1)
		idleID, _ := parseKey(idle)
		pullNow(t, r, idle, "")
		bankSends(t, r, "jar", "1")
		time.Sleep(24*time.Hour - 10*time.Second)
		p := begin(r, http.MethodGet, pathNext+"?wait=25", key)
		time.Sleep(10 * time.Second)
		assert.Empty(t, got.text())
		refusedPull(t, pullNow(t, r, key, ""), 409, "PULL_IN_PROGRESS", "the key already has a pull waiting")
		assert.Equal(t, mailLoss{idleID, 1, whyIdle}.err().Error()+"\n", got.text())
		<-p.done
	})
}

func TestRevocationEndsAWaitOnceItIsSaved(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var got errs
		r, key, id := pullRelay(t, APIOptions{StateFile: filepath.Join(t.TempDir(), "relay.json")}, got.add)
		w := holdWrites(r)
		start := time.Now()
		p := begin(r, http.MethodGet, pathNext+"?wait=25", key)
		time.Sleep(time.Second)
		revoked := make(chan error, 1)
		go func() { revoked <- r.RevokeKey(context.Background(), id) }()
		<-w.started
		assert.False(t, p.returned(), "the state file does not have it yet")
		bankSends(t, r, "jar", "1")
		assert.False(t, p.returned(), "a key being revoked gets no events")
		w.letGo()
		require.NoError(t, <-revoked)
		<-p.done
		assert.Equal(t, time.Second, time.Since(start), "not at the end of its wait")
		refusedPull(t, p.rec, 403, "FORBIDDEN", "the credential is not accepted")
		assert.Empty(t, r.api.mail.keys())
		assert.Equal(t, mailLoss{id, 1, whyKeyGone}.err().Error()+"\n", got.text())
	})
}

func TestRevocationThatIsNotSavedKeepsTheMailbox(t *testing.T) {
	r, key, id := pullRelay(t, APIOptions{StateFile: filepath.Join(t.TempDir(), "relay.json")}, nil)
	pullNow(t, r, key, "")
	body := bankSends(t, r, "jar", "1")
	r.api.write = func(string, []byte) error { return errors.New("disk full") }
	require.Error(t, r.RevokeKey(context.Background(), id))
	assert.Equal(t, body, pullNow(t, r, key, "").Body.String())
}

func TestRevokedKeyWithEventsIsReported(t *testing.T) {
	var got errs
	r, key, id := pullRelay(t, APIOptions{}, got.add)
	pullNow(t, r, key, "")
	bankSends(t, r, "jar", "1")
	bankSends(t, r, "jar", "2")
	require.NoError(t, r.RevokeKey(context.Background(), id))
	assert.Equal(t, mailLoss{id, 2, whyKeyGone}.err().Error()+"\n", got.text())
}

// A key revoked after its credential was accepted gets no mailbox.
func TestPullOfAKeyJustRevokedMakesNoMailbox(t *testing.T) {
	r, key, id := pullRelay(t, APIOptions{}, nil)
	info, ok := r.api.checkKey(id, key, time.Now())
	require.True(t, ok)
	require.NoError(t, r.RevokeKey(context.Background(), id))
	rec := httptest.NewRecorder()
	r.pull(rec, httptest.NewRequest(http.MethodGet, pathNext, http.NoBody), credential{kind: credKey, key: info})
	refusedPull(t, rec, 403, "FORBIDDEN", "the credential is not accepted")
	assert.Empty(t, r.api.mail.keys())
}

func expiringKey(t *testing.T, r *Relay, in time.Duration) (key, id string) {
	t.Helper()
	k, err := r.IssueKey(context.Background(), KeyRequest{ExpiresAt: time.Now().Add(in)})
	require.NoError(t, err)

	return k.Key.Reveal(), k.Info.ID
}

func TestKeyThatExpiresDuringAWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var got errs
		r, _, _ := pullRelay(t, APIOptions{}, got.add)
		key, id := expiringKey(t, r, 10*time.Second)
		start := time.Now()
		p := begin(r, http.MethodGet, pathNext+"?wait=20", key)
		time.Sleep(15 * time.Second)
		bankSends(t, r, "jar", "1")
		assert.False(t, p.returned(), "no event for an expired key")
		<-p.done
		assert.Equal(t, 20*time.Second, time.Since(start))
		refusedPull(t, p.rec, 403, "FORBIDDEN", "the credential is not accepted")
		assert.Equal(t, []string{id}, r.api.mail.keys(), "until the next change")

		// The next change of the keys drops the expired one.
		_, err := r.IssueKey(context.Background(), KeyRequest{})
		require.NoError(t, err)
		assert.Empty(t, r.api.mail.keys())
		assert.Empty(t, got.text())
	})
}

func TestChangeThatDropsAnExpiredKeyEndsItsWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, _, _ := pullRelay(t, APIOptions{}, nil)
		key, _ := expiringKey(t, r, 10*time.Second)
		start := time.Now()
		p := begin(r, http.MethodGet, pathNext+"?wait=20", key)
		time.Sleep(12 * time.Second)
		_, err := r.IssueKey(context.Background(), KeyRequest{})
		require.NoError(t, err)
		<-p.done
		assert.Equal(t, 12*time.Second, time.Since(start))
		refusedPull(t, p.rec, 403, "FORBIDDEN", "the credential is not accepted")
	})
}

func TestShutdownEndsAWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var got errs
		r, key, _ := pullRelay(t, APIOptions{}, got.add)
		full := issueForTarget(t, r, 1)
		fullID, _ := parseKey(full)
		pullNow(t, r, full, "")
		bankSends(t, r, "jar", "1")
		start := time.Now()
		p := begin(r, http.MethodGet, pathNext+"?wait=25", key)
		time.Sleep(time.Second)
		require.NoError(t, r.Shutdown(context.Background()))
		<-p.done
		assert.Equal(t, time.Second, time.Since(start))
		refusedPull(t, p.rec, 503, "SHUTTING_DOWN", "the relay is stopping")
		assert.Equal(t, mailLoss{fullID, 1, whyStopped}.err().Error()+"\n", got.text())

		refusedPull(t, pullNow(t, r, key, "wait=25"), 503, "SHUTTING_DOWN", "the relay is stopping")
		// One that passed the first check of the stop flag before Shutdown.
		id, _ := parseKey(key)
		info, ok := r.api.checkKey(id, key, time.Now())
		require.True(t, ok)
		rec := httptest.NewRecorder()
		r.pull(rec, httptest.NewRequest(http.MethodGet, pathNext, http.NoBody), credential{kind: credKey, key: info})
		refusedPull(t, rec, 503, "SHUTTING_DOWN", "the relay is stopping")
		assert.Empty(t, r.api.mail.keys())
	})
}

// Shutdown wakes the pulls first, not once the queues have drained.
func TestShutdownEndsAWaitBeforeTheQueuesAreEmpty(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &attemptLog{answer: untilCancelled}
		r := newRelay(t, Options{API: &APIOptions{IngressURL: "https://relay.example/hook"}}, l)
		key := issueForTarget(t, r, 1)
		bankSends(t, r, "other", "1")
		p := begin(r, http.MethodGet, pathNext+"?wait=25", key)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		start := time.Now()
		done := make(chan struct{})
		go func() { _ = r.Shutdown(ctx); close(done) }()
		<-p.done
		assert.Zero(t, time.Since(start))
		<-done
		assert.Equal(t, 5*time.Second, time.Since(start))
	})
}

func TestClientThatLeavesFreesTheTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, key, _ := pullRelay(t, APIOptions{}, nil)
		start := time.Now()
		p := begin(r, http.MethodGet, pathNext+"?wait=25", key)
		assert.Equal(t, http.StatusConflict, pullNow(t, r, key, "").Code)
		p.leave()
		<-p.done
		assert.Zero(t, time.Since(start))
		assert.Equal(t, http.StatusNoContent, pullNow(t, r, key, "").Code)
	})
}

// writeHook calls write before the answer's body is written.
type writeHook struct {
	*httptest.ResponseRecorder
	write func()
}

func (w writeHook) Write(b []byte) (int, error) {
	w.write()

	return w.ResponseRecorder.Write(b)
}

// The client may ask again as soon as it has the answer, and one that
// reads slowly holds nothing.
func TestTurnIsOverBeforeTheAnswerIsWritten(t *testing.T) {
	r, key, _ := pullRelay(t, APIOptions{}, nil)
	pullNow(t, r, key, "")
	bankSends(t, r, "jar", "1")
	written := false
	req := httptest.NewRequest(http.MethodGet, pathNext, http.NoBody)
	req.Header.Set(tokenHeader, key)
	r.APIHandler().ServeHTTP(writeHook{httptest.NewRecorder(), func() {
		written = true
		assert.Equal(t, http.StatusOK, pullNow(t, r, key, "").Code)
	}}, req)
	assert.True(t, written)
}

func TestScopeIsAskedAtThePull(t *testing.T) {
	var got errs
	r, key, id := pullRelay(t, APIOptions{}, got.add)
	epoch, _, _ := strings.Cut(cursorOf(pullNow(t, r, key, "")), ".")
	bankSends(t, r, "jar", "1")
	bankSends(t, r, "jar", "2")
	_, err := r.UpdateKey(context.Background(), id, KeyUpdate{Scope: &Filter{Accounts: []string{"other"}}})
	require.NoError(t, err)
	other := bankSends(t, r, "other", "3")
	rec := pullNow(t, r, key, "after="+epoch+".0")
	assert.Equal(t, other, rec.Body.String())
	assert.Equal(t, epoch+".3", cursorOf(rec))
	assert.Equal(t, mailLoss{id, 2, whyScope}.err().Error()+"\n", got.text())
}

func TestMaxPullBytes(t *testing.T) {
	size := int64(len(stmt("jar", "1", 100)))
	var got errs
	r, key, id := pullRelay(t, APIOptions{MaxPullBytes: size * 3 / 2}, got.add)
	epoch, _, _ := strings.Cut(cursorOf(pullNow(t, r, key, "")), ".")
	bankSends(t, r, "jar", "1")
	assert.Empty(t, got.text())
	bankSends(t, r, "jar", "2")
	three := bankSends(t, r, "jar", "3")
	rec := pullNow(t, r, key, "after="+epoch+".0")
	assert.Equal(t, three, rec.Body.String())
	assert.Equal(t, epoch+".3", cursorOf(rec))
	assert.Equal(t, strings.Repeat(mailLoss{id, 1, whyBytes}.err().Error()+"\n", 2), got.text())
}

func TestMaxPullBytesOption(t *testing.T) {
	build := func(n int64) (*Relay, error) {
		return New(Options{AnyAccount: true, API: &APIOptions{IngressURL: "https://relay.example/hook", MaxPullBytes: n}})
	}
	r, err := build(0)
	require.NoError(t, err)
	assert.Equal(t, int64(64<<20), r.api.mail.maxBytes)
	r, err = build(1)
	require.NoError(t, err)
	assert.Equal(t, int64(1), r.api.mail.maxBytes)
	_, err = build(-1)
	require.ErrorIs(t, err, ErrInvalidAPIOptions)
	assert.ErrorContains(t, err, "MaxPullBytes")
	assert.Contains(t, fmt.Sprintf("%v", APIOptions{MaxPullBytes: 4096}), "maxPullBytes:4096")
	assert.Contains(t, fmt.Sprintf("%v", APIOptions{BodyTimeout: 3 * time.Second}), "bodyTimeout:3s")
}

// The handler knows how large an event may be, so it refuses a relay whose
// mailboxes could not hold one.
func TestHandlerRefusesMaxPullBytesBelowItsMaxBodyBytes(t *testing.T) {
	handler := func(maxPull, maxBody int64, api bool) error {
		opts := Options{AnyAccount: true}
		if api {
			opts.API = &APIOptions{IngressURL: "https://relay.example/hook", MaxPullBytes: maxPull}
		}
		r, err := New(opts)
		require.NoError(t, err)
		_, err = webhook.NewHandler(context.Background(), webhook.Options{
			Keys: bankKeys{}, OnEvent: func(context.Context, *webhook.Response) error { return nil },
			Relay: r, MaxBodyBytes: maxBody,
		})

		return err
	}
	for _, tt := range []struct {
		maxPull, maxBody int64
		ok               bool
	}{
		{4095, 4096, false},
		{4096, 4096, true},
		{webhook.DefaultMaxBodyBytes - 1, 0, false},
		{webhook.DefaultMaxBodyBytes, 0, true},
		{webhook.DefaultMaxBodyBytes - 1, -1, false},
		{0, 0, true},
		{0, 64 << 20, true},
		{0, 64<<20 + 1, false},
	} {
		err := handler(tt.maxPull, tt.maxBody, true)
		if tt.ok {
			assert.NoError(t, err, "%+v", tt)
		} else {
			require.ErrorIs(t, err, ErrInvalidAPIOptions, "%+v", tt)
			assert.ErrorContains(t, err, "MaxPullBytes")
		}
	}
	assert.NoError(t, handler(0, 1<<40, false), "without the API there are no mailboxes")
}

// OnError is called with none of the relay's locks held, so it may use the
// relay itself.
func TestMailboxReportsHoldNoLock(t *testing.T) {
	var r *Relay
	reports, inHook := 0, false
	r, key, id := pullRelay(t, APIOptions{}, func(error) {
		if inHook { // what the hook itself causes
			return
		}
		inHook = true
		defer func() { inHook = false }()
		reports++
		if r.Stopping() {
			_, err := r.Keys()
			assert.NoError(t, err)

			return
		}
		k := issueForTarget(t, r, 1)
		assert.Equal(t, http.StatusNoContent, pullNow(t, r, k, "").Code)
		bankSends(t, r, "jar", fmt.Sprint("hook", reports))
		kid, _ := parseKey(k)
		assert.NoError(t, r.RevokeKey(context.Background(), kid))
	})
	r.api.mail.maxEvents = 1
	pullNow(t, r, key, "")
	bankSends(t, r, "jar", "1")
	assert.Zero(t, reports)
	bankSends(t, r, "jar", "2")
	assert.Equal(t, 1, reports, "a push")

	_, err := r.UpdateKey(context.Background(), id, KeyUpdate{Scope: &Filter{Accounts: []string{"other"}}})
	require.NoError(t, err)
	assert.Equal(t, http.StatusNoContent, pullNow(t, r, key, "").Code)
	assert.Equal(t, 2, reports, "a pull")

	bankSends(t, r, "other", "3")
	require.NoError(t, r.RevokeKey(context.Background(), id))
	assert.Equal(t, 3, reports, "a revocation")

	pullNow(t, r, issueForTarget(t, r, 1), "")
	bankSends(t, r, "jar", "4")
	require.NoError(t, r.Shutdown(context.Background()))
	assert.Equal(t, 4, reports, "Shutdown")
}

func TestIdleMailboxesAreReportedByAPull(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var got errs
		r, key, id := pullRelay(t, APIOptions{}, got.add)
		old := cursorOf(pullNow(t, r, key, ""))
		bankSends(t, r, "jar", "1")
		time.Sleep(24 * time.Hour)
		rec := pullNow(t, r, key, "after="+old)
		assert.Equal(t, http.StatusNoContent, rec.Code)
		assert.NotEqual(t, old, cursorOf(rec), "a new epoch")
		assert.True(t, strings.HasSuffix(cursorOf(rec), ".0"))
		assert.Equal(t, mailLoss{id, 1, whyIdle}.err().Error()+"\n", got.text())
	})
}

// A mailbox is not state: another process with the same file starts anew.
func TestMailboxIsNotInTheStateFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.json")
	r, key, _ := pullRelay(t, APIOptions{StateFile: path}, nil)
	first := cursorOf(pullNow(t, r, key, ""))
	bankSends(t, r, "jar", "1")
	require.NoError(t, r.Shutdown(context.Background()))
	next, err := New(Options{Accounts: []string{"jar"}, API: &APIOptions{
		IngressURL: "https://relay.example/mono/hook", StateFile: path,
	}})
	require.NoError(t, err)
	rec := pullNow(t, next, key, "after="+first)
	assert.Equal(t, http.StatusNoContent, rec.Code)
	assert.NotEqual(t, first, cursorOf(rec))
}

// pullServer serves the API with timeouts shorter than a wait.
func pullServer(t *testing.T, r *Relay, h2 bool, timeout time.Duration) *httptest.Server {
	t.Helper()
	srv := httptest.NewUnstartedServer(r.APIHandler())
	srv.Config.WriteTimeout, srv.Config.ReadTimeout = timeout, timeout
	srv.EnableHTTP2 = h2
	srv.StartTLS()
	t.Cleanup(srv.Close)

	return srv
}

func getNext(ctx context.Context, srv *httptest.Server, key, query string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+pathNext+"?"+query, http.NoBody)
	if err != nil {
		return nil, err
	}
	req.Header.Set(tokenHeader, key)

	return srv.Client().Do(req)
}

func TestWaitIsLongerThanTheServersTimeouts(t *testing.T) {
	for _, h2 := range []bool{false, true} {
		t.Run(fmt.Sprintf("h2=%t", h2), func(t *testing.T) {
			t.Parallel()
			r, key, _ := pullRelay(t, APIOptions{}, nil)
			srv := pullServer(t, r, h2, 300*time.Millisecond)
			for range 2 { // the second on the connection of the first
				start := time.Now()
				resp, err := getNext(t.Context(), srv, key, "wait=1")
				require.NoError(t, err)
				require.NoError(t, resp.Body.Close())
				assert.Equal(t, http.StatusNoContent, resp.StatusCode)
				assert.GreaterOrEqual(t, time.Since(start), time.Second)
				assert.Equal(t, h2, resp.ProtoMajor == 2)
			}
		})
	}
}

// deadlineRecorder keeps the deadlines a handler sets.
type deadlineRecorder struct {
	*httptest.ResponseRecorder
	read, write []time.Time
}

func (d *deadlineRecorder) SetReadDeadline(at time.Time) error {
	d.read = append(d.read, at)

	return nil
}

func (d *deadlineRecorder) SetWriteDeadline(at time.Time) error {
	d.write = append(d.write, at)

	return nil
}

func TestPullMovesOnlyTheDeadlinesTheServerHas(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, key, _ := pullRelay(t, APIOptions{}, nil)
		serve := func(srv *http.Server) *deadlineRecorder {
			req := httptest.NewRequest(http.MethodGet, pathNext+"?wait=20", http.NoBody)
			req.Header.Set(tokenHeader, key)
			if srv != nil {
				req = req.WithContext(context.WithValue(req.Context(), http.ServerContextKey, srv))
			}
			rec := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
			r.APIHandler().ServeHTTP(rec, req)
			assert.Equal(t, http.StatusNoContent, rec.Code)

			return rec
		}
		for _, srv := range []*http.Server{nil, {}} {
			rec := serve(srv)
			assert.Empty(t, rec.read, "no deadline where there was none")
			assert.Empty(t, rec.write)
		}
		start := time.Now()
		rec := serve(&http.Server{WriteTimeout: 10 * time.Second})
		assert.Equal(t, []time.Time{start.Add(21 * time.Second)}, rec.write)
		assert.Empty(t, rec.read)
		start = time.Now()
		rec = serve(&http.Server{ReadTimeout: 10 * time.Second, WriteTimeout: time.Minute})
		assert.Equal(t, []time.Time{start.Add(21 * time.Second)}, rec.read)
		assert.Equal(t, []time.Time{start.Add(time.Minute)}, rec.write, "never shorter")
		start = time.Now()
		rec = serve(&http.Server{ReadTimeout: time.Minute})
		assert.Equal(t, []time.Time{start.Add(time.Minute)}, rec.read, "never shorter")
	})
}

func TestClosedConnectionFreesTheTurn(t *testing.T) {
	r, key, id := pullRelay(t, APIOptions{}, nil)
	srv := pullServer(t, r, false, 0)
	ctx, cancel := context.WithCancel(t.Context())
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		if resp, err := getNext(ctx, srv, key, "wait=25"); err == nil {
			_ = resp.Body.Close()
		}
	}()
	busy := func() bool {
		m := r.api.mail
		m.mu.Lock()
		defer m.mu.Unlock()

		return m.boxes[id] != nil && m.boxes[id].busy
	}
	eventually(t, busy)
	cancel()
	<-gone
	eventually(t, func() bool { return !busy() })
}

// An event from the bank reaches a program that pulls it, which checks the
// bank's signature with the handler it would use for the bank.
func TestPulledEventIsVerifiedLikeTheBanks(t *testing.T) {
	h, r := relayPullHandler(t)
	key := issueForTarget(t, r, 1)
	srv := pullServer(t, r, false, 0)
	next := func(query string) (*http.Response, string) {
		resp, err := getNext(t.Context(), srv, key, query)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)

		return resp, string(body)
	}
	resp, _ := next("")
	at := resp.Header.Get("X-Mono-Relay-Cursor")

	waiting := make(chan struct{})
	go func() {
		defer close(waiting)
		time.Sleep(50 * time.Millisecond)
		assert.Equal(t, 200, serveBank(h, fromBank(t, stmt("jar", "tx1", 5))))
	}()
	var events []*webhook.Response
	receiver, err := webhook.NewHandler(t.Context(), webhook.Options{
		Keys:    bankKeys{},
		OnEvent: func(_ context.Context, e *webhook.Response) error { events = append(events, e); return nil },
	})
	require.NoError(t, err)
	resp, body := next("wait=25&after=" + at)
	<-waiting
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, int64(len(body)), resp.ContentLength)
	in := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	in.Header.Set("X-Sign", resp.Header.Get("X-Sign"))
	in.Header.Set("X-Key-Id", resp.Header.Get("X-Key-Id"))
	assert.Equal(t, http.StatusOK, serveBank(receiver, in))
	require.Len(t, events, 1)
	assert.Equal(t, "tx1", events[0].Data.Transaction.ID)

	resp, _ = next("after=" + resp.Header.Get("X-Mono-Relay-Cursor"))
	assert.Equal(t, http.StatusNoContent, resp.StatusCode)
}

func relayPullHandler(t *testing.T) (*webhook.Handler, *Relay) {
	t.Helper()
	r, err := New(Options{Accounts: []string{"jar"}, API: &APIOptions{IngressURL: "https://relay.example/hook"}})
	require.NoError(t, err)
	h, err := webhook.NewHandler(t.Context(), webhook.Options{
		Keys: bankKeys{}, Relay: r, OnEvent: func(context.Context, *webhook.Response) error { return nil },
	})
	require.NoError(t, err)

	return h, r
}

// Events, pulls, a revocation and Shutdown at once: the puller gets every
// event of its key, in order and without a gap.
func TestPullsWhileEventsArrive(t *testing.T) {
	r, key, _ := pullRelay(t, APIOptions{}, nil)
	other := issueForTarget(t, r, 1)
	otherID, _ := parseKey(other)
	last := cursorOf(pullNow(t, r, key, ""))
	const senders, each = 4, 50
	var wg sync.WaitGroup
	for s := range senders {
		wg.Go(func() {
			for i := range each {
				body := stmt("jar", fmt.Sprintf("%d-%d", s, i), 1)
				if err := r.Forward(context.Background(), delivery(t, body)); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Go(func() {
		for range 20 {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, pathNext, http.NoBody)
			req.Header.Set(tokenHeader, other)
			r.APIHandler().ServeHTTP(rec, req)
		}
		if err := r.RevokeKey(context.Background(), otherID); err != nil {
			t.Error(err)
		}
	})
	seen := map[string]bool{}
	for want := uint64(1); want <= senders*each; want++ {
		rec := pullNow(t, r, key, "wait=25&after="+last)
		require.Equal(t, http.StatusOK, rec.Code)
		last = cursorOf(rec)
		c, ok := parseCursor(last)
		require.True(t, ok)
		require.Equal(t, want, c.seq)
		var e struct {
			Data struct {
				StatementItem struct {
					ID string `json:"id"`
				} `json:"statementItem"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &e))
		seen[e.Data.StatementItem.ID] = true
	}
	assert.Len(t, seen, senders*each)
	wg.Wait()
	require.NoError(t, r.Shutdown(context.Background()))
}
