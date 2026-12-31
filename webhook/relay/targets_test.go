package relay

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
)

const hookBody = `{"webHookUrl":"https://tickets.example/hook"}`

func fakeTargets(t *testing.T, r *Relay) *atomic.Int32 {
	t.Helper()
	var gets atomic.Int32
	c := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		assert.Empty(t, req.Header.Get("X-Token"))
		assert.Equal(t, "GET", req.Method)
		gets.Add(1)
		if req.URL.Path == "/bad" {
			return answer(302, "", nil), nil
		}
		return answer(200, "", nil), nil
	})}
	r.api.strictClient = c
	r.api.privilegedClient = c
	return &gets
}

func issueForTarget(t *testing.T, r *Relay, n int) string {
	t.Helper()
	k, err := r.IssueKey(t.Context(), KeyRequest{Name: "desk", Scope: Filter{Accounts: []string{"jar"}}, MaxTargets: n})
	require.NoError(t, err)
	return k.Key.Reveal()
}

func TestSDKRegistersReadsAndClearsSlot(t *testing.T) {
	r := adminRelay(t)
	gets := fakeTargets(t, r)
	key := issueForTarget(t, r, 1)
	srv := httptest.NewTLSServer(r.APIHandler())
	defer srv.Close()
	c := personal.New(key, monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()))
	defer c.Close()
	check := func(raw string) {
		t.Helper()
		info, err := c.ClientInfo(t.Context())
		require.NoError(t, err)
		assert.Equal(t, raw, info.WebHookURL)
		assert.Equal(t, "desk", info.Name)
		assert.Empty(t, info.Accounts)
	}
	for _, raw := range []string{"https://tickets.example/hook", "https://second.example/hook"} {
		require.NoError(t, c.SetWebHook(t.Context(), raw))
		check(raw)
	}
	require.NoError(t, c.DeleteWebHook(t.Context()))
	check("")
	assert.EqualValues(t, 2, gets.Load())
	assert.Empty(t, r.Targets())
}

func TestTargetSlots(t *testing.T) {
	r := adminRelay(t)
	gets := fakeTargets(t, r)
	h := r.APIHandler()
	key := issueForTarget(t, r, 2)
	other := issueForTarget(t, r, 1)
	post := func(body string) *httptest.ResponseRecorder { return call(t, h, "POST", pathWebhook, key, body) }
	for _, tc := range []struct{ body, code string }{
		{`{}`, "BAD_REQUEST"}, {`{"webHookUrl":"","webHookUrl":""}`, "BAD_REQUEST"},
		{`{"webHookUrl":"http://private"}`, "TARGET_ADDRESS_FORBIDDEN"},
		{`{"webHookUrl":"https://127.0.0.1"}`, "TARGET_ADDRESS_FORBIDDEN"},
		{`{"webHookUrl":"https://tickets.example/bad"}`, "TARGET_CHECK_FAILED"},
		{`{"webHookUrl":"https://tickets.example","filter":{"unknown":1}}`, "BAD_FILTER"},
		{`{"webHookUrl":"https://tickets.example","filter":{"accounts":["other"]}}`, "OUT_OF_SCOPE"},
	} {
		assert.Equal(t, tc.code, errCode(t, post(tc.body)))
	}
	require.Equal(t, 200, post(`{"webHookUrl":"https://TICKETS.example:443/hook","filter":{"direction":"credit"}}`).Code)
	require.Equal(t, 200, post(hookBody).Code)
	assert.EqualValues(t, 2, gets.Load())
	require.Equal(t, 200, post(`{"webHookUrl":"https://two.example/"}`).Code)
	assert.Equal(t, "KEY_FULL", errCode(t, post(`{"webHookUrl":"https://three.example/"}`)))
	assert.JSONEq(t, `{"targets":[]}`, call(t, h, "GET", pathTargets, other, "").Body.String())
	rec := call(t, h, "GET", pathTargets, key, "")
	var list struct{ Targets []targetAnswer }
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	require.Len(t, list.Targets, 2)
	assert.Equal(t, Credit, list.Targets[0].Filter.Direction)
	id := list.Targets[0].ID
	require.Len(t, id, 16)
	path := pathTargets + "/" + id
	assert.Equal(t, 403, call(t, h, "POST", pathTargets, key, `{}`).Code)
	assert.Equal(t, 404, call(t, h, "DELETE", path, other, "").Code)
	assert.Equal(t, 403, call(t, h, "PATCH", path, key, `{"filter":{"accounts":["other"]}}`).Code)
	assert.Equal(t, 200, call(t, h, "PATCH", path, key, `{"paused":true}`).Code)
	assert.Equal(t, 204, call(t, h, "DELETE", path, adminSecret, "").Code)
	assert.Equal(t, 200, post(`{"webHookUrl":""}`).Code)
	assert.Empty(t, r.Targets())
}

func TestAccountSlotAndExtraTargets(t *testing.T) {
	b := &fakeBank{}
	r := accountRelay(t, b, nil)
	fakeTargets(t, r)
	h := r.APIHandler()
	require.Equal(t, 200, call(t, h, "POST", pathWebhook, ownerToken, hookBody).Code)
	require.Equal(t, 200, call(t, h, "POST", pathTargets, ownerToken, `{"url":"https://extra.example/"}`).Code)
	rec := call(t, h, "GET", pathClientInfo, ownerToken, "")
	assert.JSONEq(t, `{"clientId":"`+ownerID+`","name":"Owner","webHookUrl":"https://tickets.example/hook","accounts":[]}`, rec.Body.String())
	assert.EqualValues(t, 1, b.calls.Load())
	require.Equal(t, 200, call(t, h, "POST", pathWebhook, ownerToken, `{"webHookUrl":""}`).Code)
	assert.Len(t, r.Targets(), 1)
	assert.NotContains(t, call(t, h, "GET", pathClientInfo, adminSecret, "").Body.String(), ownerID)
}

func TestTargetPersistenceAndRollback(t *testing.T) {
	opts := APIOptions{StateFile: filepath.Join(t.TempDir(), "state")}
	r := newAPIRelay(t, opts)
	fakeTargets(t, r)
	key := issueForTarget(t, r, 1)
	require.Equal(t, 200, call(t, r.APIHandler(), "POST", pathWebhook, key, hookBody).Code)
	crash(r)
	r = newAPIRelay(t, opts)
	require.Len(t, r.Targets(), 1)
	fakeTargets(t, r)
	r.api.write = func(string, []byte) error { return errors.New("disk full") }
	for _, path := range []string{"bad", "replacement"} {
		rec := call(t, r.APIHandler(), "POST", pathWebhook, key, fmt.Sprintf(`{"webHookUrl":"https://two.example/%s"}`, path))
		assert.GreaterOrEqual(t, rec.Code, 400)
		assert.Equal(t, "tickets.example", r.Targets()[0].Host)
	}
	crash(r)
	r = newAPIRelay(t, opts)
	id, _ := parseKey(key)
	require.NoError(t, r.RevokeKey(t.Context(), id))
	assert.Empty(t, r.Targets())
	crash(r)
	assert.Empty(t, newAPIRelay(t, opts).Targets())
}

func TestDynamicDelivery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, err := New(Options{Accounts: []string{"jar", "other"}, API: &APIOptions{IngressURL: "https://relay.example/hook"}})
		require.NoError(t, err)
		var posts int
		var body string
		r.api.strictClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.Method == "GET" {
				return answer(200, "", nil), nil
			}
			posts++
			assert.Equal(t, "c2lnbg==", req.Header.Get("X-Sign"))
			data, err := io.ReadAll(req.Body)
			assert.NoError(t, err)
			assert.Equal(t, body, string(data))
			return answer(400, "", nil), nil
		})}
		key := issueForTarget(t, r, 1)
		h := r.APIHandler()
		require.Equal(t, 200, call(t, h, "POST", pathWebhook, key, `{"webHookUrl":"https://tickets.example/hook","filter":{"direction":"credit"}}`).Code)
		require.Equal(t, 200, call(t, h, "POST", pathWebhook, key, hookBody).Code)
		for i, s := range []string{stmt("other", "1", 10), stmt("jar", "2", -10), stmt("jar", "3", 1), stmt("jar", "4", 5), stmt("jar", "5", 5)} {
			if i == 4 {
				time.Sleep(24*time.Hour + time.Second)
			}
			body = s
			require.NoError(t, r.Forward(t.Context(), delivery(t, s)))
			synctest.Wait()
		}
		assert.Equal(t, 3, posts)
		assert.Empty(t, r.Targets())
		shutdownNow(t, r)
	})
}

type adoptionBank struct {
	url string
	err error
}

func (b *adoptionBank) ClientInfo(context.Context) (*bank.ClientInfo, error) {
	return &bank.ClientInfo{WebHookURL: b.url}, nil
}
func (b *adoptionBank) SetWebHook(_ context.Context, raw string) error {
	if b.err == nil {
		b.url = raw
	}
	return b.err
}

func TestAdoptExisting(t *testing.T) {
	r := adminRelay(t)
	fakeTargets(t, r)
	b := &adoptionBank{url: "https://tickets.example/bad"}
	require.ErrorIs(t, r.AdoptExisting(t.Context(), b), errCheckFailed)
	assert.Empty(t, r.Targets())
	b.url = "https://tickets.example/hook"
	b.err = &monobank.APIError{StatusCode: http.StatusBadRequest}
	require.Error(t, r.AdoptExisting(t.Context(), b))
	assert.Empty(t, r.Targets())
	b.err = nil
	require.NoError(t, r.AdoptExisting(t.Context(), b))
	here, err := r.BankWebhookPointsHere(t.Context(), b)
	require.NoError(t, err)
	assert.True(t, here)
	require.NoError(t, r.AdoptExisting(t.Context(), b))
	assert.Len(t, r.Targets(), 1)
	_, err = r.BankWebhookPointsHere(t.Context(), nil)
	require.Error(t, err)
}

func TestTargetRechecksKeyAfterValidation(t *testing.T) {
	r := adminRelay(t)
	key := issueForTarget(t, r, 1)
	id, _ := parseKey(key)
	r.api.strictClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		require.NoError(t, r.RevokeKey(t.Context(), id))
		return answer(200, "", nil), nil
	})}
	rec := call(t, r.APIHandler(), "POST", pathWebhook, key, hookBody)
	require.Equal(t, 403, rec.Code)
	assert.Empty(t, r.Targets())
}

func TestRetryRespectsTargetChanges(t *testing.T) {
	for _, action := range []string{"pause", "expire", "revoke", "narrow"} {
		t.Run(action, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, err := New(Options{Accounts: []string{"jar"}, API: &APIOptions{IngressURL: "https://relay.example/hook"}})
				require.NoError(t, err)
				fakeTargets(t, r)
				key := issueForTarget(t, r, 1)
				id, _ := parseKey(key)
				h := r.APIHandler()
				require.Equal(t, 200, call(t, h, "POST", pathWebhook, key, hookBody).Code)
				attempts := 0
				r.send = func(context.Context, *target, *forward) outcome { attempts++; return outcome{kind: retry} }
				require.NoError(t, r.Forward(t.Context(), delivery(t, stmt("jar", "x", 1))))
				synctest.Wait()
				require.Equal(t, 1, r.Targets()[0].Queued)
				switch action {
				case "pause":
					path := pathTargets + "/" + r.api.targets[0].target.id
					require.Equal(t, 200, call(t, h, "PATCH", path, key, `{"paused":true}`).Code)
					require.Zero(t, r.Targets()[0].Queued)
					require.Equal(t, 200, call(t, h, "PATCH", path, key, `{"paused":false}`).Code)
				case "expire":
					expiry := time.Now().Add(time.Second)
					_, err = r.UpdateKey(t.Context(), id, KeyUpdate{ExpiresAt: &expiry})
					require.NoError(t, err)
					time.Sleep(2 * time.Second)
					require.Empty(t, r.Targets())
				case "revoke":
					require.NoError(t, r.RevokeKey(t.Context(), id))
				case "narrow":
					_, err = r.UpdateKey(t.Context(), id, KeyUpdate{Scope: &Filter{Direction: Debit}})
					require.NoError(t, err)
				}
				time.Sleep(61 * time.Second)
				synctest.Wait()
				assert.Equal(t, 1, attempts)
				shutdownNow(t, r)
			})
		})
	}
}

func TestBankProfileHasShorterLifetimeThanAuthorization(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &fakeBank{}
		r := accountRelay(t, b, nil)
		h := r.APIHandler()
		require.Equal(t, 200, call(t, h, "GET", pathClientInfo, ownerToken, "").Code)
		time.Sleep(profileFor + time.Second)
		require.Equal(t, 200, call(t, h, "GET", pathTargets, ownerToken, "").Code)
		assert.EqualValues(t, 1, b.calls.Load())
		require.Equal(t, 200, call(t, h, "GET", pathClientInfo, ownerToken, "").Code)
		assert.EqualValues(t, 2, b.calls.Load())
	})
}

func TestFailedGrantCannotWidenDelivery(t *testing.T) {
	r := newAPIRelay(t, APIOptions{StateFile: filepath.Join(t.TempDir(), "state")})
	fakeTargets(t, r)
	key := issueForTarget(t, r, 1)
	id, _ := parseKey(key)
	require.Equal(t, 200, call(t, r.APIHandler(), "POST", pathWebhook, key, hookBody).Code)
	e := readEvent([]byte(stmt("other", "1", 10)))
	entered, release := make(chan struct{}), make(chan struct{})
	r.api.write = func(string, []byte) error { close(entered); <-release; return errState }
	done := make(chan error)
	go func() { _, err := r.UpdateKey(t.Context(), id, KeyUpdate{Scope: &Filter{}}); done <- err }()
	<-entered
	assert.Empty(t, r.wanted(&e, nil, matchAnswers{}))
	close(release)
	require.ErrorIs(t, <-done, errState)
	assert.Empty(t, r.wanted(&e, nil, matchAnswers{}))
}

func TestReAdoptionValidatesAndRestoresSettings(t *testing.T) {
	r := adminRelay(t)
	gets := fakeTargets(t, r)
	b := &adoptionBank{url: "https://tickets.example/hook"}
	require.NoError(t, r.AdoptExisting(t.Context(), b))
	path := pathTargets + "/" + r.api.targets[0].target.id
	require.Equal(t, 200, call(t, r.APIHandler(), "PATCH", path, adminSecret, `{"paused":true,"filter":{"direction":"debit"}}`).Code)
	b.url = "https://tickets.example/hook"
	b.err = &monobank.APIError{StatusCode: http.StatusForbidden}
	require.ErrorIs(t, r.AdoptExisting(t.Context(), b), monobank.ErrForbidden)
	assert.True(t, r.api.targets[0].paused)
	assert.Equal(t, Debit, r.api.targets[0].filter.Direction)
	b.err = nil
	require.NoError(t, r.AdoptExisting(t.Context(), b))
	assert.EqualValues(t, 3, gets.Load())
	require.Len(t, r.Targets(), 1)
	assert.False(t, r.api.targets[0].paused)
	assert.Equal(t, Filter{}, r.api.targets[0].filter)
}

func TestFailureAndRecoverySurviveRestart(t *testing.T) {
	opts := APIOptions{StateFile: filepath.Join(t.TempDir(), "state")}
	r := newAPIRelay(t, opts)
	fakeTargets(t, r)
	key := issueForTarget(t, r, 1)
	require.Equal(t, 200, call(t, r.APIHandler(), "POST", pathWebhook, key, hookBody).Code)
	for _, kind := range []outcomeKind{refused, delivered} {
		target := r.registrations(true)[0].target
		target.inFlight = 1
		r.finish(target, &job{attempts: 1}, outcome{kind: kind})
		crash(r)
		r = newAPIRelay(t, opts)
		assert.Equal(t, kind == delivered, r.registrations(true)[0].target.failingSince.IsZero())
	}
}

func TestIdleBankProfileExpires(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := accountRelay(t, &fakeBank{}, nil)
		require.Equal(t, 200, call(t, r.APIHandler(), "GET", pathClientInfo, ownerToken, "").Code)
		time.Sleep(61 * time.Second)
		synctest.Wait()
		require.Len(t, r.api.check.cache, 1)
		for _, entry := range r.api.check.cache {
			assert.Nil(t, entry.profile)
		}
		shutdownNow(t, r)
		assert.Nil(t, r.api.check.cache)
	})
}

type switchingBank struct {
	adoptionBank
	duringSwitch func()
}

func (b *switchingBank) SetWebHook(ctx context.Context, raw string) error {
	b.duringSwitch()
	return b.adoptionBank.SetWebHook(ctx, raw)
}

func TestAdoptionWaitsAndRollbackRespectsAnAdminEdit(t *testing.T) {
	r := adminRelay(t)
	fakeTargets(t, r)
	b := &switchingBank{adoptionBank: adoptionBank{url: "https://tickets.example/hook", err: &monobank.APIError{StatusCode: 400}}}
	b.duringSwitch = func() {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		require.ErrorIs(t, r.AdoptExisting(ctx, &adoptionBank{}), context.Canceled)
		path := pathTargets + "/" + r.api.targets[0].target.id
		require.Equal(t, 200, call(t, r.APIHandler(), "PATCH", path, adminSecret, `{"paused":true}`).Code)
	}
	require.Error(t, r.AdoptExisting(t.Context(), b))
	require.Len(t, r.api.targets, 1)
	assert.True(t, r.api.targets[0].paused)
}

// heldKeyTarget is a relay with a state file and one key with one target,
// and the writes of the file held.
func heldKeyTarget(t *testing.T, slots int) (r *Relay, key, id string, w *heldWrites) {
	t.Helper()
	r = newAPIRelay(t, APIOptions{
		AdminSecret: NewSecret(adminSecret), StateFile: filepath.Join(t.TempDir(), "relay.json"),
	})
	fakeTargets(t, r)
	key = issueForTarget(t, r, slots)
	id, _ = parseKey(key)
	require.Equal(t, http.StatusOK, call(t, r.APIHandler(), http.MethodPost, pathWebhook, key, hookBody).Code)

	return r, key, id, holdWrites(r)
}

// wantedHosts are the hosts that would get an event of the account "jar".
func wantedHosts(r *Relay) []string {
	e := readEvent([]byte(stmt("jar", "x", 5)))
	hosts := []string{}
	for _, t := range r.wanted(&e, nil, matchAnswers{}) {
		hosts = append(hosts, t.host)
	}

	return hosts
}

func TestTargetChangesAreSavedBeforeUse(t *testing.T) {
	for name, tt := range map[string]struct {
		method, path, body, token string
		saved                     []string // who gets events once it is saved
	}{
		"register":      {http.MethodPost, pathWebhook, `{"webHookUrl":"https://two.example/"}`, "", []string{"tickets.example", "two.example"}},
		"change filter": {http.MethodPost, pathWebhook, `{"webHookUrl":"https://tickets.example/hook","filter":{"direction":"debit"}}`, "", []string{}},
		"pause":         {http.MethodPatch, pathTargets + "/", `{"paused":true}`, "", []string{}},
		"remove":        {http.MethodDelete, pathTargets + "/", "", "", []string{}},
		"clear":         {http.MethodPost, pathWebhook, `{"webHookUrl":""}`, "", []string{}},
		"admin adds":    {http.MethodPost, pathTargets, `{"url":"https://two.example/"}`, adminSecret, []string{"tickets.example", "two.example"}},
	} {
		for _, result := range []error{nil, errState} {
			t.Run(fmt.Sprintf("%s, write ends with %v", name, result), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					r, key, _, w := heldKeyTarget(t, 2)
					path, token := tt.path, key
					if strings.HasSuffix(path, "/") {
						path += r.Targets()[0].ID
					}
					if tt.token != "" {
						token = tt.token
					}
					var code int
					var wg sync.WaitGroup
					wg.Go(func() { code = call(t, r.APIHandler(), tt.method, path, token, tt.body).Code })
					<-w.started
					assert.Equal(t, []string{"tickets.example"}, wantedHosts(r), "nothing changes before it is saved")
					w.results <- result
					wg.Wait()
					want := []string{"tickets.example"}
					if result == nil {
						want = tt.saved
						assert.Less(t, code, 300)
					} else {
						assert.Equal(t, http.StatusInternalServerError, code)
					}
					assert.Equal(t, want, wantedHosts(r))
					held(t, r)
				})
			})
		}
	}
}

func TestRevokingAKeyStopsItsTargetsAtOnce(t *testing.T) {
	for _, result := range []error{nil, errState} {
		t.Run(fmt.Sprintf("write ends with %v", result), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, _, id, w := heldKeyTarget(t, 1)
				var err error
				var wg sync.WaitGroup
				wg.Go(func() { err = r.RevokeKey(t.Context(), id) })
				<-w.started
				assert.Equal(t, []string{"tickets.example"}, wantedHosts(r), "the queue still accepts events")
				assert.Empty(t, r.Targets())
				w.results <- result
				wg.Wait()
				require.ErrorIs(t, err, result)
				held(t, r)
				if result == nil {
					assert.Empty(t, r.registrations(false))

					return
				}
				assert.Equal(t, []string{"tickets.example"}, wantedHosts(r), "the key and its target are back")
			})
		})
	}
}

// Whichever write saves the revocation, no target of the key is left.
func TestRevocationDuringARegistration(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, key, id, w := heldKeyTarget(t, 2)
		var wg sync.WaitGroup
		wg.Go(func() {
			call(t, r.APIHandler(), http.MethodPost, pathWebhook, key, `{"webHookUrl":"https://two.example/"}`)
		})
		<-w.started
		wg.Go(func() { assert.NoError(t, r.RevokeKey(t.Context(), id)) })
		synctest.Wait()
		w.letGo()
		wg.Wait()
		assert.Empty(t, r.registrations(false))
		assert.Empty(t, held(t, r))
	})
}

func TestTargetsOfAnExpiredKeyLeaveTheFile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, _, id, w := heldKeyTarget(t, 1)
		w.letGo()
		_, err := r.UpdateKey(t.Context(), id, KeyUpdate{ExpiresAt: ptr(time.Now().Add(time.Second))})
		require.NoError(t, err)
		time.Sleep(2 * time.Second)
		assert.Empty(t, wantedHosts(r))
		_, err = r.IssueKey(t.Context(), KeyRequest{})
		require.NoError(t, err)
		assert.Len(t, held(t, r), 1)
		assert.Empty(t, r.registrations(false))
	})
}

// A target removed while the same URL waits to be registered again is
// validated after all.
func TestRegistrationIsValidatedIfItsTargetIsGone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, key, _, w := heldKeyTarget(t, 2)
		gets := fakeTargets(t, r)
		path := pathTargets + "/" + r.Targets()[0].ID
		var wg sync.WaitGroup
		wg.Go(func() { call(t, r.APIHandler(), http.MethodDelete, path, key, "") })
		<-w.started
		wg.Go(func() {
			assert.Equal(t, http.StatusOK, call(t, r.APIHandler(), http.MethodPost, pathWebhook, key, hookBody).Code)
		})
		synctest.Wait()
		assert.Zero(t, gets.Load())
		w.letGo()
		wg.Wait()
		assert.EqualValues(t, 1, gets.Load())
		assert.Len(t, r.Targets(), 1)
		held(t, r)
	})
}

func TestOverlappingTargetChangesKeepMemoryAndFileTheSame(t *testing.T) {
	r, key, _, _ := heldKeyTarget(t, 3)
	r.api.write = func(path string, data []byte) error {
		time.Sleep(200 * time.Microsecond)
		if rand.IntN(3) == 0 {
			return errState
		}

		return writeFileAtomic(path, data)
	}
	h := r.APIHandler()
	for range 20 {
		r.api.checks = checkLimiter{}
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				url := fmt.Sprintf(`"https://t%d.example/"`, rand.IntN(5))
				switch rand.IntN(5) {
				case 0:
					call(t, h, http.MethodPost, pathWebhook, key, `{"webHookUrl":""}`)
				case 1:
					call(t, h, http.MethodPost, pathTargets, adminSecret, `{"url":`+url+`}`)
				case 2:
					k, err := r.IssueKey(t.Context(), KeyRequest{})
					if err == nil {
						call(t, h, http.MethodPost, pathWebhook, k.Key.Reveal(), `{"webHookUrl":`+url+`}`)
						_ = r.RevokeKey(t.Context(), k.Info.ID)
					}
				case 3:
					if ts := r.Targets(); len(ts) > 0 {
						call(t, h, http.MethodPatch, pathTargets+"/"+ts[0].ID, adminSecret, `{"paused":true}`)
					}
				default:
					call(t, h, http.MethodPost, pathWebhook, key, `{"webHookUrl":`+url+`}`)
				}
			})
		}
		wg.Wait()
		held(t, r)
	}
}

func TestLimitsOfTargets(t *testing.T) {
	r, err := New(Options{
		AnyAccount: true, Targets: []Target{{URL: "https://static.example/"}},
		API: &APIOptions{IngressURL: "https://relay.example/hook", AdminSecret: NewSecret(adminSecret), MaxTargets: 3},
	})
	require.NoError(t, err)
	fakeTargets(t, r)
	h := r.APIHandler()
	key := issueForTarget(t, r, 2)
	id, _ := parseKey(key)
	for i := range 2 {
		require.Equal(t, http.StatusOK,
			call(t, h, http.MethodPost, pathWebhook, key, fmt.Sprintf(`{"webHookUrl":"https://t%d.example/"}`, i)).Code)
	}
	rec := call(t, h, http.MethodPost, pathTargets, adminSecret, `{"url":"https://more.example/"}`)
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, "TOO_MANY_TARGETS", errCode(t, rec))
	rec = call(t, h, http.MethodPost, pathWebhook, key, `{"webHookUrl":"https://more.example/"}`)
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, "KEY_FULL", errCode(t, rec), "the key's own limit")

	_, err = r.UpdateKey(t.Context(), id, KeyUpdate{MaxTargets: ptr(1)})
	require.ErrorIs(t, err, ErrInvalidKeyRequest, "not below the targets the key has")

	for _, bad := range []APIOptions{{MaxTargets: -1}, {FailureTTL: -1}} {
		bad.IngressURL = "https://relay.example/hook"
		_, err := New(Options{AnyAccount: true, API: &bad})
		require.ErrorIs(t, err, ErrInvalidAPIOptions)
	}
	_, err = New(Options{
		AnyAccount: true, Targets: []Target{{URL: "https://a.example/"}, {URL: "https://b.example/"}},
		API: &APIOptions{IngressURL: "https://relay.example/hook", MaxTargets: 1},
	})
	require.ErrorIs(t, err, ErrInvalidAPIOptions, "more targets in code than MaxTargets")
	_, err = New(Options{API: &APIOptions{IngressURL: "https://relay.example/hook"}})
	require.ErrorIs(t, err, ErrInvalidAccounts, "whose events registered targets get has to be said")
}

func TestStaticTargetsOverHTTP(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.json")
	build := func() *Relay {
		r, err := New(Options{
			AnyAccount: true,
			Targets:    []Target{{URL: "http://localhost/a"}, {URL: "http://localhost/a"}},
			API: &APIOptions{
				IngressURL: "https://relay.example/hook", AdminSecret: NewSecret(adminSecret), StateFile: path,
			},
		})
		require.NoError(t, err)

		return r
	}
	r := build()
	ts := r.Targets()
	require.Len(t, ts, 2)
	assert.NotEqual(t, ts[0].ID, ts[1].ID)
	assert.True(t, validTargetID(ts[0].ID))
	assert.Equal(t, "static", ts[0].Owner)
	h := r.APIHandler()
	assert.JSONEq(t, `{"targets":[]}`, call(t, h, http.MethodGet, pathTargets, issueForTarget(t, r, 1), "").Body.String())
	require.Equal(t, http.StatusNoContent, call(t, h, http.MethodDelete, pathTargets+"/"+ts[0].ID, adminSecret, "").Code)
	assert.Len(t, r.Targets(), 1)
	crash(r)
	assert.Equal(t, ts, build().Targets(), "targets from code are back, with their ids, after a restart")
}

// The address rules when a target is registered: by form, and by what the
// host resolves to, with the dialer deliveries use.
func TestRegistrationChecksTheAddress(t *testing.T) {
	var mu sync.Mutex
	var hits []string
	srv, cfg := tlsTarget(t, func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		hits = append(hits, req.Method+" "+req.URL.Path)
		mu.Unlock()
		switch req.URL.Path {
		case "/redirect":
			http.Redirect(w, req, "/elsewhere", http.StatusFound)
		case "/created":
			w.WriteHeader(http.StatusCreated)
		case "/refuses":
			http.Error(w, "answer-of-the-target", http.StatusTeapot)
		}
	})
	port := srv.URL[strings.LastIndexByte(srv.URL, ':')+1:]
	for _, allow := range []bool{false, true} {
		r := newAPIRelay(t, APIOptions{AdminSecret: NewSecret(adminSecret), AllowPrivateTargets: allow})
		for _, c := range []*http.Client{r.api.strictClient, r.api.privilegedClient} {
			tr, ok := c.Transport.(*http.Transport)
			require.True(t, ok)
			tr.TLSClientConfig = cfg
		}
		key := issueForTarget(t, r, 1)
		post := func(token, url string) string {
			rec := call(t, r.APIHandler(), http.MethodPost, pathWebhook, token, `{"webHookUrl":"`+url+`"}`)
			if rec.Code == http.StatusOK {
				return ""
			}
			assert.Equal(t, http.StatusUnprocessableEntity, rec.Code)
			assert.NotContains(t, rec.Body.String(), "answer-of-the-target")
			assert.NotContains(t, rec.Body.String(), "s3cret")

			return errCode(t, rec)
		}
		const forbidden, failed = "TARGET_ADDRESS_FORBIDDEN", "TARGET_CHECK_FAILED"
		for _, url := range []string{
			"http://example.com/s3cret", "https://user:s3cret@example.com/", "https://example.com:80/s3cret",
			"https://relay.example/mono/hook",
		} {
			assert.Equal(t, forbidden, post(adminSecret, url), url)
		}
		// A key never reaches a private address; the admin does with the
		// switch.
		local := "https://127.0.0.1:" + port
		named := "https://localhost:" + port
		assert.Equal(t, forbidden, post(key, local+"/ok"))
		assert.Equal(t, forbidden, post(key, named+"/ok"), "by what the name resolves to")
		if !allow {
			assert.Equal(t, forbidden, post(adminSecret, local+"/ok"))
			assert.Equal(t, forbidden, post(adminSecret, named+"/ok"))
			assert.Empty(t, hits)

			continue
		}
		for _, path := range []string{"/redirect", "/created", "/refuses"} {
			assert.Equal(t, failed, post(adminSecret, local+path), path)
		}
		assert.Empty(t, post(adminSecret, local+"/ok"))
		assert.Equal(t, []string{"GET /redirect", "GET /created", "GET /refuses", "GET /ok"}, hits, "no redirect is followed")
	}
}

// A bank that cannot answer about the profile does not take away what is
// known about the token.
func TestProfileOutageKeepsTheTokenAccepted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &fakeBank{retryAfter: "30"}
		r := accountRelay(t, b, nil)
		h := r.APIHandler()
		require.Equal(t, http.StatusOK, call(t, h, http.MethodGet, pathClientInfo, ownerToken, "").Code)
		time.Sleep(profileFor + time.Second)
		b.down.Store(http.StatusTooManyRequests)
		for range 20 {
			rec := call(t, h, http.MethodGet, pathClientInfo, ownerToken, "")
			require.Equal(t, http.StatusServiceUnavailable, rec.Code)
			assert.Equal(t, "BANK_UNAVAILABLE", errCode(t, rec))
			assert.Equal(t, http.StatusOK, call(t, h, http.MethodGet, "/relay/v1/whoami", ownerToken, "").Code)
			time.Sleep(time.Second)
		}
		assert.EqualValues(t, 2, b.calls.Load(), "asked once in the bank's Retry-After")
		b.down.Store(0)
		time.Sleep(10 * time.Second)
		assert.Equal(t, http.StatusOK, call(t, h, http.MethodGet, pathClientInfo, ownerToken, "").Code)
	})
}

// Shutdown running out of time says nothing about the targets.
func TestAttemptCutByShutdownIsNotAFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, _, _, w := heldKeyTarget(t, 1)
		w.letGo()
		r.send = func(ctx context.Context, _ *target, _ *forward) outcome {
			<-ctx.Done()

			return outcome{kind: retry, reason: "cancelled"}
		}
		require.NoError(t, r.Forward(t.Context(), delivery(t, stmt("jar", "x", 1))))
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		require.ErrorIs(t, r.Shutdown(ctx), context.DeadlineExceeded)
		_, targets, err := loadState(r.api.stateFile)
		require.NoError(t, err)
		require.Len(t, targets, 1)
		assert.Nil(t, targets[0].FailingSince)
		assert.True(t, r.registrations(false)[0].target.failingSince.IsZero())
	})
}

func TestAdoptionIsUndoneAfterItsContextEnded(t *testing.T) {
	r := newAPIRelay(t, APIOptions{StateFile: filepath.Join(t.TempDir(), "relay.json")})
	fakeTargets(t, r)
	ctx, cancel := context.WithCancel(t.Context())
	b := &switchingBank{
		adoptionBank: adoptionBank{url: "https://tickets.example/s3cret", err: &monobank.APIError{StatusCode: 400}},
		duringSwitch: cancel,
	}
	err := r.AdoptExisting(ctx, b)
	require.Error(t, err)
	require.Error(t, ctx.Err())
	assert.NotContains(t, err.Error(), "s3cret")
	assert.Empty(t, r.Targets())
	held(t, r)

	b.url = "https://127.0.0.1/s3cret"
	err = r.AdoptExisting(t.Context(), b)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "s3cret")
}

// The process stops after the target is saved and before the bank's
// webhook is set: the next start adopts the same webhook again.
func TestAdoptionGoesOnAfterARestart(t *testing.T) {
	opts := APIOptions{StateFile: filepath.Join(t.TempDir(), "relay.json")}
	r := newAPIRelay(t, opts)
	fakeTargets(t, r)
	b := &switchingBank{adoptionBank: adoptionBank{url: "https://tickets.example/hook"}}
	b.duringSwitch = func() {
		crash(r)
		next := newAPIRelay(t, opts) // what a process started now would hold
		fakeTargets(t, next)
		require.Len(t, next.Targets(), 1)
		require.NoError(t, next.AdoptExisting(t.Context(), &b.adoptionBank))
		require.Len(t, next.Targets(), 1)
		here, err := next.BankWebhookPointsHere(t.Context(), &b.adoptionBank)
		require.NoError(t, err)
		assert.True(t, here)
	}
	require.NoError(t, r.AdoptExisting(t.Context(), b))
}

func TestTargetTypesMaskThemselves(t *testing.T) {
	const url, account, person = "https://tickets.example/s3cret-path", "account-of-somebody", "Somebody"
	tg, err := newTarget(Target{URL: url})
	require.NoError(t, err)
	f := Filter{Accounts: []string{account}}
	g := registration{target: tg, filter: f}
	raw := url
	info := KeyInfo{Name: person, Scope: f}
	profile := []byte(`{"name":"` + person + `"}`)
	for _, v := range []any{
		g, g.stored(), g.answer(), targetFields{url: &raw, filter: &f},
		credential{key: info, profile: profile}, cachedCheck{profile: profile},
	} {
		for _, format := range []string{"%v", "%+v", "%#v", "%s"} {
			out := fmt.Sprintf(format, v)
			for _, secret := range []string{"s3cret", account, person, fmt.Sprint(profile[:8])[1:20]} {
				assert.NotContains(t, out, secret, "%T with %s", v, format)
			}
		}
	}
}

func FuzzTargetBody(f *testing.F) {
	for _, s := range []string{
		hookBody, `{"webHookUrl":""}`, `{"filter":{"accounts":["a"]},"paused":true}`, `{"paused":null}`, `{"url":1}`,
		`{"webHookUrl":"a","webHookUrl":"b"}`, `[`, `{"filter":null}`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		fields, err := parseTargetFields(data, []string{"webHookUrl", "filter", "paused"})
		if err != nil {
			if !errors.Is(err, errBadBody) && !errors.Is(err, errBadFilter) {
				t.Fatalf("error %q wraps neither a body nor a filter error", err)
			}

			return
		}
		if fields.filter != nil {
			if err := fields.filter.Validate(); err != nil {
				t.Fatalf("a filter that was read does not validate: %v", err)
			}
		}
	})
}

// failingTarget is a relay with a state file and one key whose target has
// lost three events, so that one more failure after FailureTTL removes it.
// status is what the target answers.
func failingTarget(t *testing.T) (r *Relay, key string, status *outcome) {
	t.Helper()
	r, key, _, w := heldKeyTarget(t, 1)
	w.letGo()
	status = &outcome{kind: refused, reason: "HTTP 400"}
	r.send = func(context.Context, *target, *forward) outcome { return *status }
	for _, id := range []string{"first", "lost 2", "lost 3"} {
		require.NoError(t, r.Forward(t.Context(), delivery(t, stmt("jar", id, 1))))
		synctest.Wait()
	}
	require.NotNil(t, savedTargets(t, r)[0].FailingSince)

	return r, key, status
}

func savedTargets(t *testing.T, r *Relay) []storedTarget {
	t.Helper()
	_, targets, err := loadState(r.api.stateFile)
	require.NoError(t, err)

	return targets
}

// The attempt that Shutdown cancels is the first after more than
// FailureTTL: the target stays.
func TestAttemptCutByShutdownDoesNotRemoveTheTarget(t *testing.T) {
	// Shutdown has already ended the relay's context when the attempt
	// returns, so lockChanges may pick its lock or the done context at
	// random. Repeat so an attempt that acts on a cancelled delivery
	// cannot pass by chance.
	for i := range 20 {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, _, _ := failingTarget(t)
				time.Sleep(25 * time.Hour)
				r.send = func(ctx context.Context, _ *target, _ *forward) outcome {
					<-ctx.Done()

					return outcome{kind: retry, reason: "cancelled"}
				}
				require.NoError(t, r.Forward(t.Context(), delivery(t, stmt("jar", "second", 1))))
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				require.ErrorIs(t, r.Shutdown(ctx), context.DeadlineExceeded)
				assert.Len(t, savedTargets(t, r), 1)
				assert.Len(t, r.registrations(false), 1)
			})
		})
	}
}

func TestFailuresCountAnewAfterRecovery(t *testing.T) {
	for name, tt := range map[string]struct {
		recover func(t *testing.T, r *Relay, key, path string)
		kept    bool
	}{
		"validated again": {func(t *testing.T, r *Relay, key, _ string) {
			require.Equal(t, http.StatusOK, call(t, r.APIHandler(), http.MethodPost, pathWebhook, key, hookBody).Code)
		}, true},
		"unpaused": {func(t *testing.T, r *Relay, key, path string) {
			require.Equal(t, http.StatusOK, call(t, r.APIHandler(), http.MethodPatch, path, key, `{"paused":true}`).Code)
			require.NotNil(t, savedTargets(t, r)[0].FailingSince, "a pause changes nothing by itself")
			require.Equal(t, http.StatusOK, call(t, r.APIHandler(), http.MethodPatch, path, key, `{"paused":false}`).Code)
		}, true},
		"unpaused without a pause": {func(t *testing.T, r *Relay, key, path string) {
			require.Equal(t, http.StatusOK, call(t, r.APIHandler(), http.MethodPatch, path, key, `{"paused":false}`).Code)
		}, false},
		"recovery not saved": {func(t *testing.T, r *Relay, key, _ string) {
			write := r.api.write
			r.api.write = func(string, []byte) error { return errState }
			require.Equal(t, http.StatusInternalServerError,
				call(t, r.APIHandler(), http.MethodPost, pathWebhook, key, hookBody).Code)
			r.api.write = write
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, key, _ := failingTarget(t)
				time.Sleep(25 * time.Hour)
				tt.recover(t, r, key, pathTargets+"/"+r.Targets()[0].ID)
				assert.Equal(t, savedTargets(t, r)[0], r.registrations(false)[0].stored())
				assert.Equal(t, tt.kept, savedTargets(t, r)[0].FailingSince == nil)
				require.NoError(t, r.Forward(t.Context(), delivery(t, stmt("jar", "second", 1))))
				synctest.Wait()
				if !tt.kept {
					assert.Empty(t, r.Targets())

					return
				}
				require.Len(t, r.Targets(), 1, "one failure does not remove it")
				assert.Equal(t, time.Now().Unix(), *savedTargets(t, r)[0].FailingSince)
			})
		})
	}
}

// A success between the attempt that found the target failing for too long
// and its removal keeps the target.
func TestTargetThatRecoveredIsNotRemoved(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, _, _ := failingTarget(t)
		time.Sleep(25 * time.Hour)
		tg := r.registrations(false)[0].target
		tg.mu.Lock()
		tg.noteHealth(true, time.Now())
		tg.mu.Unlock()
		r.removeFailing(tg)
		assert.Len(t, r.Targets(), 1)
	})
}

// changesOf are the changes of keys and targets that can be asked for.
func changesOf(r *Relay, key, id, target string) map[string]func(t *testing.T) error {
	h := r.APIHandler()
	over := func(method, path, token, body string) func(t *testing.T) error {
		return func(t *testing.T) error {
			t.Helper()
			rec := call(t, h, method, path, token, body)
			if rec.Code == http.StatusServiceUnavailable {
				assert.Equal(t, "SHUTTING_DOWN", errCode(t, rec))

				return webhook.ErrShuttingDown
			}
			assert.Less(t, rec.Code, 300)

			return nil
		}
	}

	return map[string]func(t *testing.T) error{
		"set webhook":   over(http.MethodPost, pathWebhook, key, `{"webHookUrl":"https://two.example/"}`),
		"clear webhook": over(http.MethodPost, pathWebhook, key, `{"webHookUrl":""}`),
		"add target":    over(http.MethodPost, pathTargets, adminSecret, `{"url":"https://two.example/"}`),
		"pause target":  over(http.MethodPatch, pathTargets+"/"+target, key, `{"paused":true}`),
		"delete target": over(http.MethodDelete, pathTargets+"/"+target, key, ""),
		"issue key":     over(http.MethodPost, "/relay/v1/keys", adminSecret, `{"name":"n"}`),
		"update key":    over(http.MethodPatch, "/relay/v1/keys/"+id, adminSecret, `{"name":"n"}`),
		"revoke key":    over(http.MethodDelete, "/relay/v1/keys/"+id, adminSecret, ""),
		"IssueKey": func(t *testing.T) error {
			_, err := r.IssueKey(t.Context(), KeyRequest{})

			return err
		},
		"UpdateKey": func(t *testing.T) error {
			_, err := r.UpdateKey(t.Context(), id, KeyUpdate{Name: ptr("n")})

			return err
		},
		"RevokeKey": func(t *testing.T) error { return r.RevokeKey(t.Context(), id) },
	}
}

// A change waits for its turn while Shutdown is called: the one being
// saved is waited for, the other refused, and the file is not written once
// Shutdown has returned.
func TestChangesDuringShutdown(t *testing.T) {
	names := changesOf(newAPIRelay(t, APIOptions{}), "", "", "")
	for name := range names {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, key, id, w := heldKeyTarget(t, 2)
				change := changesOf(r, key, id, r.Targets()[0].ID)[name]
				var wg sync.WaitGroup
				wg.Go(func() {
					_, err := r.IssueKey(context.Background(), KeyRequest{Name: "being saved"})
					assert.NoError(t, err)
				})
				<-w.started
				var err error
				wg.Go(func() { err = change(t) })
				synctest.Wait()
				stopped := make(chan int, 1)
				wg.Go(func() {
					// Its context ends before the write does.
					ctx, cancel := context.WithTimeout(context.Background(), time.Second)
					defer cancel()
					_ = r.Shutdown(ctx)
					stopped <- w.count
				})
				time.Sleep(time.Minute)
				assert.Empty(t, stopped, "Shutdown waits for the write")
				w.letGo()
				wg.Wait()
				require.ErrorIs(t, err, webhook.ErrShuttingDown)
				assert.Equal(t, 1, w.count)
				assert.Equal(t, 1, <-stopped)
				held(t, r)
				assert.Len(t, r.Targets(), 1, "the refused change left nothing")
			})
		})
	}
}

func TestRegistrationValidatedDuringShutdownIsRefused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, key, _, w := heldKeyTarget(t, 2)
		answered := make(chan struct{})
		r.api.strictClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			<-answered

			return answer(http.StatusOK, "", nil), nil
		})}
		var rec *httptest.ResponseRecorder
		var wg sync.WaitGroup
		wg.Go(func() {
			rec = call(t, r.APIHandler(), http.MethodPost, pathWebhook, key, `{"webHookUrl":"https://slow.example/"}`)
		})
		synctest.Wait()
		require.NoError(t, r.Shutdown(t.Context()))
		close(answered)
		wg.Wait()
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
		assert.Equal(t, "SHUTTING_DOWN", errCode(t, rec))
		assert.Zero(t, w.count, "the state file is as Shutdown left it")
		assert.Len(t, r.Targets(), 1)
		b := &adoptionBank{url: "https://old.example/"}
		require.ErrorIs(t, r.AdoptExisting(t.Context(), b), webhook.ErrShuttingDown)
		assert.Equal(t, "https://old.example/", b.url)
		b.url = ""
		require.ErrorIs(t, r.AdoptExisting(t.Context(), b), webhook.ErrShuttingDown)
		assert.Empty(t, b.url, "the bank is not switched to a relay that is stopping")
	})
}

// The bank's error repeats what it was sent and what it holds.
func TestAdoptionErrorsLeaveOutTheBanksText(t *testing.T) {
	const old, ingress = "https://tickets.example/s3cret-old", "https://relay.example/s3cret-ingress"
	echo := `"errorDescription":"cannot replace ` + old + ` with ` + ingress + `"`
	for name, tt := range map[string]struct {
		read       bool // the bank refuses to read the webhook, not to set it
		body, code string
	}{
		"set":                  {false, `{"errorCode":"BAD_URL",` + echo + `}`, "BAD_URL"},
		"set, a URL as a code": {false, `{"errorCode":"` + old + `",` + echo + `}`, ""},
		"set, a body of text":  {false, old + " " + ingress, ""},
		"read":                 {true, `{"errorCode":"LIMIT",` + echo + `}`, "LIMIT"},
		"read, a body of text": {true, old + " " + ingress, ""},
		// The client reads errCode too, and the same rule decides whether it
		// is a code to pass on. errText is never passed on.
		"set, errCode":             {false, `{"errCode":"BAD_URL","errText":"` + old + `"}`, "BAD_URL"},
		"set, a URL as an errCode": {false, `{"errCode":"` + old + `","errText":"` + ingress + `"}`, ""},
		"read, errCode":            {true, `{"errCode":"TMR","errText":"` + old + `"}`, "TMR"},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method == http.MethodGet && !tt.read {
					_, _ = io.WriteString(w, `{"clientId":"c1","webHookUrl":"`+old+`"}`)

					return
				}
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, tt.body)
			}))
			defer srv.Close()
			r := newAPIRelay(t, APIOptions{IngressURL: ingress})
			fakeTargets(t, r)
			c := personal.New("token", monobank.WithBaseURL(srv.URL))
			defer c.Close()
			err := r.AdoptExisting(t.Context(), c)
			var api *monobank.APIError
			require.ErrorAs(t, err, &api)
			assert.Equal(t, http.StatusBadRequest, api.StatusCode)
			assert.Equal(t, tt.code, api.ErrorCode)
			assert.Contains(t, err.Error(), "HTTP 400")
			assert.Contains(t, err.Error(), tt.code)
			for _, e := range []error{err, api, errors.Unwrap(err)} {
				for _, format := range []string{"%v", "%+v", "%#v", "%s", "%q"} {
					assert.NotContains(t, fmt.Sprintf(format, e), "s3cret")
				}
			}
			assert.Empty(t, r.Targets())
		})
	}
	assert.True(t, isErrorCode(strings.Repeat("A", 64)))
	assert.False(t, isErrorCode(strings.Repeat("A", 65)), "a long one is not a code")
	unknown := &bankError{cause: errors.New("about " + old)}
	assert.NotContains(t, unknown.Error(), "s3cret")
	assert.False(t, errors.As(unknown, new(*monobank.APIError)))
}

func TestValidationRefusesLargeHeaders(t *testing.T) {
	for _, h2 := range []bool{false, true} {
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Path == "/large" {
				w.Header().Set("X-Large", strings.Repeat("a", 128<<10))
			}
		}))
		srv.EnableHTTP2 = h2
		srv.StartTLS()
		defer srv.Close()
		r := newAPIRelay(t, APIOptions{AdminSecret: NewSecret(adminSecret), AllowPrivateTargets: true})
		tr, ok := r.api.privilegedClient.Transport.(*http.Transport)
		require.True(t, ok)
		pool := x509.NewCertPool()
		pool.AddCert(srv.Certificate())
		tr.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
		rec := call(t, r.APIHandler(), http.MethodPost, pathWebhook, adminSecret, `{"webHookUrl":"`+srv.URL+`/large"}`)
		assert.Equal(t, http.StatusUnprocessableEntity, rec.Code)
		assert.Equal(t, "TARGET_CHECK_FAILED", errCode(t, rec))
		rec = call(t, r.APIHandler(), http.MethodPost, pathWebhook, adminSecret, `{"webHookUrl":"`+srv.URL+`/small"}`)
		assert.Equal(t, http.StatusOK, rec.Code)
	}
}

func TestIngressIsRefusedHoweverItIsSpelled(t *testing.T) {
	const ingress = "https://relay.example/mono/hook"
	for _, raw := range []string{
		ingress, "https://RELAY.example/mono/hook", "https://relay.example:443/mono/hook", "https://relay.example./mono/hook",
		ingress + "?", ingress + "?x=1", ingress + "/", ingress + "/?x=1", "https://relay.example/mono/%68ook",
		"https://relay.example/m%6Fno/hook", "https://relay.example//mono/./hook", "https://relay.example/mono/x/../hook",
		"https://relay.example/mono/x/%2e%2E/hook",
	} {
		assert.ErrorIs(t, checkTargetURL(raw, ingress, false), errAddressForbidden, raw)
		assert.ErrorIs(t, checkTargetURL(ingress, raw, false), errAddressForbidden, "ingress %s", raw)
	}
	for _, raw := range []string{
		"https://relay.example/", "https://relay.example/mono/hook2", "https://relay.example/mono/Hook",
		"https://relay.example:8443/mono/hook", "https://other.example/mono/hook",
	} {
		assert.NoError(t, checkTargetURL(raw, ingress, false), raw)
	}
	assert.ErrorIs(t, checkTargetURL("https://relay.example", "https://relay.example/", false), errAddressForbidden)
	assert.ErrorIs(t, checkTargetURL(ingress, "http://relay.example:80/mono/hook", false), errAddressForbidden)
}

// An event chosen for a target just before it was removed is not queued.
func TestRemovedTargetTakesNoMoreEvents(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, key, _, w := heldKeyTarget(t, 1)
		w.letGo()
		sent := 0
		r.send = func(context.Context, *target, *forward) outcome {
			sent++

			return outcome{kind: delivered}
		}
		tg := r.registrations(false)[0].target
		require.Equal(t, http.StatusOK,
			call(t, r.APIHandler(), http.MethodPost, pathWebhook, key, `{"webHookUrl":""}`).Code)
		assert.True(t, tg.removed)
		tg.reopen() // a late change of the pause does not bring it back
		body := []byte(stmt("jar", "x", 1))
		r.enqueue(tg, &job{fwd: &forward{event: readEvent(body), body: body}})
		synctest.Wait()
		assert.Zero(t, sent)
		assert.Empty(t, tg.waiting)
	})
}

// An attempt in flight fails after the target was paused or removed: it is
// not queued again, and not reported as a drop.
func TestAttemptEndsAfterItsTargetChanged(t *testing.T) {
	for name, change := range map[string]string{"pause": `{"paused":true}`, "remove": ""} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, key, _, w := heldKeyTarget(t, 1)
				w.letGo()
				answer := make(chan struct{})
				r.send = func(context.Context, *target, *forward) outcome {
					<-answer

					return outcome{kind: retry, reason: "HTTP 500"}
				}
				tg := r.registrations(false)[0].target
				require.NoError(t, r.Forward(t.Context(), delivery(t, stmt("jar", "x", 1))))
				synctest.Wait()
				method := http.MethodPatch
				if change == "" {
					method = http.MethodDelete
				}
				require.Less(t, call(t, r.APIHandler(), method, pathTargets+"/"+tg.id, key, change).Code, 300)
				close(answer)
				synctest.Wait()
				assert.Empty(t, tg.waiting)
				assert.EqualValues(t, 1, tg.dropped)
				assert.Zero(t, tg.inFlight)
			})
		})
	}
}

// The admin cannot change a target whose key has expired, even before the
// next change drops it.
func TestTargetOfAnExpiredKeyCannotBeChanged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, _, id, w := heldKeyTarget(t, 1)
		w.letGo()
		_, err := r.UpdateKey(t.Context(), id, KeyUpdate{ExpiresAt: ptr(time.Now().Add(time.Second))})
		require.NoError(t, err)
		target := r.Targets()[0].ID
		time.Sleep(2 * time.Second)
		rec := call(t, r.APIHandler(), http.MethodPatch, pathTargets+"/"+target, adminSecret, `{"paused":true}`)
		assert.Equal(t, http.StatusNotFound, rec.Code)
	})
}

// A revocation being saved: its targets are neither listed nor changed.
func TestTargetOfAKeyBeingRevokedCannotBeChanged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, _, id, w := heldKeyTarget(t, 1)
		target := r.Targets()[0].ID
		var rec *httptest.ResponseRecorder
		var wg sync.WaitGroup
		// Holds the lock, so that the change comes before the revocation.
		wg.Go(func() { _, _ = r.IssueKey(context.Background(), KeyRequest{}) })
		<-w.started
		wg.Go(func() {
			rec = call(t, r.APIHandler(), http.MethodPatch, pathTargets+"/"+target, adminSecret, `{"paused":true}`)
		})
		synctest.Wait()
		wg.Go(func() { assert.NoError(t, r.RevokeKey(context.Background(), id)) })
		synctest.Wait()
		w.letGo()
		wg.Wait()
		assert.Equal(t, http.StatusNotFound, rec.Code)
	})
}

// A key's target is refused by the form of its address already, whatever
// AllowPrivateTargets says, and not only when it is dialed.
func TestPrivateAddressOfAKeyIsRefusedBeforeDialing(t *testing.T) {
	r := newAPIRelay(t, APIOptions{AdminSecret: NewSecret(adminSecret), AllowPrivateTargets: true})
	gets := fakeTargets(t, r)
	const body = `{"webHookUrl":"https://10.0.0.1/hook"}`
	rec := call(t, r.APIHandler(), http.MethodPost, pathWebhook, issueForTarget(t, r, 1), body)
	assert.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	assert.Equal(t, "TARGET_ADDRESS_FORBIDDEN", errCode(t, rec))
	assert.Zero(t, gets.Load())
	assert.Equal(t, http.StatusOK, call(t, r.APIHandler(), http.MethodPost, pathWebhook, adminSecret, body).Code)
}

// When the bank may have switched already, the old webhook stays a target,
// and the call can be made again whether it has or not.
func TestAdoptionWithAnUnknownResult(t *testing.T) {
	for name, cause := range map[string]error{
		"timeout":       context.DeadlineExceeded,
		"network error": errors.New("connection reset"),
		"408":           &monobank.APIError{StatusCode: http.StatusRequestTimeout},
		"429":           &monobank.APIError{StatusCode: http.StatusTooManyRequests},
		"500":           &monobank.APIError{StatusCode: http.StatusInternalServerError},
		"204":           &monobank.APIError{StatusCode: http.StatusNoContent},
		"302":           &monobank.APIError{StatusCode: http.StatusFound},
		"503":           &monobank.APIError{StatusCode: http.StatusServiceUnavailable},
	} {
		for _, switched := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, bank switched: %v", name, switched), func(t *testing.T) {
				opts := APIOptions{IngressURL: "https://relay.example/mono/hook", StateFile: filepath.Join(t.TempDir(), "relay.json")}
				r := newAPIRelay(t, opts)
				gets := fakeTargets(t, r)
				b := &switchingBank{adoptionBank: adoptionBank{url: "https://tickets.example/hook", err: cause}}
				b.duringSwitch = func() {
					if switched {
						b.url = opts.IngressURL
					}
				}
				err := r.AdoptExisting(t.Context(), b)
				require.ErrorIs(t, err, cause)
				assert.Contains(t, err.Error(), "unknown")
				assert.Contains(t, err.Error(), "again")
				before := r.Targets()
				require.Len(t, before, 1)
				held(t, r)

				b.err, b.duringSwitch = nil, func() {}
				for range 2 {
					require.NoError(t, r.AdoptExisting(t.Context(), b))
					assert.Equal(t, opts.IngressURL, b.url)
					assert.Equal(t, before, r.Targets())
				}
				if switched {
					assert.EqualValues(t, 1, gets.Load())
				}
				held(t, r)
			})
		}
	}
}

func TestValidationsPerOwnerAreLimited(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, key, _, w := heldKeyTarget(t, 1) // the first GET of the minute
		gets := fakeTargets(t, r)
		h := r.APIHandler()
		go func() {
			for range w.started {
				w.results <- nil
			}
		}()
		defer close(w.started)
		time.Sleep(10 * time.Second)
		for i := range maxChecksPerWindow - 1 {
			require.Equal(t, http.StatusOK,
				call(t, h, http.MethodPost, pathWebhook, key, fmt.Sprintf(`{"webHookUrl":"https://t%d.example/"}`, i)).Code)
		}
		writes := w.count
		want := r.Targets()
		for range 30 {
			rec := call(t, h, http.MethodPost, pathWebhook, key, `{"webHookUrl":"https://more.example/"}`)
			require.Equal(t, http.StatusTooManyRequests, rec.Code)
			assert.Equal(t, "RATE_LIMITED", errCode(t, rec))
			assert.Equal(t, "50", rec.Header().Get("Retry-After"))
		}
		assert.EqualValues(t, maxChecksPerWindow-1, gets.Load(), "nothing is fetched")
		assert.Equal(t, writes, w.count, "nothing is written")
		assert.Equal(t, want, r.Targets())
		assert.Empty(t, r.api.failures.clients, "not a failure of the credential")
		assert.Equal(t, http.StatusOK, call(t, h, http.MethodPost, pathWebhook, key, `{"webHookUrl":""}`).Code,
			"what needs no GET is not limited")
		assert.Equal(t, http.StatusOK, call(t, h, http.MethodPost, pathWebhook, adminSecret, hookBody).Code,
			"another credential has its own limit")

		time.Sleep(50 * time.Second)
		more := `{"webHookUrl":"https://more.example/"}`
		assert.Equal(t, http.StatusOK, call(t, h, http.MethodPost, pathWebhook, key, more).Code, "the window slides")
		rec := call(t, h, http.MethodPost, pathWebhook, key, more)
		assert.Equal(t, http.StatusTooManyRequests, rec.Code)
		assert.Equal(t, "10", rec.Header().Get("Retry-After"))
	})
}

func TestValidationsInFlightAreLimited(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newAPIRelay(t, APIOptions{AdminSecret: NewSecret(adminSecret)})
		h := r.APIHandler()
		answered := make(chan struct{})
		gets := 0
		var mu sync.Mutex
		r.api.strictClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			mu.Lock()
			gets++
			mu.Unlock()
			<-answered

			return answer(http.StatusOK, "", nil), nil
		})}
		var wg sync.WaitGroup
		keys := make([]string, maxChecks+1)
		for i := range keys {
			keys[i] = issueForTarget(t, r, 2)
		}
		for _, key := range keys[:maxChecks] {
			wg.Go(func() {
				assert.Equal(t, http.StatusOK, call(t, h, http.MethodPost, pathWebhook, key, hookBody).Code)
			})
			synctest.Wait()
			if key == keys[0] {
				rec := call(t, h, http.MethodPost, pathWebhook, key, `{"webHookUrl":"https://two.example/"}`)
				assert.Equal(t, http.StatusTooManyRequests, rec.Code, "one at a time for a credential")
				assert.Equal(t, "5", rec.Header().Get("Retry-After"))
			}
		}
		last := keys[maxChecks]
		rec := call(t, h, http.MethodPost, pathWebhook, last, hookBody)
		assert.Equal(t, http.StatusTooManyRequests, rec.Code)
		assert.Equal(t, "RATE_LIMITED", errCode(t, rec))
		assert.Equal(t, maxChecks, gets)
		assert.Empty(t, r.Targets())
		b := &adoptionBank{url: "https://old.example/"}
		err := r.AdoptExisting(t.Context(), b)
		var aerr *apiError
		require.ErrorAs(t, err, &aerr, "adoption is under the same limit")
		assert.Equal(t, "RATE_LIMITED", aerr.code)
		assert.Equal(t, "https://old.example/", b.url)

		close(answered)
		wg.Wait()
		assert.Len(t, r.Targets(), maxChecks)
		assert.Equal(t, http.StatusOK, call(t, h, http.MethodPost, pathWebhook, last, hookBody).Code)
	})
}

func TestCheckLimiterForgetsIdleOwners(t *testing.T) {
	var l checkLimiter
	now := time.Unix(1_800_000_000, 0)
	for i := range 100 {
		_, ok := l.begin(fmt.Sprint(i), now)
		require.True(t, ok)
		l.end(fmt.Sprint(i))
	}
	_, ok := l.begin("busy", now)
	require.True(t, ok)
	_, ok = l.begin("last", now.Add(checkWindow))
	require.True(t, ok)
	assert.Len(t, l.owners, 2, "the busy one and the new one")
	assert.Equal(t, 2, l.inFlight)
}

// A stored target that the options no longer allow is loaded paused,
// reported and listed; the file keeps it as it was.
func TestStoredTargetTheOptionsForbidIsHeldBack(t *testing.T) {
	base := APIOptions{
		IngressURL: "https://relay.example/hook", AdminSecret: NewSecret(adminSecret), AllowPrivateTargets: true,
		StateFile: filepath.Join(t.TempDir(), "relay.json"),
	}
	r := newAPIRelay(t, base)
	fakeTargets(t, r)
	h := r.APIHandler()
	key := issueForTarget(t, r, 2)
	keyID, _ := parseKey(key)
	for _, url := range []string{"https://one.example/s3cret", "https://two.example/s3cret"} {
		require.Equal(t, http.StatusOK, call(t, h, http.MethodPost, pathWebhook, key, `{"webHookUrl":"`+url+`"}`).Code)
	}
	require.Equal(t, http.StatusOK,
		call(t, h, http.MethodPost, pathWebhook, adminSecret, `{"webHookUrl":"https://10.0.0.1/s3cret"}`).Code)
	all := r.Targets()
	file, err := os.ReadFile(base.StateFile)
	require.NoError(t, err)

	const oneSlot = `"maxTargets": 1`
	for name, tt := range map[string]struct {
		change func(o *APIOptions, state []byte) []byte
		held   int // index in all
		status int
		code   string
	}{
		"address rules": {func(o *APIOptions, state []byte) []byte {
			o.AllowPrivateTargets = false

			return state
		}, 2, http.StatusUnprocessableEntity, "TARGET_ADDRESS_FORBIDDEN"},
		"ingress": {func(o *APIOptions, state []byte) []byte {
			o.IngressURL = "https://two.example/s3cret"

			return state
		}, 1, http.StatusUnprocessableEntity, "TARGET_ADDRESS_FORBIDDEN"},
		"MaxTargets": {func(o *APIOptions, state []byte) []byte {
			o.MaxTargets = 2

			return state
		}, 2, http.StatusConflict, "TOO_MANY_TARGETS"},
		"the key's slots": {func(_ *APIOptions, state []byte) []byte {
			return []byte(strings.Replace(string(state), `"maxTargets": 2`, oneSlot, 1))
		}, 1, http.StatusConflict, "KEY_FULL"},
		"plain http": {func(_ *APIOptions, state []byte) []byte {
			return []byte(strings.Replace(string(state), "https://two.example", "http://two.example", 1))
		}, 1, http.StatusUnprocessableEntity, "TARGET_ADDRESS_FORBIDDEN"},
		// Files written before these were refused may have them.
		"a space in the URL": {func(_ *APIOptions, state []byte) []byte {
			return []byte(strings.Replace(string(state), "https://two.example/", "https://two.example/a ", 1))
		}, 1, http.StatusBadRequest, "BAD_REQUEST"},
		"a host that cannot be": {func(_ *APIOptions, state []byte) []byte {
			return []byte(strings.Replace(string(state), "https://two.example/", "https://two..example/", 1))
		}, 1, http.StatusUnprocessableEntity, "TARGET_ADDRESS_FORBIDDEN"},
	} {
		t.Run(name, func(t *testing.T) {
			opts := base
			opts.StateFile = filepath.Join(t.TempDir(), "relay.json")
			state := tt.change(&opts, file)
			require.NoError(t, os.WriteFile(opts.StateFile, state, 0o600))
			var reported []error
			r, err := New(Options{AnyAccount: true, API: &opts, OnError: func(err error) { reported = append(reported, err) }})
			require.NoError(t, err)
			gets := fakeTargets(t, r)
			h := r.APIHandler()
			now, err := os.ReadFile(opts.StateFile)
			require.NoError(t, err)
			assert.Equal(t, state, now, "New does not write the file")

			held := all[tt.held]
			require.Len(t, reported, 1)
			assert.Contains(t, reported[0].Error(), held.ID)
			assert.Contains(t, reported[0].Error(), held.Owner)
			assert.NotContains(t, reported[0].Error(), "s3cret")
			assert.NotContains(t, reported[0].Error(), held.Host)

			var list struct{ Targets []targetAnswer }
			require.NoError(t, json.Unmarshal(call(t, h, http.MethodGet, pathTargets, adminSecret, "").Body.Bytes(), &list))
			require.Len(t, list.Targets, 3)
			for i, got := range list.Targets {
				assert.Equal(t, i == tt.held, got.Paused, all[i].Host)
				g := r.registrations(false)[i]
				assert.Equal(t, i == tt.held, g.target.paused, "its queue takes nothing")
				assert.Contains(t, fmt.Sprint(g.LogValue()), fmt.Sprintf("paused=%v", i == tt.held))
			}
			assert.NotContains(t, wantedHosts(r), held.Host)
			assert.Len(t, wantedHosts(r), 2)

			token, path := adminSecret, pathTargets+"/"+held.ID
			if held.Owner == keyID {
				token = key
			}
			rec := call(t, h, http.MethodPatch, path, token, `{"paused":false}`)
			assert.Equal(t, tt.status, rec.Code)
			assert.Equal(t, tt.code, errCode(t, rec))
			assert.NotContains(t, wantedHosts(r), held.Host)
			require.Equal(t, http.StatusOK, call(t, h, http.MethodPatch, path, token, `{"filter":{"direction":"credit"}}`).Code)
			assert.NotContains(t, wantedHosts(r), held.Host, "another change does not resume it")
			saved := savedTargets(t, r)
			require.Len(t, saved, 3)
			for _, s := range saved {
				assert.False(t, s.Paused, "the file keeps what the owner set")
			}
			assert.Zero(t, gets.Load())

			// Options that allow it again bring it back.
			again := base
			again.StateFile = opts.StateFile
			if bytes.Equal(state, file) { // not a change of the file
				crash(r)
				back := newAPIRelay(t, again)
				assert.Contains(t, wantedHosts(back), held.Host)
			}
			require.Equal(t, http.StatusNoContent, call(t, h, http.MethodDelete, path, token, "").Code)
			assert.Len(t, r.Targets(), 2)
		})
	}
}

// Room made by deleting another target lets the owner resume it.
func TestHeldBackTargetIsResumedOnceAllowed(t *testing.T) {
	opts := APIOptions{AdminSecret: NewSecret(adminSecret), StateFile: filepath.Join(t.TempDir(), "relay.json")}
	r := newAPIRelay(t, opts)
	fakeTargets(t, r)
	for _, url := range []string{"https://one.example/", "https://two.example/"} {
		require.Equal(t, http.StatusOK,
			call(t, r.APIHandler(), http.MethodPost, pathTargets, adminSecret, `{"url":"`+url+`"}`).Code)
	}
	opts.MaxTargets = 1
	crash(r)
	r = newAPIRelay(t, opts)
	fakeTargets(t, r)
	h := r.APIHandler()
	ts := r.Targets()
	require.Len(t, ts, 2)
	assert.Equal(t, []string{"one.example"}, wantedHosts(r))
	path := pathTargets + "/" + ts[1].ID
	// A pause of its owner's does not take the place of the check.
	for _, paused := range []string{`{"paused":true}`, `{"paused":false}`} {
		rec := call(t, h, http.MethodPatch, path, adminSecret, paused)
		if paused == `{"paused":true}` {
			require.Equal(t, http.StatusOK, rec.Code)

			continue
		}
		assert.Equal(t, http.StatusConflict, rec.Code)
		assert.Equal(t, "TOO_MANY_TARGETS", errCode(t, rec))
	}
	require.Equal(t, http.StatusNoContent, call(t, h, http.MethodDelete, pathTargets+"/"+ts[0].ID, adminSecret, "").Code)
	assert.Empty(t, wantedHosts(r))
	require.Equal(t, http.StatusOK, call(t, h, http.MethodPatch, path, adminSecret, `{"paused":false}`).Code)
	assert.Equal(t, []string{"two.example"}, wantedHosts(r))
}

// A program sets its webhook at each start and knows nothing of pauses: 200
// has to mean that it gets events. So its URL registered again is refused
// while the options do not allow it, and brings it back once they do. What
// its owner paused stays paused.
func TestHeldBackTargetRegisteredAgain(t *testing.T) {
	for _, slots := range []int{1, 2} {
		for _, paused := range []bool{false, true} {
			t.Run(fmt.Sprintf("slots %d, paused %v", slots, paused), func(t *testing.T) {
				opts := APIOptions{AdminSecret: NewSecret(adminSecret), StateFile: filepath.Join(t.TempDir(), "relay.json")}
				r := newAPIRelay(t, opts)
				fakeTargets(t, r)
				require.Equal(t, http.StatusOK,
					call(t, r.APIHandler(), http.MethodPost, pathTargets, adminSecret, `{"url":"https://one.example/"}`).Code)
				key := issueForTarget(t, r, slots)
				require.Equal(t, http.StatusOK, call(t, r.APIHandler(), http.MethodPost, pathWebhook, key, hookBody).Code)
				if paused {
					require.Equal(t, http.StatusOK, call(t, r.APIHandler(), http.MethodPatch,
						pathTargets+"/"+r.Targets()[1].ID, key, `{"paused":true}`).Code)
				}
				opts.MaxTargets = 1
				crash(r)
				r = newAPIRelay(t, opts)
				fakeTargets(t, r)
				h := r.APIHandler()
				rec := call(t, h, http.MethodPost, pathWebhook, key, hookBody)
				assert.Equal(t, http.StatusConflict, rec.Code)
				assert.Equal(t, "TOO_MANY_TARGETS", errCode(t, rec))
				assert.Equal(t, []string{"one.example"}, wantedHosts(r))

				require.Equal(t, http.StatusNoContent,
					call(t, h, http.MethodDelete, pathTargets+"/"+r.Targets()[0].ID, adminSecret, "").Code)
				require.Equal(t, http.StatusOK, call(t, h, http.MethodPost, pathWebhook, key, hookBody).Code)
				want := []string{"tickets.example"}
				if paused {
					want = []string{}
				}
				assert.Equal(t, want, wantedHosts(r))
				assert.Equal(t, paused, savedTargets(t, r)[0].Paused)
				held(t, r)
			})
		}
	}
}

// With several slots the same URL sent again is not validated, so it says
// nothing about the target.
func TestSameURLWithoutAGetKeepsTheFailureCount(t *testing.T) {
	r, key, _, w := heldKeyTarget(t, 2)
	w.letGo()
	tg := r.registrations(false)[0].target
	tg.mu.Lock()
	tg.noteHealth(false, time.Now().Add(-time.Hour))
	since := tg.failingSince
	tg.mu.Unlock()
	gets := fakeTargets(t, r)
	require.Equal(t, http.StatusOK, call(t, r.APIHandler(), http.MethodPost, pathWebhook, key, hookBody).Code)
	assert.Zero(t, gets.Load())
	assert.Equal(t, since, tg.failingSince)
	require.NotNil(t, savedTargets(t, r)[0].FailingSince)
}

// The account has one slot, and any number of targets that take none.
func TestStoredTargetsWithoutASlotAreNotHeldBack(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.json")
	r := newAPIRelay(t, APIOptions{AdminSecret: NewSecret(adminSecret), StateFile: path})
	fakeTargets(t, r)
	for i, to := range []string{pathTargets, pathWebhook, pathTargets} {
		field := "url"
		if to == pathWebhook {
			field = "webHookUrl"
		}
		require.Equal(t, http.StatusOK, call(t, r.APIHandler(), http.MethodPost, to, adminSecret,
			fmt.Sprintf(`{"%s":"https://t%d.example/"}`, field, i)).Code)
	}
	state, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path,
		[]byte(strings.ReplaceAll(string(state), `"owner": "admin"`, `"owner": "account"`)), 0o600))
	crash(r)
	r = newAPIRelay(t, APIOptions{StateFile: path, AccountCheck: &AccountCheck{ClientID: ownerID}})
	assert.Equal(t, []string{"t0.example", "t1.example", "t2.example"}, wantedHosts(r))
}

// A GET that panics does not keep its owner's place.
func TestPanicInAValidationFreesItsPlace(t *testing.T) {
	r := adminRelay(t)
	key := issueForTarget(t, r, 1)
	r.api.strictClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		panic("transport")
	})}
	assert.Panics(t, func() { call(t, r.APIHandler(), http.MethodPost, pathWebhook, key, hookBody) })
	assert.Zero(t, r.api.checks.inFlight)
	fakeTargets(t, r)
	assert.Equal(t, http.StatusOK, call(t, r.APIHandler(), http.MethodPost, pathWebhook, key, hookBody).Code)
}

// The admin's and the account's targets are paused when the options no
// longer have their credential.
func TestStoredTargetsOfAMissingCredentialAreHeldBack(t *testing.T) {
	opts := APIOptions{AdminSecret: NewSecret(adminSecret), StateFile: filepath.Join(t.TempDir(), "relay.json")}
	r := newAPIRelay(t, opts)
	fakeTargets(t, r)
	require.Equal(t, http.StatusOK, call(t, r.APIHandler(), http.MethodPost, pathWebhook, adminSecret, hookBody).Code)
	state, err := os.ReadFile(opts.StateFile)
	require.NoError(t, err)
	for _, owner := range []string{ownerAdmin, ownerAccount} {
		require.NoError(t, os.WriteFile(opts.StateFile,
			[]byte(strings.Replace(string(state), `"owner": "admin"`, `"owner": "`+owner+`"`, 1)), 0o600))
		crash(r)
		next := newAPIRelay(t, APIOptions{StateFile: opts.StateFile})
		assert.Len(t, next.Targets(), 1)
		assert.Empty(t, wantedHosts(next), owner)
		crash(next)
	}
}

// Adopting puts the old webhook behind the relay, so it cannot be left
// paused: the bank is not switched then.
func TestAdoptionOfAHeldBackTargetIsRefused(t *testing.T) {
	opts := APIOptions{AdminSecret: NewSecret(adminSecret), StateFile: filepath.Join(t.TempDir(), "relay.json")}
	r := newAPIRelay(t, opts)
	fakeTargets(t, r)
	require.Equal(t, http.StatusOK,
		call(t, r.APIHandler(), http.MethodPost, pathTargets, adminSecret, `{"url":"https://one.example/"}`).Code)
	b := &adoptionBank{url: "https://old.example/", err: context.DeadlineExceeded}
	require.Error(t, r.AdoptExisting(t.Context(), b))
	require.Len(t, r.Targets(), 2)
	b.err = nil
	opts.MaxTargets = 1
	crash(r)
	r = newAPIRelay(t, opts)
	fakeTargets(t, r)
	require.ErrorIs(t, r.AdoptExisting(t.Context(), b), errTooManyTargets)
	assert.Equal(t, "https://old.example/", b.url)
	first := r.Targets()[0]
	require.Equal(t, http.StatusNoContent,
		call(t, r.APIHandler(), http.MethodDelete, pathTargets+"/"+first.ID, adminSecret, "").Code)
	require.NoError(t, r.AdoptExisting(t.Context(), b))
	assert.Equal(t, []string{"old.example"}, wantedHosts(r))
}

// Another URL in the slot of a held-back target is under the same limit.
func TestHeldBackSlotTakesNoNewURL(t *testing.T) {
	opts := APIOptions{AdminSecret: NewSecret(adminSecret), StateFile: filepath.Join(t.TempDir(), "relay.json")}
	r := newAPIRelay(t, opts)
	fakeTargets(t, r)
	require.Equal(t, http.StatusOK,
		call(t, r.APIHandler(), http.MethodPost, pathTargets, adminSecret, `{"url":"https://one.example/"}`).Code)
	key := issueForTarget(t, r, 1)
	require.Equal(t, http.StatusOK, call(t, r.APIHandler(), http.MethodPost, pathWebhook, key, hookBody).Code)
	opts.MaxTargets = 1
	crash(r)
	r = newAPIRelay(t, opts)
	fakeTargets(t, r)
	rec := call(t, r.APIHandler(), http.MethodPost, pathWebhook, key, `{"webHookUrl":"https://new.example/"}`)
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, "TOO_MANY_TARGETS", errCode(t, rec))
	assert.Equal(t, []string{"one.example"}, wantedHosts(r))
	held(t, r)
}

// A state file that holds more of a key's targets than its maxTargets
// allows refuses the held-back target when it is registered again, rather
// than storing it twice.
// A key with one slot takes a new address in place of its live target,
// also when a hand-edited file holds more targets than the key may have.
func TestOneSlotKeyReplacesItsTargetWhenFileHoldsMore(t *testing.T) {
	opts := APIOptions{AdminSecret: NewSecret(adminSecret), StateFile: filepath.Join(t.TempDir(), "relay.json")}
	r := newAPIRelay(t, opts)
	fakeTargets(t, r)
	key := issueForTarget(t, r, 2)
	for _, body := range []string{`{"webHookUrl":"https://one.example/"}`, `{"webHookUrl":"https://two.example/"}`} {
		require.Equal(t, http.StatusOK, call(t, r.APIHandler(), http.MethodPost, pathWebhook, key, body).Code)
	}
	state, err := os.ReadFile(opts.StateFile)
	require.NoError(t, err)
	edited := strings.Replace(string(state), `"maxTargets": 2`, `"maxTargets": 1`, 1)
	require.NotEqual(t, string(state), edited, "the key's maxTargets is in the file")
	require.NoError(t, os.WriteFile(opts.StateFile, []byte(edited), 0o600))

	crash(r)
	r = newAPIRelay(t, opts)
	fakeTargets(t, r)
	h := r.APIHandler()
	require.Equal(t, []string{"one.example"}, wantedHosts(r), "the second target is held back")
	rec := call(t, h, http.MethodPost, pathWebhook, key, `{"webHookUrl":"https://new.example/"}`)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, []string{"new.example"}, wantedHosts(r))
	saved := savedTargets(t, r)
	require.Len(t, saved, 2, "the held-back target stays stored")
	assert.Equal(t, "https://new.example/", saved[0].URL)
	assert.Equal(t, "https://two.example/", saved[1].URL)
}

func TestHeldBackTargetIsNotStoredTwice(t *testing.T) {
	opts := APIOptions{AdminSecret: NewSecret(adminSecret), StateFile: filepath.Join(t.TempDir(), "relay.json")}
	r := newAPIRelay(t, opts)
	fakeTargets(t, r)
	key := issueForTarget(t, r, 2)
	h := r.APIHandler()
	for _, body := range []string{`{"webHookUrl":"https://one.example/"}`, `{"webHookUrl":"https://two.example/"}`} {
		require.Equal(t, http.StatusOK, call(t, h, http.MethodPost, pathWebhook, key, body).Code)
	}
	state, err := os.ReadFile(opts.StateFile)
	require.NoError(t, err)
	edited := strings.Replace(string(state), `"maxTargets": 2`, `"maxTargets": 1`, 1)
	require.NotEqual(t, string(state), edited, "the key's maxTargets is in the file")
	require.NoError(t, os.WriteFile(opts.StateFile, []byte(edited), 0o600))

	crash(r)
	r = newAPIRelay(t, opts)
	fakeTargets(t, r)
	h = r.APIHandler()
	require.Len(t, r.Targets(), 2)
	assert.Equal(t, []string{"one.example"}, wantedHosts(r), "the second target is held back")
	rec := call(t, h, http.MethodPost, pathWebhook, key, `{"webHookUrl":"https://two.example/"}`)
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, "KEY_FULL", errCode(t, rec))
	assert.Equal(t, []string{"one.example"}, wantedHosts(r))
	saved := savedTargets(t, r)
	require.Len(t, saved, 2, "the held-back target is not stored twice")
	assert.Equal(t, "https://one.example/", saved[0].URL)
	assert.Equal(t, "https://two.example/", saved[1].URL)
	held(t, r)
	crash(r)
	assert.Len(t, newAPIRelay(t, opts).Targets(), 2, "the state file loads again")
}

// Registering a held-back target again counts failures anew when the target
// is live: immediately when it is not paused by its owner, or after the GET
// that a one-slot registration validates. A target its owner paused keeps
// its old failure count while it stays paused.
func TestHeldBackTargetRegisteredAgainCountsFailuresAnew(t *testing.T) {
	for name, tt := range map[string]struct {
		slots     int
		paused    bool
		recovered bool
	}{
		"several slots, unpaused": {slots: 2, paused: false, recovered: true},
		"several slots, paused":   {slots: 2, paused: true, recovered: false},
		"one slot, paused":        {slots: 1, paused: true, recovered: true},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				opts := APIOptions{
					AdminSecret: NewSecret(adminSecret), StateFile: filepath.Join(t.TempDir(), "relay.json"), MaxTargets: 2,
				}
				r := newAPIRelay(t, opts)
				fakeTargets(t, r)
				h := r.APIHandler()
				key := issueForTarget(t, r, tt.slots)
				if tt.slots == 1 {
					require.Equal(t, http.StatusOK,
						call(t, h, http.MethodPost, pathTargets, adminSecret, `{"url":"https://one.example/"}`).Code)
					require.Equal(t, http.StatusOK,
						call(t, h, http.MethodPost, pathWebhook, key, `{"webHookUrl":"https://two.example/"}`).Code)
				} else {
					for _, url := range []string{"https://one.example/", "https://two.example/"} {
						require.Equal(t, http.StatusOK,
							call(t, h, http.MethodPost, pathWebhook, key, `{"webHookUrl":"`+url+`"}`).Code)
					}
				}
				r.send = func(context.Context, *target, *forward) outcome {
					return outcome{kind: refused, reason: "HTTP 400"}
				}
				require.NoError(t, r.Forward(t.Context(), delivery(t, stmt("jar", "first", 1))))
				synctest.Wait()
				saved := savedTargets(t, r)
				require.Len(t, saved, 2)
				require.NotNil(t, saved[0].FailingSince)
				require.NotNil(t, saved[1].FailingSince)
				old := *saved[1].FailingSince
				if tt.paused {
					require.Equal(t, http.StatusOK,
						call(t, h, http.MethodPatch, pathTargets+"/"+r.Targets()[1].ID, key, `{"paused":true}`).Code)
				}
				time.Sleep(25 * time.Hour)

				opts.MaxTargets = 1
				crash(r)
				r = newAPIRelay(t, opts)
				fakeTargets(t, r)
				h = r.APIHandler()
				require.Len(t, r.Targets(), 2)
				assert.Equal(t, []string{"one.example"}, wantedHosts(r), "the second target is held back")
				require.Equal(t, http.StatusNoContent,
					call(t, h, http.MethodDelete, pathTargets+"/"+r.Targets()[0].ID, adminSecret, "").Code)
				saved = savedTargets(t, r)
				require.Len(t, saved, 1)
				require.NotNil(t, saved[0].FailingSince)
				assert.Equal(t, old, *saved[0].FailingSince)
				assert.Equal(t, tt.paused, saved[0].Paused)

				require.Equal(t, http.StatusOK,
					call(t, h, http.MethodPost, pathWebhook, key, `{"webHookUrl":"https://two.example/"}`).Code)
				saved = savedTargets(t, r)
				require.Len(t, saved, 1)
				assert.Equal(t, tt.paused, saved[0].Paused)
				if tt.recovered {
					assert.Nil(t, saved[0].FailingSince, "the failure count starts anew")
				} else {
					require.NotNil(t, saved[0].FailingSince)
					assert.Equal(t, old, *saved[0].FailingSince, "the old failure count is kept")
				}
				tg := r.registrations(false)[0].target
				tg.mu.Lock()
				failingSince := tg.failingSince
				tg.mu.Unlock()
				assert.Equal(t, tt.recovered, failingSince.IsZero())

				if tt.recovered && !tt.paused {
					r.send = func(context.Context, *target, *forward) outcome {
						return outcome{kind: refused, reason: "HTTP 400"}
					}
					require.NoError(t, r.Forward(t.Context(), delivery(t, stmt("jar", "second", 1))))
					synctest.Wait()
					require.Len(t, r.Targets(), 1, "a new failure does not remove the target")
					saved = savedTargets(t, r)
					require.NotNil(t, saved[0].FailingSince)
					assert.Equal(t, time.Now().Unix(), *saved[0].FailingSince)
					assert.NotEqual(t, old, *saved[0].FailingSince)
				}
			})
		})
	}
}

// The answer of registering a held-back target again says that it is live,
// not paused as it was while held back.
func TestHeldBackTargetRegisteredAgainIsNotPausedInTheAnswer(t *testing.T) {
	opts := APIOptions{
		AdminSecret: NewSecret(adminSecret), StateFile: filepath.Join(t.TempDir(), "relay.json"), MaxTargets: 2,
	}
	r := newAPIRelay(t, opts)
	fakeTargets(t, r)
	h := r.APIHandler()
	for _, url := range []string{"https://one.example/", "https://two.example/"} {
		require.Equal(t, http.StatusOK,
			call(t, h, http.MethodPost, pathTargets, adminSecret, `{"url":"`+url+`"}`).Code)
	}
	opts.MaxTargets = 1
	crash(r)
	r = newAPIRelay(t, opts)
	fakeTargets(t, r)
	h = r.APIHandler()
	require.Len(t, r.Targets(), 2)
	assert.Equal(t, []string{"one.example"}, wantedHosts(r), "two.example is held back")
	require.Equal(t, http.StatusNoContent,
		call(t, h, http.MethodDelete, pathTargets+"/"+r.Targets()[0].ID, adminSecret, "").Code)

	var answer struct {
		URL    string `json:"url"`
		Paused bool   `json:"paused"`
	}
	rec := call(t, h, http.MethodPost, pathTargets, adminSecret, `{"url":"https://two.example/"}`)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &answer))
	assert.Equal(t, "https://two.example/", answer.URL)
	assert.False(t, answer.Paused, "the answer says the target is live")
	assert.Equal(t, []string{"two.example"}, wantedHosts(r))
}
