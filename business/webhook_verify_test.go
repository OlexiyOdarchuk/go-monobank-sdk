package business

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"math"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"
)

// The identifiers and the timestamp are the ones of the specification's
// request example. The signatures were computed outside Go, with Python's
// hmac module and the algorithm of the specification.
const (
	whEventID    = "8e2dfb3c-b479-4623-a239-b0cc1b850d41"
	whDeliveryID = "c886ec90-a348-42ad-8340-f8fa25807ec9"
	whType       = "payment.incoming"
	whTime       = "1789043800"
	whUnix       = 1789043800
	whBody       = `{"version":1,"payment":{"id":"payment_123"}}`

	whSecretNew = "secret-new"
	whSecretOld = "secret-old"
	whSigNew    = "e7970b8ad75ba80abd14d33e1a891033b86891399e5c887ecf6b846678d69bae"
	whSigOld    = "464c8d4ac5e62374ea5b74c5c3f71a25733bd0738044ec1be390084c88efba83"
	// whSigZero signs the same request with the timestamp sent as "01789043800".
	whSigZero = "d9fecb08f55d14ff2a2ed2c6a830ef50ed0e17303de88710a69452712e3a83b3"
	// whSigEmpty is made with an empty secret.
	whSigEmpty = "969a4473af5eacbc36bcd63dd339c542d7148268a4debfbf91d60a6a48696b23"
	// whSigRaw signs whRawBody, which is neither JSON nor UTF-8.
	whSigRaw  = "4705567d95b4b0d861f95390afe4434474971ce04901760b9739feb6a69e5296"
	whRawBody = "\xff\x00{ }\r\n"
)

func whHeader() http.Header {
	return http.Header{
		"Authorization":            {"Bearer token-1"},
		"Content-Type":             {"application/json"},
		"X-Bank-Event-Id":          {whEventID},
		"X-Bank-Delivery-Id":       {whDeliveryID},
		"X-Bank-Event-Type":        {whType},
		"X-Bank-Timestamp":         {whTime},
		"X-Bank-Signature":         {whSigNew},
		"X-Bank-Signature-Version": {"1"},
	}
}

// whVerify runs the checks in the order a receiver has to run them. The time
// comes after the signature: a stale delivery is worth repeating only when it
// is genuine. Content-Type is not among the checks.
func whVerify(h http.Header, now time.Time, body string, tokens, secrets []string) error {
	bearer, err := webhookBearer(h)
	if err != nil {
		return err
	}
	if err := checkWebhookToken(bearer, tokens); err != nil {
		return err
	}
	parsed, err := parseWebhookHeaders(h)
	if err != nil {
		return err
	}
	if err := checkWebhookSignature(secrets, parsed, []byte(body)); err != nil {
		return err
	}
	return checkWebhookTime(parsed.sentAt, now)
}

// wantRejection checks the kind and the status of a refusal; a nil kind
// means that err has to be nil.
func wantRejection(t *testing.T, err, kind error, status int) {
	t.Helper()
	if kind == nil {
		if err != nil {
			t.Fatalf("refused: %v", err)
		}
		return
	}
	if !errors.Is(err, kind) {
		t.Fatalf("error = %v, want %v", err, kind)
	}
	var rejection *webhookRejection
	if !errors.As(err, &rejection) {
		t.Fatalf("error is a %T, want *webhookRejection", err)
	}
	if rejection.status != status {
		t.Fatalf("status = %d, want %d", rejection.status, status)
	}
}

// The example of the specification. Its identifiers are not UUIDs, so it
// can only go through the MAC function, not through the header checks.
func TestWebhookMAC_specVector(t *testing.T) {
	got := webhookMAC("some-hmac-secret", webhookHeaders{
		timestamp:  "1753700000",
		eventID:    "some-event-id",
		deliveryID: "some-delivery-id",
		eventType:  "payment.incoming",
	}, []byte(`{"version":1,"payment":{"id":"payment_123"}}`))
	if want := "10e827e4181ec0dfcc0116d66e7bd00551c8547196b65b78b697f0b15de1aa64"; got != want {
		t.Fatalf("MAC = %s, want %s", got, want)
	}
}

func TestWebhookVerify_accepts(t *testing.T) {
	now := time.Unix(whUnix, 0)
	if err := whVerify(whHeader(), now, whBody, []string{"token-1"}, []string{whSecretNew}); err != nil {
		t.Fatal(err)
	}
	parsed, err := parseWebhookHeaders(whHeader())
	if err != nil {
		t.Fatal(err)
	}
	want := webhookHeaders{
		timestamp: whTime, eventID: whEventID, deliveryID: whDeliveryID,
		eventType: whType, signature: whSigNew, sentAt: now,
	}
	if parsed != want {
		t.Fatalf("headers = %+v, want %+v", parsed, want)
	}
}

func TestWebhookVerify_missingRepeatedAltered(t *testing.T) {
	const other = "11111111-2222-3333-4444-555555555555"
	tests := []struct {
		name    string
		kind    error  // when the header is missing or repeated
		altered string // well formed, but not what was sent
		altKind error
		altCode int
	}{
		{"Authorization", ErrWebhookToken, "Bearer token-2", ErrWebhookToken, 401},
		{"X-Bank-Signature-Version", ErrWebhookHeader, "2", ErrWebhookVersion, 503},
		{"X-Bank-Event-Id", ErrWebhookHeader, other, ErrWebhookBadSignature, 401},
		{"X-Bank-Delivery-Id", ErrWebhookHeader, other, ErrWebhookBadSignature, 401},
		{"X-Bank-Event-Type", ErrWebhookHeader, "payment.outgoing", ErrWebhookBadSignature, 401},
		{"X-Bank-Timestamp", ErrWebhookHeader, "1789043801", ErrWebhookBadSignature, 401},
		{"X-Bank-Signature", ErrWebhookHeader, strings.Repeat("0", 64), ErrWebhookBadSignature, 401},
	}
	for _, tt := range tests {
		verify := func(t *testing.T, change func(http.Header), kind error, status int) {
			t.Helper()
			h := whHeader()
			change(h)
			err := whVerify(h, time.Unix(whUnix, 0), whBody, []string{"token-1"}, []string{whSecretNew})
			wantRejection(t, err, kind, status)
			if !errors.Is(err, ErrWebhookBadSignature) && !strings.Contains(err.Error(), tt.name) {
				t.Errorf("error %q does not name %s", err, tt.name)
			}
		}
		t.Run(tt.name+"/missing", func(t *testing.T) {
			verify(t, func(h http.Header) { h.Del(tt.name) }, tt.kind, 401)
		})
		t.Run(tt.name+"/empty", func(t *testing.T) {
			verify(t, func(h http.Header) { h.Set(tt.name, "") }, tt.kind, 401)
		})
		t.Run(tt.name+"/repeated", func(t *testing.T) {
			verify(t, func(h http.Header) { h.Add(tt.name, h.Get(tt.name)) }, tt.kind, 401)
		})
		// Some proxies join repeated headers into one.
		t.Run(tt.name+"/joined", func(t *testing.T) {
			verify(t, func(h http.Header) { h.Set(tt.name, h.Get(tt.name)+", "+h.Get(tt.name)) }, tt.kind, 401)
		})
		t.Run(tt.name+"/altered", func(t *testing.T) {
			verify(t, func(h http.Header) { h.Set(tt.name, tt.altered) }, tt.altKind, tt.altCode)
		})
	}
}

func TestParseWebhookHeaders_formats(t *testing.T) {
	sig := strings.Repeat("0a", 32)
	tests := []struct {
		name, value string
		ok          bool
	}{
		{"X-Bank-Signature-Version", "1 ", false},
		{"X-Bank-Signature-Version", "1;2", false},
		{"X-Bank-Signature-Version", "друга", false},

		{"X-Bank-Event-Id", strings.ToUpper(whEventID), true},
		{"X-Bank-Event-Id", strings.ReplaceAll(whEventID, "-", ""), false},
		{"X-Bank-Event-Id", "{" + whEventID + "}", false},
		{"X-Bank-Event-Id", whEventID + "0", false},
		{"X-Bank-Event-Id", whEventID[:35], false},
		{"X-Bank-Event-Id", "g" + whEventID[1:], false},
		{"X-Bank-Event-Id", "-" + whEventID[1:], false},
		{"X-Bank-Event-Id", strings.Replace(whEventID, "-", "0", 1), false},
		{"X-Bank-Event-Id", strings.Replace(whEventID, "-", ".", 1), false},
		{"X-Bank-Delivery-Id", strings.ToUpper(whDeliveryID), true},
		{"X-Bank-Delivery-Id", "some-delivery-id", false},

		{"X-Bank-Event-Type", "payment.outgoing", true},
		{"X-Bank-Event-Type", "payment.refunded", true}, // not in the specification
		{"X-Bank-Event-Type", "payment.A-z_09", true},
		{"X-Bank-Event-Type", "payment.x", true},
		{"X-Bank-Event-Type", "payment.", false},
		{"X-Bank-Event-Type", "payment", false},
		{"X-Bank-Event-Type", "Payment.incoming", false},
		{"X-Bank-Event-Type", "statement.incoming", false},
		{"X-Bank-Event-Type", "payment.incoming.", false},
		{"X-Bank-Event-Type", "payment.incoming.x", false},
		{"X-Bank-Event-Type", "payment..incoming", false},
		{"X-Bank-Event-Type", "payment.in coming", false},
		{"X-Bank-Event-Type", "payment.їжа", false},

		{"X-Bank-Timestamp", "0" + whTime, true},
		{"X-Bank-Timestamp", "+" + whTime, false},
		{"X-Bank-Timestamp", "-" + whTime, false},
		{"X-Bank-Timestamp", whTime + ".0", false},
		{"X-Bank-Timestamp", "1_789_043_800", false},
		{"X-Bank-Timestamp", "0x6aa2", false},
		{"X-Bank-Timestamp", "١٧٨٩", false}, // digits, but not ASCII
		{"X-Bank-Timestamp", "9223372036854775807", true},
		{"X-Bank-Timestamp", "9223372036854775808", false},

		{"X-Bank-Signature", sig, true},
		{"X-Bank-Signature", strings.ToUpper(sig), false},
		{"X-Bank-Signature", sig[:62], false},
		{"X-Bank-Signature", sig + "00", false},
		{"X-Bank-Signature", "g" + sig[1:], false},
		{"X-Bank-Signature", "sha256=" + sig, false},
	}
	for _, tt := range tests {
		t.Run(tt.name+"/"+tt.value, func(t *testing.T) {
			h := whHeader()
			h.Set(tt.name, tt.value)
			got, err := parseWebhookHeaders(h)
			if tt.ok {
				wantRejection(t, err, nil, 0)
				if tt.name == "X-Bank-Event-Type" && got.eventType != tt.value {
					t.Errorf("event type = %q, want it unchanged", got.eventType)
				}
				return
			}
			wantRejection(t, err, ErrWebhookHeader, 401)
			if !strings.Contains(err.Error(), tt.name) {
				t.Errorf("error %q does not name %s", err, tt.name)
			}
		})
	}
}

// A version this SDK does not know is not final: the bank repeats a delivery
// answered with 503, and an upgraded application can then accept it.
func TestParseWebhookHeaders_unknownVersion(t *testing.T) {
	for _, version := range []string{"2", "0", "01", "10", "1.1", "v2", "2026-12"} {
		t.Run(version, func(t *testing.T) {
			h := whHeader()
			h.Set("X-Bank-Signature-Version", version)
			// The other headers of a new version may look different.
			h.Set("X-Bank-Signature", "another-format")
			h.Del("X-Bank-Delivery-Id")
			_, err := parseWebhookHeaders(h)
			wantRejection(t, err, ErrWebhookVersion, 503)
			if errors.Is(err, ErrWebhookHeader) {
				t.Error("an unknown version also matches ErrWebhookHeader")
			}
		})
	}
}

// Content-Type never refuses a delivery: the signature and the body decide.
func TestWebhookContentTypeProblem(t *testing.T) {
	const wrong = "Content-Type: not application/json"
	tests := []struct {
		name    string
		values  []string
		problem string
	}{
		{"plain", []string{"application/json"}, ""},
		{"charset", []string{"application/json; charset=utf-8"}, ""},
		{"broken parameter", []string{"application/json ; charset"}, ""},
		{"mixed case", []string{"Application/JSON"}, ""},
		{"missing", nil, "Content-Type: missing"},
		{"repeated", []string{"application/json", "application/json"}, "Content-Type: repeated"},
		{"empty", []string{""}, wrong},
		{"text", []string{"text/plain"}, wrong},
		{"longer name", []string{"application/jsonp"}, wrong},
		{"suffix", []string{"application/PRIVATE+json"}, wrong},
		{"in a parameter", []string{"; application/json"}, wrong},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := whHeader()
			h["Content-Type"] = tt.values
			if got := webhookContentTypeProblem(h); got != tt.problem {
				t.Errorf("problem = %q, want %q", got, tt.problem)
			}
			err := whVerify(h, time.Unix(whUnix, 0), whBody, []string{"token-1"}, []string{whSecretNew})
			wantRejection(t, err, nil, 0)
		})
	}
}

func TestWebhookBearer(t *testing.T) {
	tests := []struct {
		value, token string // an empty token means a refusal
	}{
		{"Bearer token-1", "token-1"},
		{"Bearer     token-1", "token-1"},
		{"bearer token-1", "token-1"},
		{"BEARER token-1", "token-1"},
		{"bEaReR  token-1", "token-1"},
		{"Bearer Token-1", "Token-1"},
		{"Bearer", ""},
		{"Bearer ", ""},
		{"Bearer    ", ""},
		{"Bearertoken-1", ""},
		{"Bearer\ttoken-1", ""},
		{" Bearer token-1", ""},
		{"Basic token-1", ""},
		{"token-1", ""},
	}
	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			got, err := webhookBearer(http.Header{"Authorization": {tt.value}})
			if tt.token == "" {
				wantRejection(t, err, ErrWebhookToken, 401)
				return
			}
			wantRejection(t, err, nil, 0)
			if got != tt.token {
				t.Fatalf("token = %q, want %q", got, tt.token)
			}
		})
	}
}

func TestCheckWebhookToken(t *testing.T) {
	two := []string{"token-1", "token-2"}
	tests := []struct {
		name, token string
		known       []string
		ok          bool
	}{
		{"first of two", "token-1", two, true},
		{"second of two", "token-2", two, true},
		{"same token twice", "token-1", []string{"token-1", "token-1"}, true},
		{"unknown", "token-3", two, false},
		{"prefix", "token-", two, false},
		{"longer", "token-11", two, false},
		{"other case", "TOKEN-1", two, false},
		{"no known tokens", "token-1", nil, false},
		{"empty entry and empty token", "", []string{""}, false},
		{"empty entry before the token", "token-1", []string{"", "token-1"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := checkWebhookToken(tt.token, tt.known)
			if tt.ok {
				wantRejection(t, err, nil, 0)
				return
			}
			wantRejection(t, err, ErrWebhookToken, 401)
		})
	}
}

func TestCheckWebhookTime(t *testing.T) {
	sent := time.Unix(whUnix, 0)
	tests := []struct {
		name string
		now  time.Time
		text string // the difference the error reports; empty means accepted
	}{
		{"same second", sent, ""},
		{"300 s later", sent.Add(300 * time.Second), ""},
		{"300 s earlier", sent.Add(-300 * time.Second), ""},
		{"301 s later", sent.Add(301 * time.Second), "301 s behind"},
		{"301 s earlier", sent.Add(-301 * time.Second), "301 s ahead"},
		{"an hour later", sent.Add(time.Hour), "3600 s behind"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := checkWebhookTime(sent, tt.now)
			if tt.text == "" {
				wantRejection(t, err, nil, 0)
				return
			}
			wantRejection(t, err, ErrWebhookStale, 503)
			if !strings.Contains(err.Error(), tt.text) {
				t.Errorf("error %q does not contain %q", err, tt.text)
			}
		})
	}
	t.Run("genuine", func(t *testing.T) {
		err := whVerify(whHeader(), sent.Add(301*time.Second), whBody, []string{"token-1"}, []string{whSecretNew})
		wantRejection(t, err, ErrWebhookStale, 503)
	})
	t.Run("bad signature", func(t *testing.T) {
		err := whVerify(whHeader(), sent.Add(301*time.Second), whBody, []string{"token-1"}, []string{whSecretOld})
		wantRejection(t, err, ErrWebhookBadSignature, 401)
	})
	t.Run("extreme timestamps", func(t *testing.T) {
		for _, unix := range []int64{0, math.MaxInt64} {
			wantRejection(t, checkWebhookTime(time.Unix(unix, 0), sent), ErrWebhookStale, 503)
		}
	})
}

func TestCheckWebhookSignature(t *testing.T) {
	valid := webhookHeaders{
		timestamp: whTime, eventID: whEventID, deliveryID: whDeliveryID,
		eventType: whType, signature: whSigNew,
	}
	with := func(change func(*webhookHeaders)) webhookHeaders {
		h := valid
		change(&h)
		return h
	}
	tests := []struct {
		name    string
		secrets []string
		headers webhookHeaders
		body    string
		ok      bool
	}{
		{"one secret", []string{whSecretNew}, valid, whBody, true},
		{"first of two secrets", []string{whSecretNew, whSecretOld}, valid, whBody, true},
		{"second of two secrets", []string{whSecretOld, whSecretNew}, valid, whBody, true},
		{"old secret still configured", []string{whSecretNew, whSecretOld},
			with(func(h *webhookHeaders) { h.signature = whSigOld }), whBody, true},
		{"other secret", []string{whSecretOld}, valid, whBody, false},
		{"no secrets", nil, valid, whBody, false},
		{"empty secret", []string{""},
			with(func(h *webhookHeaders) { h.signature = whSigEmpty }), whBody, false},

		// The timestamp is signed as it was sent, not as a number.
		{"timestamp with a leading zero", []string{whSecretNew},
			with(func(h *webhookHeaders) { h.timestamp, h.signature = "0"+whTime, whSigZero }), whBody, true},
		{"timestamp rewritten without the zero", []string{whSecretNew},
			with(func(h *webhookHeaders) { h.signature = whSigZero }), whBody, false},

		{"body that is not text", []string{whSecretNew},
			with(func(h *webhookHeaders) { h.signature = whSigRaw }), whRawBody, true},
		{"one byte changed", []string{whSecretNew}, valid, strings.Replace(whBody, "123", "124", 1), false},
		{"one byte added", []string{whSecretNew}, valid, whBody + "\n", false},
		{"one byte removed", []string{whSecretNew}, valid, whBody[:len(whBody)-1], false},
		{"no body", []string{whSecretNew}, valid, "", false},

		{"identifiers swapped", []string{whSecretNew},
			with(func(h *webhookHeaders) { h.eventID, h.deliveryID = h.deliveryID, h.eventID }), whBody, false},
		{"no signature", []string{whSecretNew},
			with(func(h *webhookHeaders) { h.signature = "" }), whBody, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := checkWebhookSignature(tt.secrets, tt.headers, []byte(tt.body))
			if tt.ok {
				wantRejection(t, err, nil, 0)
				return
			}
			wantRejection(t, err, ErrWebhookBadSignature, 401)
		})
	}
}

// A refusal ends up in the application's log, so its text has nothing from
// the request, the known tokens or the secrets.
func TestWebhookVerify_errorsHoldNoValues(t *testing.T) {
	const marker = "PRIVATE"
	for name := range whHeader() {
		if name == "Content-Type" {
			continue // never refused
		}
		for _, value := range []string{marker, "Bearer " + marker, "payment." + marker + ".x"} {
			h := whHeader()
			h.Set(name, value)
			err := whVerify(h, time.Unix(whUnix, 0), whBody, []string{"token-1"}, []string{whSecretNew})
			if err == nil {
				t.Fatalf("%s: %q was accepted", name, value)
			}
			if strings.Contains(err.Error(), marker) {
				t.Errorf("%s: error %q quotes the value", name, err)
			}
		}
	}

	h := whHeader()
	h.Set("X-Bank-Timestamp", strings.Repeat("7351986420", 3)) // too large for int64
	_, err := parseWebhookHeaders(h)
	wantRejection(t, err, ErrWebhookHeader, 401)
	if strings.ContainsAny(err.Error(), "0123456789") {
		t.Errorf("error %q quotes the timestamp", err)
	}

	h = whHeader()
	err = whVerify(h, time.Unix(whUnix, 0), marker, []string{"token-1"}, []string{marker})
	wantRejection(t, err, ErrWebhookBadSignature, 401)
	if s := err.Error(); strings.Contains(s, marker) || strings.Contains(s, whSigNew) {
		t.Errorf("error %q quotes the body, the secret or the signature", s)
	}

	err = checkWebhookTime(time.Unix(whUnix, 0), time.Unix(whUnix+1000, 0))
	wantRejection(t, err, ErrWebhookStale, 503)
	if strings.Contains(err.Error(), whTime) {
		t.Errorf("error %q quotes the timestamp", err)
	}
}

// Constant time cannot be seen in a result, and a timing test would be
// flaky, so this one reads the source of checkWebhookToken and
// checkWebhookSignature. It enforces that:
//   - the loop over the candidates calls the constant-time function, and never
//     inside an if, a switch, && or ||, so no candidate goes without it;
//   - the token loop also calls sha256.Sum256, to compare equal lengths;
//   - the loop is a range over the candidates, not a for with a condition,
//     and has no return, break, continue or goto;
//   - == and != are used only on match after the loop, and != also against "".
//
// It does not look into the functions these two call.
func TestWebhookVerify_constantTimeSource(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "webhook_verify.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"checkWebhookToken":     {"subtle.ConstantTimeCompare", "sha256.Sum256"},
		"checkWebhookSignature": {"hmac.Equal"},
	}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || want[fn.Name.Name] == nil {
			continue
		}
		checkConstantTime(t, fn, want[fn.Name.Name])
		delete(want, fn.Name.Name)
	}
	for name := range want {
		t.Errorf("function %s not found", name)
	}
}

// checkConstantTime applies the rules above to fn. The first of the calls
// is the comparison.
func checkConstantTime(t *testing.T, fn *ast.FuncDecl, calls []string) {
	t.Helper()
	name := fn.Name.Name
	called := map[string]bool{}
	var path []ast.Node // from the body of fn down to the current node
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if n == nil {
			path = path[:len(path)-1]
			return true
		}
		inLoop, conditional := false, false
		for _, parent := range path {
			switch parent := parent.(type) {
			case *ast.RangeStmt, *ast.ForStmt:
				inLoop = true
			case *ast.IfStmt, *ast.SwitchStmt:
				conditional = true
			case *ast.BinaryExpr:
				conditional = conditional || parent.Op == token.LAND || parent.Op == token.LOR
			}
		}
		path = append(path, n)
		switch n := n.(type) {
		case *ast.ForStmt:
			// Its condition could end the loop at a match.
			t.Errorf("%s: a for loop with a condition, want range", name)
		case *ast.ReturnStmt, *ast.BranchStmt:
			if inLoop {
				t.Errorf("%s: %T inside the loop", name, n)
			}
		case *ast.BinaryExpr:
			if n.Op != token.EQL && n.Op != token.NEQ {
				break
			}
			left, right := types.ExprString(n.X), types.ExprString(n.Y)
			final := !inLoop && left == "match"
			if !final && (n.Op != token.NEQ || right != `""`) {
				t.Errorf("%s: comparison %s", name, types.ExprString(n))
			}
		case *ast.CallExpr:
			call := types.ExprString(n.Fun)
			if inLoop {
				called[call] = true
			}
			if call == calls[0] && conditional {
				t.Errorf("%s: %s is conditional", name, call)
			}
		}
		return true
	})
	for _, call := range calls {
		if !called[call] {
			t.Errorf("%s: the loop does not call %s", name, call)
		}
	}
}

var (
	whUUIDShape = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)
	whTypeShape = regexp.MustCompile(`^payment\.[A-Za-z0-9_-]+$`)
	whTimeShape = regexp.MustCompile(`^[0-9]+$`)
	whSigShape  = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

func FuzzWebhookHeaders(f *testing.F) {
	f.Add("Bearer token-1", "application/json", "1", whEventID, whDeliveryID, whType, whTime, whSigNew, false)
	f.Add("bearer   t", "application/json; charset=utf-8", "1", whEventID, whDeliveryID,
		"payment.outgoing", "0"+whTime, whSigOld, true)
	f.Add("Bearer", "", "2", "some-event-id", "some-delivery-id", "payment.a.b", "9223372036854775808", "", false)
	f.Fuzz(func(t *testing.T, auth, contentType, version, eventID, deliveryID, eventType, ts, sig string, twice bool) {
		h := http.Header{}
		for name, value := range map[string]string{
			"Authorization": auth, "Content-Type": contentType, "X-Bank-Signature-Version": version,
			"X-Bank-Event-Id": eventID, "X-Bank-Delivery-Id": deliveryID, "X-Bank-Event-Type": eventType,
			"X-Bank-Timestamp": ts, "X-Bank-Signature": sig,
		} {
			h.Set(name, value)
			if twice {
				h.Add(name, value)
			}
		}

		bearer, err := webhookBearer(h)
		if err == nil {
			if twice || bearer == "" || bearer[0] == ' ' || !strings.HasSuffix(auth, " "+bearer) {
				t.Fatalf("accepted Authorization %q (twice: %v) as %q", auth, twice, bearer)
			}
			if err := checkWebhookToken(bearer, []string{"another", bearer}); err != nil {
				t.Fatalf("known token refused: %v", err)
			}
		}
		if webhookContentTypeProblem(h) == "" &&
			(twice || !strings.HasPrefix(strings.ToLower(strings.TrimSpace(contentType)), "application/json")) {
			t.Fatalf("accepted Content-Type %q (twice: %v)", contentType, twice)
		}

		got, err := parseWebhookHeaders(h)
		wellFormed := !twice && version == "1" && whUUIDShape.MatchString(eventID) &&
			whUUIDShape.MatchString(deliveryID) && whTypeShape.MatchString(eventType) &&
			whTimeShape.MatchString(ts) && whSigShape.MatchString(sig)
		if err != nil {
			// A number of 18 digits always fits, so nothing else explains a refusal.
			if wellFormed && len(ts) <= 18 {
				t.Fatalf("well-formed headers refused: %v", err)
			}
			return
		}
		if !wellFormed {
			t.Fatalf("malformed headers accepted: %q", h)
		}
		if got.eventID != eventID || got.deliveryID != deliveryID || got.eventType != eventType ||
			got.timestamp != ts || got.signature != sig {
			t.Fatalf("values changed: %+v from %q", got, h)
		}
		_ = checkWebhookTime(got.sentAt, time.Unix(whUnix, 0))
	})
}
