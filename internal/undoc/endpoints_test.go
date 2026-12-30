package undoc_test

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
)

func TestEndpointOf(t *testing.T) {
	const id = "kKGVoZuHWzqVoZuH"
	for _, tt := range []struct {
		client       undoc.Client
		method, path string
		want         string
	}{
		{undoc.ClientPersonal, "GET", "/personal/client-info", "GET /personal/client-info"},
		{undoc.ClientCorporate, "GET", "/personal/client-info", "GET /personal/client-info"},
		{undoc.ClientPersonal, "GET", "/personal/statement/" + id + "/1/2", "GET /personal/statement/{account}/{from}/{to}"},
		// The SDK leaves the last segment out for "until now".
		{undoc.ClientPersonal, "GET", "/personal/statement/" + id + "/1", "GET /personal/statement/{account}/{from}/{to}"},
		{undoc.ClientBusiness, "GET", "/ext/v1/statement/" + id + "/1", "GET /ext/v1/statement/{account}/{from}/{to}"},
		{undoc.ClientPersonal, "GET", "/personal/statement/" + id, ""},
		{undoc.ClientOpenBanking, "GET", "/ext/v2/payments/instant", ""},
		{undoc.ClientBusiness, "GET", "/ext/v1/accounts/" + id, "GET /ext/v1/accounts/{IBAN}"},
		{undoc.ClientBusiness, "GET", "/ext/v1/accounts/" + id + "/balances", "GET /ext/v1/accounts/{iban}/balances"},
		// A literal segment comes before a parameter, whatever the order of the rows.
		{undoc.ClientBusiness, "GET", "/ext/v1/salary-contacts/search", "GET /ext/v1/salary-contacts/search"},
		{undoc.ClientBusiness, "GET", "/ext/v1/salary-contacts/" + id, "GET /ext/v1/salary-contacts/{id}"},
		{undoc.ClientBusiness, "DELETE", "/ext/v1/salary-contacts/batch", "DELETE /ext/v1/salary-contacts/batch"},
		// The Open Banking spec has "/ext" in the server's address.
		{undoc.ClientOpenBanking, "GET", "/ext/v2/accounts", "GET /v2/accounts"},
		{undoc.ClientOpenBanking, "GET", "/v2/accounts", ""},
		{undoc.ClientBusiness, "GET", "/ext/v2/accounts", ""},
		{undoc.ClientOpenBanking, "POST", "/ext/v2/payments/instant/" + id + "/authorisations",
			"POST /v2/payments/{paymentProduct}/{paymentId}/authorisations"},
		{undoc.ClientJar, "POST", "/api/handler", "POST /api/handler"},
		{undoc.ClientJar, "GET", "/bank/jar/" + id, "GET /bank/jar/{longJarId}"},
		// An escaped slash stays inside its segment.
		{undoc.ClientJar, "GET", "/bank/jar/a%2Fb", "GET /bank/jar/{longJarId}"},

		{undoc.ClientPersonal, "POST", "/personal/client-info", ""},
		{undoc.ClientPersonal, "get", "/personal/client-info", ""},
		{undoc.ClientPersonal, "GET", "/personal/client-info/", ""},
		{undoc.ClientPersonal, "GET", "/personal/Client-Info", ""},
		{undoc.ClientPersonal, "GET", "personal/client-info", ""},
		{undoc.ClientPersonal, "GET", "/personal/statement//1/2", ""},
		{undoc.ClientPersonal, "GET", "/personal/statement/{account}/{from}/{to}/x", ""},
		{undoc.ClientPersonal, "GET", "/" + id, ""},
		{undoc.ClientPersonal, "GET", "", ""},
		{0, "", "", ""},
	} {
		t.Run(tt.method+" "+tt.path, func(t *testing.T) {
			for _, order := range []string{"as generated", "reversed"} {
				got := undoc.EndpointOf(tt.client, tt.method, tt.path).Where()
				if tt.want == "" {
					assert.Equal(t, undoc.UnlistedEndpoint, got, order)
				} else {
					assert.Equal(t, tt.want, got.String(), order)
				}
				undoc.ReverseEndpoints()
			}
		})
	}
	assert.Equal(t, undoc.UnlistedEndpoint, undoc.Endpoint{}.Where())
}

// What comes back is a row of the table, never a part of the path.
func FuzzEndpointOf(f *testing.F) {
	f.Add(uint8(undoc.ClientBusiness), "GET", "/ext/v1/accounts/UA213223130000026007233566001")
	f.Add(uint8(undoc.ClientOpenBanking), "DELETE", "/ext/v2/payments/a/b")
	f.Add(uint8(undoc.ClientJar), "POST", "/api/handler?x=y")
	table := map[string]bool{undoc.UnlistedEndpoint.String(): true}
	for _, w := range undoc.EndpointList() {
		table[w] = true
	}
	f.Fuzz(func(t *testing.T, client uint8, method, path string) {
		where := undoc.EndpointOf(undoc.Client(client), method, path).Where().String()
		if !table[where] {
			t.Fatalf("%q is not in the table", where)
		}
	})
}

func TestEndpoint_Unexpected(t *testing.T) {
	const known, unknown = true, false
	obj := `{"errorDescription":"x"}`
	contact := undoc.EndpointOf(undoc.ClientBusiness, "GET", "/ext/v1/salary-contacts/1") // 200 400 403 404 406 429
	grants := undoc.EndpointOf(undoc.ClientCorporate, "POST", "/personal/corp/rename")    // 200 400 403 429
	hook := undoc.EndpointOf(undoc.ClientPersonal, "POST", "/personal/webhook")           // 200
	rates := undoc.EndpointOf(undoc.ClientBank, "GET", "/bank/currency")                  // 200 429
	require.Equal(t, "GET /ext/v1/salary-contacts/{id}", contact.Where().String())
	require.Equal(t, "POST /personal/webhook", hook.Where().String())
	require.Equal(t, "GET /bank/currency", rates.Where().String())
	for _, tt := range []struct {
		name   string
		e      undoc.Endpoint
		status int
		known  bool
		body   string
		want   bool
	}{
		{"documented", contact, 400, known, obj, false},
		{"documented, another error body", contact, 400, unknown, obj, true},
		{"undocumented", contact, 409, known, obj, true},
		{"undocumented, another error body", contact, 409, unknown, `[1]`, true},
		// The user's setup, not the API.
		{"401", contact, 401, unknown, obj, false},
		{"403", contact, 403, unknown, obj, false},
		{"429", contact, 429, unknown, obj, false},
		{"404 on a path with an id", contact, 404, unknown, obj, false},
		{"404 on a path without one", grants, 404, known, obj, true},
		{"499", contact, 499, known, obj, true},
		{"500", contact, 500, unknown, obj, false},
		{"503", contact, 503, unknown, obj, false},
		// The rule agreed with monobank-rs for a spec without any 4xx.
		{"no 4xx in the spec, 400", hook, 400, known, obj, false},
		{"no 4xx in the spec, 400, another error body", hook, 400, unknown, obj, true},
		{"no 4xx in the spec, 409", hook, 409, known, obj, true},
		{"no 4xx in the spec, 422", hook, 422, known, obj, true},
		{"only a 5xx beside 200 in the spec, 400", undoc.EndpointWith(200, 500), 400, known, obj, false},
		{"a 4xx in the spec, 400", rates, 400, known, obj, true},
		// Not monobank: a proxy page, a captive portal.
		{"empty body", contact, 409, unknown, "", false},
		{"blank body", contact, 409, unknown, " \r\n", false},
		{"not JSON", contact, 409, unknown, "<html>", false},
		{"cut JSON", contact, 409, unknown, `{"a":`, false},
		{"at the scan limit", contact, 409, known, `"` + strings.Repeat("a", undoc.MaxScan-2) + `"`, true},
		{"over the scan limit", contact, 409, known, `"` + strings.Repeat("a", undoc.MaxScan-1) + `"`, false},
		{"no spec", undoc.EndpointOf(undoc.ClientJar, "POST", "/api/handler"), 409, unknown, obj, false},
		{"not listed", undoc.Endpoint{}, 409, unknown, obj, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.e.Unexpected(tt.status, tt.known, []byte(tt.body)))
		})
	}
}

// notShared are the endpoints of the table that the report server does not
// accept. Their reports give the warn and are never sent.
var notShared = map[string]string{
	"GET /bank/jar/{longJarId}": "a public jar: no spec, and not in the list of monobank-rs",
}

func TestTableMatchesTheSharedList(t *testing.T) {
	shared := undoc.SharedWhere()
	table := undoc.EndpointList()
	for _, w := range table {
		reason, excepted := notShared[w]
		switch listed := slices.Contains(shared, w); {
		case !listed && !excepted:
			t.Errorf("%s is not in where.json: its reports would never be sent; add it in monobank-rs, or to notShared with a reason", w)
		case listed && excepted:
			t.Errorf("%s is in where.json now: drop it from notShared (%s)", w, reason)
		}
	}
	for w := range notShared {
		assert.Contains(t, table, w, "an exception for an endpoint the table does not have")
	}
	for _, w := range shared {
		if !strings.HasPrefix(w, "webhook:") {
			assert.Contains(t, table, w, "no spec has it")
		}
	}
	for _, w := range []undoc.Where{undoc.WebhookStatement, undoc.WebhookAcquiring, undoc.WebhookInstallment, undoc.WebhookBusiness} {
		assert.Contains(t, shared, w.String())
	}
	assert.NotContains(t, shared, undoc.UnlistedEndpoint.String())
}

func TestSharedVocab(t *testing.T) {
	r := registry()
	s := undoc.SeenParts{Client: undoc.ClientPersonal, Status: 200, Body: []byte(clientInfoBody)}
	hit := undoc.NewEnumHit(undoc.PathOf("accounts", "[]", "type"), "newCard")
	build := func(where undoc.Where, hit undoc.EnumHit) *undoc.Report {
		return r.Build(testEnv, undoc.UnknownValue, where, undoc.DecodedAsUnknown, s, &hit, nil)
	}
	v := undoc.SharedVocab()
	require.NoError(t, build(whereClientInfo, hit).Validate(v))
	// A key of a body is matched as the decoder does it.
	for name, want := range map[string]bool{"clientId": true, "CLIENTID": true, "clientid": true, "IvanPetrenko": false} {
		assert.Equal(t, want, v.Names().Has(name), name)
	}
	require.ErrorIs(t, build(undoc.EndpointOf(undoc.ClientJar, "GET", "/bank/jar/x").Where(), hit).Validate(v), undoc.ErrInvalid)
	require.NoError(t, build(whereClientInfo, undoc.NewEnumHit(undoc.PathOf("clientId"), "newCard")).Validate(v))
	for _, name := range []string{"IvanPetrenko", "accountS", "clientid"} {
		other := undoc.NewEnumHit(undoc.PathOf(name), "newCard")
		require.ErrorIs(t, build(whereClientInfo, other).Validate(v), undoc.ErrInvalid, name)
	}
}

// notSharedNames are JSON names of the clients' packages that the report
// server does not accept: a report whose path or shape has one is not sent.
var notSharedNames = map[string]string{
	"error":         "an answer of business.NewTokenHandler, not of the bank",
	"filter":        "personal.SetWebHookWithFilter: not in the list of monobank-rs",
	"payloadBase64": "for the monopay button in a browser, not sent to the bank",
}

var jsonTag = regexp.MustCompile(`json:"([A-Za-z0-9_]+)`)

// A name missing from fields.json keeps reports from being sent, and
// nothing else would show it.
func TestJSONNamesMatchTheSharedList(t *testing.T) {
	shared, seen := undoc.SharedFields(), map[string]bool{}
	for _, dir := range []string{
		"bank", "personal", "corporate", "business", "acquiring", "openbanking", "installment", "jar", "webhook",
	} {
		files, err := filepath.Glob(filepath.Join("..", "..", dir, "*.go"))
		require.NoError(t, err)
		require.NotEmpty(t, files, dir)
		for _, file := range files {
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			src, err := os.ReadFile(file)
			require.NoError(t, err)
			for _, m := range jsonTag.FindAllSubmatch(src, -1) {
				name := string(m[1])
				seen[name] = true
				listed, excepted := slices.Contains(shared, name), notSharedNames[name] != ""
				if listed == excepted {
					t.Errorf("%s: %q: in fields.json: %t, in notSharedNames: %t", file, name, listed, excepted)
				}
			}
		}
	}
	for name := range notSharedNames {
		assert.True(t, seen[name], "%s is no longer used", name)
	}
}
