package relay

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/banktext"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/useragent"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
)

const (
	// deliveryTimeout bounds an attempt up to the target's status line,
	// as the bank bounds its own webhooks.
	deliveryTimeout = 5 * time.Second
	// maxInFlight is how many deliveries to one target run at once.
	maxInFlight = 4
	// maxQueued is how many deliveries wait for one target; past it the
	// oldest is dropped.
	maxQueued = 1024
	// lostToRemove is how many events a target registered over HTTP has to
	// lose, besides failing for APIOptions.FailureTTL, to be removed.
	lostToRemove = 3
	// answerLimit is how much of a target's answer is read and dropped.
	answerLimit = 4 << 10
)

// retryDelays are the pauses before the second and the third attempt,
// counted from the end of the one before: the bank's own timing.
var retryDelays = [...]time.Duration{60 * time.Second, 600 * time.Second}

// sumFor is how long the events that a changed filter or scope drops are
// summed up while their target is not idle: within it every retry of the
// time of the change has come due.
var sumFor = retryDelays[len(retryDelays)-1] + deliveryTimeout

// userAgent is "monobank-relay/<version of this module>".
func userAgent() string { return "monobank-relay/" + useragent.Version() }

// forward is one event to forward, shared by the targets that get it.
type forward struct {
	// event is body as the filters read it.
	event event
	body  []byte
	sign  string
	keyID string
	// hops is the value of HopsHeader to send: what came in plus one.
	hops int
}

// job is a delivery of one event to one target.
type job struct {
	fwd       *forward
	attempts  int
	notBefore time.Time
	// place orders the jobs of a target: push gives it, a retry a new one.
	place uint64
	// lost is set when the target closed before the attempt began to send:
	// the job is counted with the queue then, or has moved to the target
	// that replaces this one. The target's mu guards it.
	lost bool
	// closes is target.closes when the last attempt began to send.
	closes int
}

// target is a destination with its queue.
type target struct {
	id string
	// client is for targets registered over HTTP and adopted ones: it
	// checks the address of every connection. nil for targets from code.
	client *http.Client
	url    string
	host   string
	filter Filter
	match  func(*webhook.Response) bool

	mu sync.Mutex
	// removed and paused keep an event chosen just before the change out
	// of the queue.
	removed bool
	paused  bool
	// why is why the target closed last, and closes how many times it did:
	// a failed attempt that began before a pause does not count, also when
	// the pause is over.
	why    string
	closes int
	// holds counts the removal and the revocation being saved, which can
	// overlap: no attempt starts while there is one, and the queue is
	// dropped only once the state file has it.
	holds    int
	waiting  []*job // oldest first, by place
	places   uint64 // the last place given
	inFlight int
	// starting are those of inFlight whose attempt has not yet decided
	// whether to send.
	starting  []*job
	delivered uint64
	dropped   uint64
	// refused counts, by reason, the events dropped because a changed filter
	// or scope no longer lets them through and not reported yet, and
	// refusedSince is when the first of them was dropped. There are none
	// without a job waiting or an attempt that has not ended: see
	// reportRefused.
	refused      map[string]int
	refusedSince time.Time
	// lastSuccess is when a delivery last succeeded, and failingSince when
	// the first one after it failed; zero for never. lost counts the events
	// given up since then, each once, whatever its attempts. It is in memory
	// only: the state file does not have it.
	lastSuccess  time.Time
	failingSince time.Time
	lost         int
	// running is whether the target's worker goroutine is alive.
	running bool
	// wake tells the worker that something changed: a new job, an
	// attempt that ended, Shutdown.
	wake chan struct{}
}

func (t *target) signal() {
	select {
	case t.wake <- struct{}{}:
	default:
	}
}

func (t *target) hold() {
	t.mu.Lock()
	t.holds++
	t.mu.Unlock()
}

func (t *target) release() {
	t.mu.Lock()
	t.holds--
	t.mu.Unlock()
	t.signal()
}

// take takes the i-th waiting job for an attempt. t.mu is held.
func (t *target) take(i int) *job {
	j := t.waiting[i]
	t.waiting = append(t.waiting[:i], t.waiting[i+1:]...)
	t.inFlight++
	t.starting = append(t.starting, j)

	return j
}

// push queues j, dropping the oldest waiting job when the queue is full;
// t.mu is held. It reports whether one was dropped.
func (t *target) push(j *job) bool {
	t.places++
	j.place = t.places

	return t.insert(j)
}

// insert puts j at its place in the queue. When the queue is full the
// oldest job, which may be j, is dropped; it reports whether one was. t.mu
// is held.
func (t *target) insert(j *job) bool {
	i := len(t.waiting)
	for i > 0 && t.waiting[i-1].place > j.place {
		i--
	}
	dropped := len(t.waiting) >= maxQueued
	if dropped {
		t.dropped++
		if i == 0 {
			return true
		}
		t.waiting[0] = nil
		t.waiting = t.waiting[1:]
		i--
	}
	t.waiting = slices.Insert(t.waiting, i, j)

	return dropped
}

// enqueue queues j for t and starts t's worker if it is not running. It
// reports whether t took j, and whether t's oldest delivery was dropped for
// it.
func (r *Relay) enqueue(t *target, j *job) (taken, dropped bool) {
	t.mu.Lock()
	if t.removed || t.paused {
		t.mu.Unlock()

		return false, false
	}
	dropped = t.push(j)
	if !t.running {
		r.start(t)
	}
	t.mu.Unlock()
	t.signal()

	return true, dropped
}

// start starts the worker of t, which has none. t.mu is held.
func (r *Relay) start(t *target) {
	t.running = true
	r.wg.Add(1)
	go r.run(t)
}

// moveUnsent moves the deliveries of from that were never attempted to the
// queue of to, which takes its place and which nobody else has yet, and
// returns the reports of those its bound drops. They keep their order, also
// those the worker has taken but whose attempt has not begun to send. What
// was attempted once stays: the old address may have processed it. Whether
// the filter and the scope let an event through is asked when its attempt is
// due, as after any change of them. api.mu is held for writing, so no event
// is queued meanwhile.
func (r *Relay) moveUnsent(from, to *target) []error {
	from.mu.Lock()
	defer from.mu.Unlock()
	var unsent []*job
	untried := func(j *job) bool {
		if j.attempts == 0 {
			unsent = append(unsent, j)
		}

		return j.attempts == 0
	}
	from.starting = slices.DeleteFunc(from.starting, untried)
	for _, j := range unsent {
		j.lost = true
	}
	from.waiting = slices.DeleteFunc(from.waiting, untried)
	slices.SortFunc(unsent, func(a, b *job) int { return cmp.Compare(a.place, b.place) })

	to.mu.Lock()
	defer to.mu.Unlock()
	var reports []error
	for _, j := range unsent {
		// A new job: the attempt that was to begin still looks at the old.
		if to.push(&job{fwd: j.fwd, notBefore: j.notBefore}) {
			reports = append(reports, queueFullError(to))
		}
	}
	// The worker of from has ended with something queued only when Shutdown
	// is out of time: it counts what is left. While that worker runs,
	// Shutdown still waits, so another may start.
	if from.running && len(to.waiting) > 0 {
		r.start(to)
	}

	return reports
}

func queueFullError(t *target) error {
	return fmt.Errorf("relay: the queue of the target at %s is full; its oldest delivery was dropped", banktext.Line(t.host))
}

// run is the worker of one target: it starts due jobs, at most
// maxInFlight at a time, and waits for retries. It ends when nothing is
// queued or in flight, or, while stopping, when nothing left is due
// before Shutdown stops waiting, or when Shutdown ran out of time. Once the
// target's key has expired it starts nothing, and drops the queue.
func (r *Relay) run(t *target) {
	defer r.wg.Done()
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for {
		// Asked first: api.mu is not taken under t.mu.
		expired := r.keyExpired(t)
		t.mu.Lock()
		if r.ctx.Err() != nil {
			// Shutdown ran out of time; it counts what is left.
			t.running = false
			t.mu.Unlock()

			return
		}
		now := time.Now()
		for !expired && t.holds == 0 && t.inFlight < maxInFlight {
			i := dueIndex(t.waiting, now)
			if i < 0 {
				break
			}
			j := t.take(i)
			r.wg.Add(1)
			go r.attempt(t, j)
		}
		if t.inFlight == 0 && (len(t.waiting) == 0 || r.letsEnd(t.waiting)) {
			t.running = false
			t.mu.Unlock()

			return
		}
		if expired && t.holds == 0 && len(t.waiting) > 0 {
			t.mu.Unlock()
			r.dropExpiredKey(t)

			continue
		}
		var next time.Time
		if !expired && t.holds == 0 && t.inFlight < maxInFlight {
			next = earliest(t.waiting)
		}
		t.mu.Unlock()

		var due <-chan time.Time
		if !next.IsZero() {
			d := time.Until(next)
			if timer == nil {
				timer = time.NewTimer(d)
			} else {
				timer.Reset(d)
			}
			due = timer.C
		}
		select {
		case <-t.wake:
		case <-due:
		case <-r.ctx.Done():
		}
		if timer != nil {
			timer.Stop()
		}
	}
}

// letsEnd reports whether a worker may end with waiting left: Shutdown
// has a deadline and none of them is due before it (those are dropped
// then). Without a deadline Shutdown waits for every retry.
func (r *Relay) letsEnd(waiting []*job) bool {
	if !r.Stopping() {
		return false
	}
	d := r.deadline.Load()
	if d == nil {
		return false
	}
	for _, j := range waiting {
		if !j.notBefore.After(*d) {
			return false
		}
	}

	return true
}

func dueIndex(waiting []*job, now time.Time) int {
	for i, j := range waiting {
		if !j.notBefore.After(now) {
			return i
		}
	}

	return -1
}

func earliest(waiting []*job) time.Time {
	var first time.Time
	for _, j := range waiting {
		if first.IsZero() || j.notBefore.Before(first) {
			first = j.notBefore
		}
	}

	return first
}

// attempt makes one attempt of j and records what came of it.
func (r *Relay) attempt(t *target, j *job) {
	defer r.wg.Done()
	defer r.reportRefused(t)
	refusal, expired := r.stillGets(t, &j.fwd.event)
	// A worker can take a job just before the hold. Recheck at
	// dispatch, without taking api.mu under t.mu.
	t.mu.Lock()
	t.starting = slices.DeleteFunc(t.starting, func(s *job) bool { return s == j })
	if j.lost || refusal != "" && !expired {
		t.inFlight--
		if !j.lost {
			t.refuse(refusal, time.Now())
		}
		t.mu.Unlock()
		t.signal()

		return
	}
	if t.holds > 0 || expired {
		// Back to its place: it is sent if the change being saved fails, or
		// gives the key more time, and else dropped with the queue.
		t.inFlight--
		full := t.insert(j)
		t.mu.Unlock()
		t.signal()
		if full {
			r.reportError(queueFullError(t))
		}

		return
	}
	j.closes = t.closes
	t.mu.Unlock()
	j.attempts++
	o := r.send(r.ctx, t, j.fwd)
	r.finish(t, j, o)
}

// refuse drops an event that t no longer gets, for reportRefused to report.
// t.mu is held.
func (t *target) refuse(why string, now time.Time) {
	t.dropped++
	if t.refused == nil {
		t.refused, t.refusedSince = make(map[string]int), now
	}
	t.refused[why]++
}

// takeRefused returns the reports of what t.refused counts, and starts the
// count anew. t.mu is held.
func (t *target) takeRefused() []error {
	var out []error
	for _, why := range slices.Sorted(maps.Keys(t.refused)) {
		out = append(out, queueDroppedError(t, t.refused[why], why))
	}
	t.refused = nil

	return out
}

// reportRefused reports what a changed filter or scope dropped, once t is
// idle, or sumFor after the first drop. The retries are due one by one, so
// this is usually one report for a change. Every attempt ends with it, and
// the last one finds t idle: nothing is left behind. It runs on the attempt,
// not on the worker: a slow OnError does not hold up the queue.
func (r *Relay) reportRefused(t *target) {
	t.mu.Lock()
	var reports []error
	if t.inFlight == 0 && len(t.waiting) == 0 || time.Since(t.refusedSince) >= sumFor {
		reports = t.takeRefused()
	}
	t.mu.Unlock()
	for _, err := range reports {
		r.reportError(err)
	}
}

// finish records what came of an attempt: done, queued again for later,
// or dropped.
func (r *Relay) finish(t *target, j *job, o outcome) {
	t.mu.Lock()
	t.inFlight--
	var report error
	registered := r.api != nil && t.client != nil
	// An attempt that Shutdown cancelled says nothing about the target, and a
	// failure does not count if its owner paused it since the attempt began.
	says := o.kind == delivered || r.ctx.Err() == nil && j.closes == t.closes
	healthChanged := says && t.noteHealth(o.kind == delivered, time.Now())
	again := o.kind == retry && j.attempts <= len(retryDelays) && r.ctx.Err() == nil
	if says && !again && o.kind != delivered {
		t.lost++
	}
	remove := registered && says && t.failingLongerThan(r.api.failureTTL, time.Now())
	switch {
	case o.kind == delivered:
		t.delivered++
	case again && (t.removed || t.paused):
		// Not in the report of the queue: it might have been delivered.
		t.dropped++
		report = fmt.Errorf("relay: events lost in flight to target %s: 1 (%s)", banktext.Line(t.id), t.why)
	case again:
		j.notBefore = time.Now().Add(retryDelays[j.attempts-1])
		if t.push(j) {
			report = queueFullError(t)
		}
	default:
		t.dropped++
		report = fmt.Errorf("relay: an event was dropped for the target at %s after %d attempts: %s",
			banktext.Line(t.host), j.attempts, o.reason)
	}
	t.mu.Unlock()
	t.signal()
	if report != nil {
		r.reportError(report)
	}
	switch {
	case remove:
		r.removeFailing(t)
	case registered && healthChanged:
		r.saveHealth()
	}
}

// noteHealth records what an attempt says about the target, and reports
// whether it began to fail or stopped failing. t.mu is held.
func (t *target) noteHealth(ok bool, now time.Time) bool {
	was := t.failingSince.IsZero()
	switch {
	case ok:
		t.lastSuccess, t.failingSince, t.lost = now, time.Time{}, 0
	case was:
		t.failingSince = now
	}

	return t.failingSince.IsZero() != was
}

// failingLongerThan reports whether every attempt of the last d failed, and
// lostToRemove events were given up meanwhile: a target that gets few events
// is not judged by one or two of them. t.mu is held.
func (t *target) failingLongerThan(d time.Duration, now time.Time) bool {
	return !t.failingSince.IsZero() && now.Sub(t.failingSince) > d && t.lost >= lostToRemove
}

func (t *target) failedFor(d time.Duration, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()

	return t.failingLongerThan(d, now)
}

type outcomeKind int

const (
	delivered outcomeKind = iota + 1
	// retry is worth another attempt: a network error, a timeout, 408,
	// 429, 5xx.
	retry
	// refused is not: any other answer.
	refused
)

// outcome is what came of one attempt. reason names what failed, never
// anything from the target's URL or answer body.
type outcome struct {
	kind   outcomeKind
	reason string
}

func classify(status int) outcome {
	reason := "HTTP " + strconv.Itoa(status)
	switch {
	case status >= 200 && status < 300:
		return outcome{kind: delivered}
	case status == http.StatusRequestTimeout || status == http.StatusTooManyRequests ||
		(status >= 500 && status <= 599):
		return outcome{kind: retry, reason: reason}
	default:
		return outcome{kind: refused, reason: reason}
	}
}

// newHTTPClient is the client of deliveries: no redirects, no proxies
// from the environment, no Accept-Encoding of its own.
func newHTTPClient() *http.Client {
	var tr *http.Transport
	if dt, ok := http.DefaultTransport.(*http.Transport); ok {
		tr = dt.Clone()
	} else {
		tr = &http.Transport{}
	}
	tr.Proxy = nil
	tr.DisableCompression = true

	return &http.Client{
		Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// post makes one POST of the bank's request to t.
func (r *Relay) post(ctx context.Context, t *target, f *forward) outcome {
	// One deadline for the connection, TLS and the status line, and what
	// is left of it for reading a little of the answer, so the
	// connection can be reused.
	ctx, cancel := context.WithTimeout(ctx, deliveryTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.url, bytes.NewReader(f.body))
	if err != nil {
		return outcome{kind: refused, reason: "the request could not be built"}
	}
	req.Header = http.Header{
		"Content-Type": {"application/json"},
		"User-Agent":   {userAgent()},
		"X-Sign":       {f.sign},
		HopsHeader:     {strconv.Itoa(f.hops)},
	}
	if f.keyID != "" {
		req.Header["X-Key-Id"] = []string{f.keyID}
	}
	client := r.client
	if t.client != nil {
		client = t.client
	}
	resp, err := client.Do(req)
	if err != nil {
		// The error names the URL: it is not reported.
		if errors.Is(err, context.DeadlineExceeded) {
			return outcome{kind: retry, reason: "timeout"}
		}

		return outcome{kind: retry, reason: "network error"}
	}
	_, _ = io.CopyN(io.Discard, resp.Body, answerLimit)
	_ = resp.Body.Close()

	return classify(resp.StatusCode)
}
