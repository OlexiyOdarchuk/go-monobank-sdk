package business

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
)

const (
	thLogin  = "monobusiness-client-id"
	thSecret = "test-token-secret-for-the-vectors" // 33 bytes
	thOther  = "another-token-secret-for-a-rotation"

	thMinute = 29817394 // of Unix time 1789043696

	// The expected tokens were computed with openssl, not with this package:
	//
	//	printf 'monobank/business/token/1\n%s\n%s' 29817394 monobusiness-client-id |
	//		openssl dgst -sha256 -hmac test-token-secret-for-the-vectors -binary |
	//		basenc --base64url | tr -d =
	thVector = "kk9Cqz0JmR60ZWuYhyUQjIwG5iaaXbG_5OSl7ioiRvo"
	// The same with the minute 29817395.
	thVectorNext = "xrujkqwtEf1xuOSP_3xFoxy8_sjSNJ7G3nVw5hqLCWU"
	// The same as thVector with the login клієнт.
	thVectorUkrainian = "vfA8sHURQd5hgDz1romMFBFjUrMQYOQ1kyvAq7NTrGo"
)

var thVerbs = []string{"%v", "%+v", "%#v", "%s", "%d", "%q", "%x"}

// thRun is a token handler with what it reported.
type thRun struct {
	*TokenHandler
	errs []error
}

func newTokenRun(t testing.TB, credentials ...TokenCredentials) *thRun {
	t.Helper()
	if len(credentials) == 0 {
		credentials = []TokenCredentials{{Login: thLogin, TokenSecret: thSecret}}
	}
	run := &thRun{}
	h, err := NewTokenHandler(TokenHandlerOptions{
		Credentials: credentials,
		OnError:     func(err error) { run.errs = append(run.errs, err) },
	})
	require.NoError(t, err)
	run.TokenHandler = h
	return run
}

func (run *thRun) send(r *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	run.ServeHTTP(rec, r)
	return rec
}

func (run *thRun) post(body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/token", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	return run.send(r)
}

// issue asks for a token as the bank does.
func (run *thRun) issue(t testing.TB, login, secret string) string {
	t.Helper()
	rec := run.send(monobanktest.BusinessTokenRequest(t, "/token", login, secret))
	require.Equal(t, 200, rec.Code)
	var body struct {
		AccessToken string `json:"access_token"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.NotEmpty(t, body.AccessToken)
	return body.AccessToken
}

// wantRefusal checks the status, the body {"error":"<text>"} and the single
// report to OnError.
func (run *thRun) wantRefusal(t *testing.T, rec *httptest.ResponseRecorder, status int, kind error) {
	t.Helper()
	require.Equal(t, status, rec.Code)
	assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
	var body map[string]string
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, []string{"error"}, slices.Collect(maps.Keys(body)))
	assert.NotEmpty(t, body["error"])
	require.Len(t, run.errs, 1)
	assert.ErrorIs(t, run.errs[0], kind)
}

func TestAccessTokenAt_vectors(t *testing.T) {
	at := time.Unix(1789043696, 0)
	assert.Equal(t, thVector, accessTokenAt(thLogin, thSecret, unixMinute(at)))
	assert.Equal(t, thVectorNext, accessTokenAt(thLogin, thSecret, unixMinute(at.Add(time.Minute))))
	assert.Equal(t, thVectorUkrainian, accessTokenAt("клієнт", thSecret, unixMinute(at)))
}

func TestUnixMinute(t *testing.T) {
	const start = thMinute * 60
	assert.EqualValues(t, thMinute-1, unixMinute(time.Unix(start-1, 999_999_999)))
	assert.EqualValues(t, thMinute, unixMinute(time.Unix(start, 0)))
	assert.EqualValues(t, thMinute, unixMinute(time.Unix(start+59, 999_999_999)))
	assert.EqualValues(t, thMinute+1, unixMinute(time.Unix(start+60, 0)))
}

func TestAccessTokenAt_everyInputCounts(t *testing.T) {
	seen := map[string]bool{}
	for _, login := range []string{"a", "b", "1\na"} {
		for _, secret := range []string{thSecret, thOther} {
			for minute := range int64(20) {
				tok := accessTokenAt(login, secret, minute)
				raw, err := base64.RawURLEncoding.DecodeString(tok)
				require.NoError(t, err)
				assert.Len(t, raw, 32)
				seen[tok] = true
			}
		}
	}
	assert.Len(t, seen, 3*2*20)
}

// A token is in force for the whole expires_in and never 12 minutes after it
// was issued, wherever in a minute it was issued.
func TestAccessTokensAt_lifetime(t *testing.T) {
	credentials := newTokenCredentials([]TokenCredentials{{Login: thLogin, TokenSecret: thSecret}})
	for _, base := range []int64{0, thMinute * 60} {
		for _, second := range []int64{0, 1, 30, 58, 59} {
			issued := time.Unix(base+second, 0)
			tok := accessTokenAt(thLogin, thSecret, unixMinute(issued))
			valid := func(after int64) bool {
				return slices.Contains(accessTokensAt(credentials, issued.Add(time.Duration(after)*time.Second)), tok)
			}
			for after := range int64(accessTokenExpiresIn + 60 + 1) {
				if !valid(after) {
					t.Fatalf("issued at second %d: refused after %d s", second, after)
				}
			}
			// The last second is the end of the 12th minute.
			last := 12*60 - 1 - second
			for after := last - 2; after <= last+120; after++ {
				if valid(after) != (after <= last) {
					t.Fatalf("issued at second %d: valid after %d s is %v", second, after, valid(after))
				}
			}
		}
	}
}

// An instance whose clock is up to a minute behind accepts the token.
func TestAccessTokensAt_clockBehind(t *testing.T) {
	credentials := newTokenCredentials([]TokenCredentials{{Login: thLogin, TokenSecret: thSecret}})
	for second := range int64(60) {
		issued := time.Unix(thMinute*60+second, 0)
		tok := accessTokenAt(thLogin, thSecret, unixMinute(issued))
		assert.Contains(t, accessTokensAt(credentials, issued.Add(-time.Minute)), tok)
		assert.NotContains(t, accessTokensAt(credentials, issued.Add(-2*time.Minute)), tok)
	}
}

func TestAccessTokensAt_everyPair(t *testing.T) {
	now := time.Unix(1789043696, 0)
	got := accessTokensAt(newTokenCredentials([]TokenCredentials{
		{Login: thLogin, TokenSecret: thSecret}, {Login: thLogin, TokenSecret: thOther},
	}), now)
	assert.Len(t, got, 2*13)
	assert.Contains(t, got, thVector)
	assert.Contains(t, got, accessTokenAt(thLogin, thOther, thMinute))
	assert.Len(t, slices.Compact(slices.Sorted(slices.Values(got))), 2*13)
}

func TestReadTokenRequest(t *testing.T) {
	for _, tc := range []struct{ body, id, secret string }{
		{`{"client_id":"a","client_secret":"b"}`, "a", "b"},
		{" {\n\"client_secret\" : \"b\", \"client_id\":\"\\u0061\" }\r\n", "a", "b"},
		// Unknown fields are ignored, repeated ones and other cases included.
		{`{"grant_type":1,"grant_type":[{}],"Client_ID":"x","client_id":"a","client_secret":"b"}`, "a", "b"},
		{`{"client_id":" a ","client_secret":"\"\n"}`, " a ", "\"\n"},
	} {
		id, secret, err := readTokenRequest([]byte(tc.body))
		require.NoError(t, err, tc.body)
		assert.Equal(t, tc.id, id, tc.body)
		assert.Equal(t, tc.secret, secret, tc.body)
	}

	const notObject = "the body is not a JSON object"
	for body, want := range map[string]string{
		``:                      notObject,
		`PRIVATE`:               notObject,
		`"PRIVATE"`:             notObject,
		`null`:                  notObject,
		`[{"client_id":"a"}]`:   notObject,
		`{"client_id":"PRIVATE`: notObject,
		`{"client_id":"a","client_secret":"b"}{}`: notObject,
		`{"client_id":"a","client_secret":"b",}`:  notObject,
		`client_id=PRIVATE&client_secret=PRIVATE`: notObject,

		`{}`:                                      "client_id: missing",
		`{"client_secret":"PRIVATE"}`:             "client_id: missing",
		`{"CLIENT_ID":"a","client_secret":"b"}`:   "client_id: missing",
		`{"client_id":"PRIVATE"}`:                 "client_secret: missing",
		`{"client_id":"","client_secret":"b"}`:    "client_id: empty",
		`{"client_id":"a","client_secret":""}`:    "client_secret: empty",
		`{"client_id":null,"client_secret":"b"}`:  "client_id: not a string",
		`{"client_id":"a","client_secret":7}`:     "client_secret: not a string",
		`{"client_id":["a"],"client_secret":"b"}`: "client_id: not a string",
		// Half a surrogate pair, and a byte that is not UTF-8.
		`{"client_id":"\ud800","client_secret":"b"}`:                      "client_id: not a string",
		"{\"client_id\":\"a\",\"client_secret\":\"b\xff\"}":               "client_secret: not a string",
		`{"client_id":"a","client_id":"a","client_secret":"b"}`:           "client_id: repeated",
		`{"client_id":"a","client_secret":"b","client_\u0073ecret":"b"}`:  "client_secret: repeated",
		`{"client_id":"a","client_secret":"PRIVATE","client_secret":"b"}`: "client_secret: repeated",
	} {
		id, secret, err := readTokenRequest([]byte(body))
		require.ErrorIs(t, err, ErrTokenRequest, body)
		assert.Equal(t, ErrTokenRequest.Error()+": "+want, err.Error(), body)
		assert.Empty(t, id+secret, body)
	}
}

func TestMatchTokenCredentials(t *testing.T) {
	credentials := newTokenCredentials([]TokenCredentials{
		{Login: "one", TokenSecret: thSecret}, {Login: "two", TokenSecret: thOther}, {Login: "one", TokenSecret: thOther},
	})
	for _, tc := range []struct {
		id, secret string
		want       int // -1 for none
	}{
		{"one", thSecret, 0},
		{"two", thOther, 1},
		{"one", thOther, 2},
		{"two", thSecret, -1}, // each half is known, the pair is not
		{"one", thSecret + "x", -1},
		{"one", thSecret[:32], -1},
		{"One", thSecret, -1},
		{"one ", thSecret, -1},
		{thSecret, "one", -1},
		{"", "", -1},
	} {
		got, ok := matchTokenCredentials(credentials, tc.id, tc.secret)
		assert.Equal(t, tc.want >= 0, ok, "%q", tc.id)
		if tc.want >= 0 {
			assert.Equal(t, credentials[tc.want], got)
		} else {
			assert.Zero(t, got)
		}
	}
}

// As TestWebhookVerify_constantTimeSource, for matchTokenCredentials. The
// comparisons are of digests in arrays, so their length is always the same.
func TestMatchTokenCredentials_constantTimeSource(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "token_handler.go", nil, 0)
	require.NoError(t, err)
	found := false
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "matchTokenCredentials" {
			continue
		}
		found = true
		checkConstantTime(t, fn, []string{"subtle.ConstantTimeCompare", "subtle.ConstantTimeSelect"})
		compared := 0
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if f, ok := call.Fun.(*ast.SelectorExpr); ok && f.Sel.Name == "ConstantTimeCompare" {
				compared++
				for _, arg := range call.Args {
					assert.IsType(t, &ast.SliceExpr{}, arg)
				}
			}
			return true
		})
		assert.Equal(t, 2, compared, "the login and the secret")
	}
	assert.True(t, found)
	for _, name := range []string{"loginSum", "secretSum"} {
		field, ok := reflect.TypeFor[tokenCredential]().FieldByName(name)
		require.True(t, ok, name)
		assert.Equal(t, reflect.Array, field.Type.Kind(), name)
	}
}

func TestNewTokenHandler_refuses(t *testing.T) {
	good := TokenCredentials{Login: "PRIVATE", TokenSecret: strings.Repeat("s", 32)}
	for name, tc := range map[string]struct {
		credentials []TokenCredentials
		want        string
	}{
		"nil list":     {nil, "Credentials: the list is empty"},
		"empty list":   {[]TokenCredentials{}, "Credentials: the list is empty"},
		"empty login":  {[]TokenCredentials{{TokenSecret: good.TokenSecret}}, "Credentials[0].Login: it is empty or blank"},
		"empty secret": {[]TokenCredentials{good, {Login: "PRIVATE"}}, "Credentials[1].TokenSecret: it is empty or blank"},
		"login not UTF-8": {
			[]TokenCredentials{{Login: "PRIVATE\xff", TokenSecret: good.TokenSecret}},
			"Credentials[0].Login: it is not valid UTF-8",
		},
		"secret not UTF-8": {
			[]TokenCredentials{{Login: "PRIVATE", TokenSecret: good.TokenSecret + "\xff"}},
			"Credentials[0].TokenSecret: it is not valid UTF-8",
		},
		"31 bytes": {
			[]TokenCredentials{good, {Login: "PRIVATE", TokenSecret: "PRIVATE" + strings.Repeat("s", 24)}},
			"Credentials[1].TokenSecret: it is shorter than 32 bytes",
		},
	} {
		h, err := NewTokenHandler(TokenHandlerOptions{Credentials: tc.credentials})
		assert.Nil(t, h, name)
		require.ErrorIs(t, err, ErrInvalidTokenHandler, name)
		assert.Equal(t, ErrInvalidTokenHandler.Error()+": "+tc.want, err.Error(), name)
	}

	// The length is in bytes, and OnError is optional.
	for _, secret := range []string{good.TokenSecret, strings.Repeat("ї", 16)} {
		h, err := NewTokenHandler(TokenHandlerOptions{Credentials: []TokenCredentials{{Login: "l", TokenSecret: secret}}})
		require.NoError(t, err)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, monobanktest.BusinessTokenRequest(t, "/", "l", "wrong"))
		assert.Equal(t, 401, rec.Code)
	}
}

func TestNewTokenHandler_copiesCredentials(t *testing.T) {
	list := []TokenCredentials{{Login: thLogin, TokenSecret: thSecret}}
	run := newTokenRun(t, list...)
	list[0] = TokenCredentials{}
	run.issue(t, thLogin, thSecret)
}

func TestTokenHandler_issues(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(time.Until(time.Unix(1789043696, 0)))
		run := newTokenRun(t)
		rec := run.send(monobanktest.BusinessTokenRequest(t, "/token", thLogin, thSecret))

		assert.Equal(t, 200, rec.Code)
		assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
		assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
		assert.Equal(t, `{"access_token":"`+thVector+`","expires_in":600}`, strings.TrimSpace(rec.Body.String()))
		assert.Empty(t, run.errs)

		inForce, err := run.Tokens(t.Context())
		require.NoError(t, err)
		assert.Contains(t, inForce, thVector)
	})
}

// Each pair gets the token of its own secret, so removing a pair ends its
// tokens and no others.
func TestTokenHandler_tokenOfTheMatchedPair(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		both := newTokenRun(t, TokenCredentials{thLogin, thSecret}, TokenCredentials{thLogin, thOther})
		inForce, err := newTokenRun(t, TokenCredentials{thLogin, thOther}).Tokens(t.Context())
		require.NoError(t, err)
		assert.NotContains(t, inForce, both.issue(t, thLogin, thSecret))
		assert.Contains(t, inForce, both.issue(t, thLogin, thOther))
	})
}

func TestTokenHandler_refusals(t *testing.T) {
	good := `{"client_id":"` + thLogin + `","client_secret":"` + thSecret + `"}`

	t.Run("method", func(t *testing.T) {
		for _, method := range []string{"GET", "HEAD", "PUT", "OPTIONS"} {
			run := newTokenRun(t)
			rec := run.send(httptest.NewRequest(method, "/token", strings.NewReader(good)))
			assert.Equal(t, 405, rec.Code)
			assert.Equal(t, "POST", rec.Header().Get("Allow"))
			assert.Empty(t, run.errs)
		}
	})
	t.Run("credentials", func(t *testing.T) {
		var bodies []string
		for _, pair := range [][2]string{{"wrong", thSecret}, {thLogin, "wrong"}, {"wrong", "wrong"}} {
			run := newTokenRun(t)
			rec := run.send(monobanktest.BusinessTokenRequest(t, "/token", pair[0], pair[1]))
			run.wantRefusal(t, rec, 401, ErrTokenCredentials)
			bodies = append(bodies, rec.Body.String()+run.errs[0].Error())
		}
		assert.Len(t, slices.Compact(bodies), 1, "the answer tells which field is wrong")
	})
	t.Run("malformed", func(t *testing.T) {
		for _, body := range []string{"", "{}", good + good, strings.Replace(good, "client_id", "clientId", 1)} {
			run := newTokenRun(t)
			run.wantRefusal(t, run.post(body), 400, ErrTokenRequest)
		}
	})
	t.Run("size", func(t *testing.T) {
		fits := good + strings.Repeat(" ", 64<<10-len(good))
		assert.Equal(t, 200, newTokenRun(t).post(fits).Code)
		run := newTokenRun(t)
		run.wantRefusal(t, run.post(fits+" "), 413, ErrTokenRequest)
		_, ok := errors.AsType[*http.MaxBytesError](run.errs[0])
		assert.True(t, ok)
	})
	t.Run("broken off", func(t *testing.T) {
		run := newTokenRun(t)
		r := monobanktest.BusinessTokenRequest(t, "/token", thLogin, thSecret)
		cause := fmt.Errorf("PRIVATE: %w", io.ErrUnexpectedEOF)
		r.Body = io.NopCloser(whBrokenBody{strings.NewReader(good), cause})
		run.wantRefusal(t, run.send(r), 408, ErrTokenRequest)
		assert.ErrorIs(t, run.errs[0], io.ErrUnexpectedEOF)
		for _, verb := range thVerbs {
			assert.Equal(t, ErrTokenRequest.Error()+": the body did not arrive whole", fmt.Sprintf(verb, run.errs[0]), verb)
		}
	})
	t.Run("zero value", func(t *testing.T) {
		var h TokenHandler
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, monobanktest.BusinessTokenRequest(t, "/token", "", ""))
		assert.Equal(t, 503, rec.Code)
		inForce, err := h.Tokens(t.Context())
		assert.Empty(t, inForce)
		assert.ErrorIs(t, err, ErrInvalidTokenHandler)
	})
}

// An unusual Content-Type is reported and refuses nothing.
func TestTokenHandler_contentType(t *testing.T) {
	for _, value := range []string{"", "PRIVATE/x"} {
		run := newTokenRun(t)
		r := monobanktest.BusinessTokenRequest(t, "/token", thLogin, thSecret)
		r.Header.Del("Content-Type")
		if value != "" {
			r.Header.Set("Content-Type", value)
		}
		assert.Equal(t, 200, run.send(r).Code)
		require.Len(t, run.errs, 1)
		assert.Contains(t, run.errs[0].Error(), "Content-Type")
		assert.NotContains(t, run.errs[0].Error(), "PRIVATE")
	}
	run := newTokenRun(t)
	r := monobanktest.BusinessTokenRequest(t, "/token", thLogin, thSecret)
	r.Header.Set("Content-Type", "application/json; charset=utf-8")
	assert.Equal(t, 200, run.send(r).Code)
	assert.Empty(t, run.errs)
}

func TestTokenHandler_withWebhookHandler(t *testing.T) {
	const signing = "signing-secret"
	receiver := func(t *testing.T, tokens *thRun) func(accessToken string) int {
		h, err := NewWebhookHandler(WebhookHandlerOptions{
			SigningSecrets: []string{signing},
			Tokens:         tokens.Tokens,
			OnEvent:        func(context.Context, *WebhookEvent) error { return nil },
			OnUnparsed:     func(context.Context, *UnparsedWebhook) error { return nil },
		})
		require.NoError(t, err)
		return func(accessToken string) int {
			signer := monobanktest.NewBusinessWebhookSigner(t, signing, accessToken)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, signer.Request(t, "/webhook", "payment.incoming", []byte(whSpecEvent)))
			return rec.Code
		}
	}
	oldPair := TokenCredentials{Login: thLogin, TokenSecret: thSecret}
	newPair := TokenCredentials{Login: thLogin, TokenSecret: thOther}

	t.Run("lifetime and restart", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			time.Sleep(59 * time.Second) // the end of a minute, the shortest life
			tokens := newTokenRun(t)
			issued := tokens.issue(t, thLogin, thSecret)
			same := receiver(t, tokens)
			assert.Equal(t, 200, same(issued))
			assert.Equal(t, 401, same(issued+"x"))

			// Another handler with the same secret, as after a restart.
			restarted := receiver(t, newTokenRun(t))
			assert.Equal(t, 200, restarted(issued))
			time.Sleep(600 * time.Second)
			assert.Equal(t, 200, same(issued))
			assert.Equal(t, 200, restarted(issued))
			time.Sleep(120 * time.Second)
			assert.Equal(t, 401, same(issued))
			assert.Equal(t, 401, restarted(issued))
			assert.Equal(t, 200, restarted(tokens.issue(t, thLogin, thSecret)))
		})
	})
	t.Run("replacing the secret", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			issued := newTokenRun(t, oldPair).issue(t, thLogin, thSecret)
			both := newTokenRun(t, newPair, oldPair)
			send := receiver(t, both)
			assert.Equal(t, 200, send(issued))
			assert.Equal(t, 200, send(both.issue(t, thLogin, thSecret)))
			assert.Equal(t, 200, send(both.issue(t, thLogin, thOther)))
			assert.Equal(t, 401, receiver(t, newTokenRun(t, newPair))(issued))
		})
	})
}

func TestTokenHandler_masksSecrets(t *testing.T) {
	const login, secret = "PRIVATE-login", "PRIVATE-secret-0123456789-0123456789"
	run := newTokenRun(t, TokenCredentials{login, secret})
	issued := run.issue(t, login, secret)
	clean := func(where, out string) {
		t.Helper()
		for _, s := range []string{"PRIVATE", fmt.Sprintf("%x", "PRIVATE"), issued} {
			assert.NotContains(t, out, s, where)
		}
	}

	pair := TokenCredentials{Login: login, TokenSecret: secret}
	opts := TokenHandlerOptions{Credentials: []TokenCredentials{pair, pair}, OnError: func(error) {}, BodyTimeout: 3 * time.Second}
	for _, v := range []any{
		pair, &pair, []TokenCredentials{pair}, opts, &opts, run.TokenHandler, *run.TokenHandler,
		struct{ h *TokenHandler }{run.TokenHandler},
	} {
		for _, verb := range thVerbs {
			clean(fmt.Sprintf("%T %s", v, verb), fmt.Sprintf(verb, v))
		}
	}
	var log bytes.Buffer
	for _, logger := range []*slog.Logger{
		slog.New(slog.NewTextHandler(&log, nil)), slog.New(slog.NewJSONHandler(&log, nil)),
	} {
		logger.Info("x", "pair", pair, "opts", opts, "handler", run.TokenHandler)
	}
	clean("slog", log.String())
	assert.Equal(t, "{login:*** tokenSecret:***}", fmt.Sprint(pair))
	assert.Equal(t, "{login: tokenSecret:}", fmt.Sprint(TokenCredentials{}))
	assert.Equal(t, "{credentials:2 bodyTimeout:3s onErrorSet:true}", fmt.Sprint(opts))

	for _, body := range []string{
		`PRIVATE`, `{"client_id":"PRIVATE"}`, `{"client_id":"PRIVATE","client_secret":"PRIVATE"}`,
		`{"client_id":"` + login + `","client_secret":"PRIVATE"}`, `{"PRIVATE":1}`,
		`{"client_id":["PRIVATE"],"client_secret":"PRIVATE"}`, strings.Repeat("PRIVATE", 10_000),
	} {
		rec := run.post(body)
		assert.NotEqual(t, 200, rec.Code)
		clean("answer", rec.Body.String()+fmt.Sprint(rec.Header()))
	}
	require.Len(t, run.errs, 7)
	for _, err := range run.errs {
		for _, verb := range thVerbs {
			clean("OnError "+verb, fmt.Sprintf(verb, err))
		}
		clean("OnError slog", whLogged(err))
	}
}

func TestTokenCredentials_marshalJSONMasks(t *testing.T) {
	pair := TokenCredentials{Login: "PRIVATE-login", TokenSecret: "PRIVATE-secret-0123456789-0123456789"}
	const masked = `{"Login":"***","TokenSecret":"***"}`
	for want, v := range map[string]any{
		masked:                 pair,
		" " + masked:           &pair,
		`{"C":` + masked + `}`: struct{ C TokenCredentials }{pair},
		`[` + masked + `]`:     []TokenCredentials{pair},
		// An empty field stays visible.
		`{"Login":"","TokenSecret":""}`: TokenCredentials{},
	} {
		got, err := json.Marshal(v)
		require.NoError(t, err)
		assert.Equal(t, strings.TrimSpace(want), string(got))
	}

	var log bytes.Buffer
	slog.New(slog.NewJSONHandler(&log, nil)).Info("x", "pair", pair,
		"list", []TokenCredentials{pair}, "nested", struct{ C TokenCredentials }{pair})
	assert.NotContains(t, log.String(), "PRIVATE")
	assert.Contains(t, log.String(), `"list":[`+masked+`]`)
	assert.Contains(t, log.String(), `"nested":{"C":`+masked+`}`)
}

// A configuration written with json.Marshal holds the mask, which the
// constructor does not take for a secret.
func TestTokenCredentials_savedConfigIsRefused(t *testing.T) {
	saved, err := json.Marshal([]TokenCredentials{{Login: thLogin, TokenSecret: thSecret}})
	require.NoError(t, err)
	var loaded []TokenCredentials
	require.NoError(t, json.Unmarshal(saved, &loaded))
	_, err = NewTokenHandler(TokenHandlerOptions{Credentials: loaded})
	require.ErrorIs(t, err, ErrInvalidTokenHandler)
	assert.ErrorContains(t, err, "Credentials[0].TokenSecret: it is shorter than 32 bytes")
}

// The options hold a function, so encoding/json refuses them, and a handler
// has no exported fields.
func TestTokenHandler_marshalJSON(t *testing.T) {
	out, err := json.Marshal(TokenHandlerOptions{
		Credentials: []TokenCredentials{{Login: thLogin, TokenSecret: thSecret}},
	})
	assert.Empty(t, out)
	_, ok := errors.AsType[*json.UnsupportedTypeError](err)
	assert.True(t, ok, "%v", err)

	out, err = json.Marshal(newTokenRun(t).TokenHandler)
	require.NoError(t, err)
	assert.Equal(t, `{}`, string(out))
}

// FuzzTokenRequest compares the answer with a second reading of the body
// made with encoding/json.
func FuzzTokenRequest(f *testing.F) {
	good := `{"client_id":"` + thLogin + `","client_secret":"` + thSecret + `"}`
	f.Add([]byte(good))
	f.Add([]byte(good + " "))
	f.Add([]byte(good + "{"))
	f.Add([]byte(strings.Replace(good, "{", `{"client_id":"x",`, 1)))
	f.Add([]byte(strings.Replace(good, "{", `{"new":{"client_id":[1e9,null]},`, 1)))
	f.Add([]byte(strings.Replace(good, "client_id", `client\u005fid`, 1)))
	f.Add([]byte(strings.ToUpper(good)))
	f.Add([]byte(`{"client_id":"` + thLogin + `","client_secret":null}`))
	f.Add([]byte("{\"client_id\":\"\xff\"}"))
	f.Add([]byte(nil))
	f.Fuzz(func(t *testing.T, body []byte) {
		if len(body) > 9000 {
			// encoding/json limits the nesting to 10000, the handler does not.
			t.Skip()
		}
		id, secret, read := thIndependentRead(body)
		want := 400
		switch {
		case read && id == thLogin && secret == thSecret:
			want = 200
		case read:
			want = 401
		}
		run := newTokenRun(t)
		rec := run.post(string(body))
		// U+FFFD may stand for invalid Unicode, which the handler refuses as
		// malformed, or be in the text itself.
		malformed := rec.Code == 400 && strings.Contains(id+secret, "\uFFFD")
		if rec.Code != want && !malformed {
			t.Fatalf("status %d for %q, want %d", rec.Code, body, want)
		}
		if (rec.Code == 200) != (len(run.errs) == 0) || (rec.Code == 200) != strings.Contains(rec.Body.String(), "access_token") {
			t.Fatalf("status %d, body %q, %d reports", rec.Code, rec.Body, len(run.errs))
		}
	})
}

// thIndependentRead reads the two fields with encoding/json, which puts
// U+FFFD in place of invalid Unicode.
func thIndependentRead(body []byte) (id, secret string, ok bool) {
	if !json.Valid(body) {
		return "", "", false
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	if open, _ := dec.Token(); open != json.Delim('{') {
		return "", "", false
	}
	fields := map[string][]json.RawMessage{}
	for dec.More() {
		key, err := dec.Token()
		var value json.RawMessage
		if err != nil || dec.Decode(&value) != nil {
			return "", "", false
		}
		fields[key.(string)] = append(fields[key.(string)], value)
	}
	read := func(name string) string {
		var s *string
		if len(fields[name]) != 1 || json.Unmarshal(fields[name][0], &s) != nil || s == nil {
			return ""
		}
		return *s
	}
	id, secret = read("client_id"), read("client_secret")
	return id, secret, id != "" && secret != ""
}
