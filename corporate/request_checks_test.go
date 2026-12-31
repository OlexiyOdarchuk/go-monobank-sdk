package corporate

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
)

// noRequests returns a client that fails the test when it sends anything.
func noRequests(t *testing.T) *Client {
	t.Helper()

	return newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("sent %s %s", r.Method, r.URL.Path)
		_, _ = w.Write([]byte(`{}`))
	})
}

// The spec: X-Request-Id is required, and it is a part of the signed string.
func TestRequestIDIsCheckedBeforeSending(t *testing.T) {
	ctx, from := context.Background(), time.Unix(1_700_000_000, 0)
	calls := map[string]func(c *Client, id string) error{
		"ClientInfo":      func(c *Client, id string) error { _, err := c.ClientInfo(ctx, id); return err },
		"MonoID":          func(c *Client, id string) error { _, err := c.MonoID(ctx, id); return err },
		"CheckAuth":       func(c *Client, id string) error { return c.CheckAuth(ctx, id) },
		"CheckAuthStatus": func(c *Client, id string) error { _, err := c.CheckAuthStatus(ctx, id); return err },
		"Transactions": func(c *Client, id string) error {
			_, err := c.Transactions(ctx, id, "acc", from, from.Add(time.Hour))
			return err
		},
		"TransactionsRange": func(c *Client, id string) error {
			_, err := c.TransactionsRange(ctx, id, "acc", from, from.Add(time.Hour))
			return err
		},
		"TransactionsRangeIter": func(c *Client, id string) error {
			for _, err := range c.TransactionsRangeIter(ctx, id, "acc", from, from.Add(time.Hour)) {
				return err
			}
			return nil
		},
		"RevokeGrant":     func(c *Client, id string) error { _, err := c.RevokeGrant(ctx, id); return err },
		"SignatureStatus": func(c *Client, id string) error { _, err := c.SignatureStatus(ctx, id); return err },
		"SignatureCancel": func(c *Client, id string) error { return c.SignatureCancel(ctx, id) },
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			for _, id := range []string{"", " ", "\t\n", "rq-secret ", " rq-secret", "rq-secret\n", "rq-\x00secret", "rq-\x7fsecret"} {
				err := call(noRequests(t), id)
				require.ErrorIs(t, err, ErrEmptyID, "%q", id)
				assert.Contains(t, err.Error(), "requestID")
				assert.NotContains(t, err.Error(), "secret")
			}
		})
	}
}

// goodDocument has the fields the spec requires of KepSignDocument, with the
// values of its example.
func goodDocument() Document {
	return Document{
		Name:     "Договір на поставку товарів",
		Hash:     "DE50349D679C55142B182DF0145D0B6EF6EF9879FB79B23D5D598CEB2E50643A",
		HashType: HashDstu256,
		Type:     DocTypePDF,
	}
}

func TestSignatureCreateRefuses(t *testing.T) {
	with := func(change func(r *SignatureCreateRequest)) *SignatureCreateRequest {
		r := &SignatureCreateRequest{Documents: []Document{goodDocument(), goodDocument()}}
		change(r)

		return r
	}
	for name, tc := range map[string]struct {
		req  *SignatureCreateRequest
		text string
	}{
		"no documents":    {with(func(r *SignatureCreateRequest) { r.Documents = nil }), "1 to 10"},
		"empty documents": {with(func(r *SignatureCreateRequest) { r.Documents = []Document{} }), "1 to 10"},
		"11 documents":    {with(func(r *SignatureCreateRequest) { r.Documents = make([]Document, 11) }), "1 to 10"},
		"no name":         {with(func(r *SignatureCreateRequest) { r.Documents[1].Name = "" }), "documents[1].name"},
		"blank name":      {with(func(r *SignatureCreateRequest) { r.Documents[0].Name = " \t" }), "documents[0].name"},
		"no hash":         {with(func(r *SignatureCreateRequest) { r.Documents[0].Hash = "" }), "documents[0].hash"},
		"63 digits":       {with(func(r *SignatureCreateRequest) { r.Documents[0].Hash = strings.Repeat("a", 63) }), "documents[0].hash"},
		"65 digits":       {with(func(r *SignatureCreateRequest) { r.Documents[0].Hash = strings.Repeat("a", 65) }), "documents[0].hash"},
		"not hex":         {with(func(r *SignatureCreateRequest) { r.Documents[0].Hash = strings.Repeat("a", 63) + "g" }), "documents[0].hash"},
		"no type":         {with(func(r *SignatureCreateRequest) { r.Documents[0].Type = "" }), "documents[0].type"},
		"blank type":      {with(func(r *SignatureCreateRequest) { r.Documents[0].Type = " " }), "documents[0].type"},
		"blank hash type": {with(func(r *SignatureCreateRequest) { r.Documents[0].HashType = " " }), "documents[0].hashType"},
		"63 digits of Gost": {with(func(r *SignatureCreateRequest) {
			r.Documents[0].HashType, r.Documents[0].Hash = HashGost, strings.Repeat("a", 63)
		}), "documents[0].hash"},
		"no hash of another type": {with(func(r *SignatureCreateRequest) {
			r.Documents[0].HashType, r.Documents[0].Hash = "Sha512", ""
		}), "documents[0].hash"},
		"another type, not hex": {with(func(r *SignatureCreateRequest) {
			r.Documents[0].HashType, r.Documents[0].Hash = "Sha512", "0g"
		}), "documents[0].hash"},
		"no hash type":       {with(func(r *SignatureCreateRequest) { r.Documents[1].HashType = "" }), "documents[1].hashType"},
		"callback over http": {with(func(r *SignatureCreateRequest) { r.CallbackURL = "http://x.ua/secret" }), "callbackUrl"},
		"callback no scheme": {with(func(r *SignatureCreateRequest) { r.CallbackURL = "x.ua/secret" }), "callbackUrl"},
		"callback blank":     {with(func(r *SignatureCreateRequest) { r.CallbackURL = " " }), "callbackUrl"},
		"callback user":      {with(func(r *SignatureCreateRequest) { r.CallbackURL = "https://u:p@x.ua/secret" }), "callbackUrl"},
		"callback fragment":  {with(func(r *SignatureCreateRequest) { r.CallbackURL = "https://x.ua/secret#f" }), "callbackUrl"},
		"callback port":      {with(func(r *SignatureCreateRequest) { r.CallbackURL = "https://x.ua:99999/secret" }), "callbackUrl"},
		"callback space":     {with(func(r *SignatureCreateRequest) { r.CallbackURL = "https://x.ua/secret " }), "callbackUrl"},
		"callback not ASCII": {with(func(r *SignatureCreateRequest) { r.CallbackURL = "https://x.ua/secret/ї" }), "callbackUrl"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := noRequests(t).SignatureCreate(context.Background(), tc.req)
			require.ErrorIs(t, err, ErrInvalidSignatureRequest)
			assert.Contains(t, err.Error(), tc.text)
			assert.NotContains(t, err.Error(), "secret")
			assert.NotContains(t, err.Error(), "Договір")
		})
	}
}

func TestSignatureCreateSends(t *testing.T) {
	document := func(change func(d *Document)) Document {
		d := goodDocument()
		change(&d)

		return d
	}
	ten := make([]Document, 10)
	for i := range ten {
		ten[i] = goodDocument()
	}
	for name, req := range map[string]SignatureCreateRequest{
		"the spec's example": {
			Documents:   []Document{goodDocument()},
			CallbackURL: "https://example.com/some_random_data_for_security",
			RedirectURL: "https://example.com/signed",
		},
		"10 documents":               {Documents: ten},
		"lower-case hash":            {Documents: []Document{document(func(d *Document) { d.Hash = strings.ToLower(d.Hash) })}},
		"Gost, set in so many words": {Documents: []Document{document(func(d *Document) { d.HashType = HashGost })}},
		"another hash type": {Documents: []Document{document(func(d *Document) {
			d.HashType, d.Hash = "Sha512", strings.Repeat("a", 128)
		})}},
		"a type added later":   {Documents: []Document{document(func(d *Document) { d.Type = "rtf" })}},
		"callback on loopback": {Documents: []Document{goodDocument()}, CallbackURL: "http://127.0.0.1:8080/cb"},
	} {
		t.Run(name, func(t *testing.T) {
			var got SignatureCreateRequest
			c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&got))
				_, _ = w.Write([]byte(`{"requestId":"sig-1","deeplink":"https://mbnk.app/sign/x"}`))
			})
			_, err := c.SignatureCreate(context.Background(), &req)
			require.NoError(t, err)
			assert.Equal(t, req, got)
		})
	}
}

// The spec does not require https, so the opt-out covers this address too.
func TestSignatureCreate_allowInsecureCallback(t *testing.T) {
	send := func(allow bool, callback string) error {
		c := answering(t, `{"requestId":"sig-1","deeplink":"https://mbnk.app/sign/x"}`)
		c.AllowInsecureCallback(allow)
		_, err := c.SignatureCreate(context.Background(),
			&SignatureCreateRequest{Documents: []Document{goodDocument()}, CallbackURL: callback})

		return err
	}
	require.NoError(t, send(true, "http://debug.internal/cb"))
	require.ErrorIs(t, send(false, "http://debug.internal/cb"), ErrInvalidSignatureRequest)
	for _, bad := range []string{"ftp://debug.internal/cb", "http://u:p@debug.internal/cb", "http://debug.internal/cb#f", "debug.internal/cb"} {
		require.ErrorIs(t, send(true, bad), ErrInvalidSignatureRequest, bad)
	}
}

// muteMaker has the method that tells the key, and fails in it.
type muteMaker struct{ stubMaker }

func (muteMaker) PublicKeyPEM() ([]byte, error) { return nil, errors.New("no key at hand") }

func TestRegistrationKey_makerFailsToTell(t *testing.T) {
	for path, call := range registrationCalls() {
		var bodies []string
		h := func(w http.ResponseWriter, r *http.Request) {
			var in struct{ Pubkey []byte }
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&in))
			bodies = append(bodies, string(in.Pubkey))
			_, _ = w.Write([]byte(`{"status":"New"}`))
		}
		c := newSignedClient(t, muteMaker{}, h)
		require.NoError(t, call(c, []byte("PEM")), path)
		assert.Equal(t, []string{"PEM"}, bodies, path)
		require.ErrorContains(t, call(c, nil), "no key at hand", path)
		assert.Len(t, bodies, 1, path)
	}
}

// The spec: the name is required, maxLength 200.
func TestRenameChecksTheName(t *testing.T) {
	for _, name := range []string{"", " \t", strings.Repeat("Ї", 201)} {
		_, err := noRequests(t).Rename(context.Background(), name)
		require.ErrorIs(t, err, ErrInvalidCompanyName)
		assert.NotContains(t, err.Error(), "Ї")
	}
	for _, name := range []string{"Я", strings.Repeat("Ї", 200)} {
		c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"renameRequest":{"status":"waitSign","name":"` + name + `"}}`))
		})
		_, err := c.Rename(context.Background(), name)
		require.NoError(t, err)
	}
}

// The spec: one letter is one permission.
func TestPermissionsAreLetters(t *testing.T) {
	for _, p := range []auth.Permission{" s", "s ", "s p", "Є", "1", "s,p", "-", "\n", "s\x00", "ſ"} {
		_, err := noRequests(t).Auth(context.Background(), "", p)
		require.ErrorIs(t, err, ErrInvalidPermissions, "%q", p)
	}
	for _, p := range []auth.Permission{"s", "A", "z", "Z", "a", "psf"} {
		c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"tokenRequestId":"rq-1","acceptUrl":"https://mbnk.app/auth/x"}`))
		})
		_, err := c.Auth(context.Background(), "", p)
		require.NoError(t, err, "%q", p)
	}
}

// The spec: "sendId — частина посилання на банку ... тобто jar/XXXXXXXXXX".
func TestSendIDsAreJars(t *testing.T) {
	for _, id := range []string{"", " ", "9FbwRMoYJt", "jar/", "jar/ ", "jar/a b", "jar/a/b", "/jar/a", "JAR/a", " jar/a", "jar/a\n",
		"https://send.monobank.ua/jar/9FbwRMoYJt"} {
		_, err := noRequests(t).AuthWithOptions(context.Background(), "", AuthOptions{SendIDs: []string{"jar/ok", id}}, auth.PermJar)
		require.ErrorIs(t, err, ErrInvalidSendID, "%q", id)
		assert.NotContains(t, err.Error(), "9FbwRMoYJt")
	}
}

func TestAuthCallbackIsCheckedLikeAWebhook(t *testing.T) {
	for _, callback := range []string{
		" ", "https://user@x.ua/secret", "https://user:pw@x.ua/secret", "https://x.ua/secret#f", "https://x.ua/secret#",
		"https://x.ua:99999/secret", "https://x.ua:0/secret", "https://x.ua/secret ", " https://x.ua/secret", "https://x.ua/se cret",
		"https://x.ua/secret/ї", "https://їжак.ua/secret",
	} {
		for _, allowInsecure := range []bool{false, true} {
			c := noRequests(t)
			c.AllowInsecureCallback(allowInsecure)
			_, err := c.Auth(context.Background(), callback, auth.PermSt)
			require.ErrorIs(t, err, ErrInvalidCallback, "%q", callback)
			assert.NotContains(t, err.Error(), "secret")
		}
	}
}

// The spec: "Value 'to' must be greater than 'from'" and at most 31 days and
// 1 hour, 2682000 seconds.
func TestTransactionsPeriod(t *testing.T) {
	from := time.Unix(1_700_000_000, 0)
	for name, to := range map[string]time.Time{
		"equal":            from,
		"reverse":          from.Add(-time.Second),
		"same second":      from.Add(999 * time.Millisecond),
		"a second too far": from.Add(2_682_001 * time.Second),
		"60 days":          from.AddDate(0, 0, 60),
		"beyond int64":     time.Unix(1<<62, 0),
	} {
		_, err := noRequests(t).Transactions(context.Background(), "rq-1", "acc", from, to)
		assert.ErrorIs(t, err, bank.ErrInvalidTimeRange, name)
	}
	_, err := noRequests(t).Transactions(context.Background(), "rq-1", "acc", time.Unix(-1<<62, 0), time.Unix(1<<62, 0))
	require.ErrorIs(t, err, bank.ErrInvalidTimeRange)

	for name, to := range map[string]time.Time{
		"one second":             from.Add(time.Second),
		"the longest":            from.Add(2_682_000 * time.Second),
		"until now, by the bank": {},
	} {
		c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`[]`)) })
		_, err := c.Transactions(context.Background(), "rq-1", "acc", from, to)
		assert.NoError(t, err, name)
	}
}

// throwawayKeys are two makers with keys made for the test.
func throwawayKeys(t *testing.T) (own, other *auth.CorpAuthMaker) {
	t.Helper()
	const ownKey = "-----BEGIN EC PRIVATE KEY-----\n" +
		"MC4CAQEEIAEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBoAcGBSuBBAAK\n" +
		"-----END EC PRIVATE KEY-----\n"
	own, err := auth.NewCorpAuthMaker([]byte(ownKey))
	require.NoError(t, err)
	other, err = auth.NewCorpAuthMaker([]byte(strings.Replace(ownKey, "AEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEB", "AECAgICAgICAgICAgICAgICAgICAgICAgICAgICAgIC", 1)))
	require.NoError(t, err)

	return own, other
}

// registrationCalls send an application's public key.
func registrationCalls() map[string]func(c *Client, key []byte) error {
	ctx := context.Background()

	return map[string]func(c *Client, key []byte) error{
		"/personal/auth/registration/status": func(c *Client, key []byte) error { _, err := c.RegistrationStatus(ctx, key); return err },
		"/personal/auth/registration/cancel": func(c *Client, key []byte) error { _, err := c.RegistrationCancel(ctx, key); return err },
		"/personal/auth/registration": func(c *Client, key []byte) error {
			in := validRegistration()
			in.Pubkey = key
			_, err := c.Register(ctx, in)
			if string(in.Pubkey) != string(key) {
				return errors.New("the caller's request was changed")
			}
			return err
		},
	}
}

// The bank checks X-Sign with the key from the body, so it has to be the one
// the client signs with. The three calls do not need X-Key-Id.
func TestRegistrationCallsUseTheMakersKey(t *testing.T) {
	own, other := throwawayKeys(t)
	ownPEM, err := own.PublicKeyPEM()
	require.NoError(t, err)
	otherPEM, err := other.PublicKeyPEM()
	require.NoError(t, err)
	crlf := []byte(strings.ReplaceAll(string(ownPEM), "\n", "\r\n"))
	private := []byte("-----BEGIN EC PRIVATE KEY-----\nMC4CAQEE\n-----END EC PRIVATE KEY-----\n")

	for path, call := range registrationCalls() {
		t.Run(path, func(t *testing.T) {
			var sent []byte
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, path, r.URL.Path)
				assert.Empty(t, r.Header.Values("X-Key-Id"))
				assert.NotEmpty(t, r.Header.Get("X-Sign"))
				assert.NotEmpty(t, r.Header.Get("X-Time"))
				var body struct{ Pubkey []byte }
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				sent = body.Pubkey
				_, _ = w.Write([]byte(`{"status":"Draft","keyId":"28a75537175a018645e6f8b14be7681791e701e0"}`))
			}))
			defer srv.Close()
			c, err := New(own, monobank.WithBaseURL(srv.URL))
			require.NoError(t, err)

			for _, none := range [][]byte{nil, {}} {
				require.NoError(t, call(c, none))
				assert.Equal(t, ownPEM, sent)
			}
			for _, same := range [][]byte{ownPEM, crlf} {
				require.NoError(t, call(c, same))
				assert.Equal(t, same, sent, "sent as given")
			}
			sent = nil
			for name, key := range map[string][]byte{"another key": otherPEM, "a private key": private, "not PEM": []byte("PEM")} {
				require.ErrorIs(t, call(c, key), ErrPublicKeyMismatch, name)
			}
			assert.Nil(t, sent)
		})
	}
}

// A maker of the caller's own may not know the public key.
func TestRegistrationCallsWithAMakerThatCannotTell(t *testing.T) {
	for path, call := range registrationCalls() {
		require.ErrorIs(t, call(noRequests(t), nil), ErrNoPublicKey, path)

		sent := false
		c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			sent = true
			_, _ = w.Write([]byte(`{"status":"Draft","keyId":"28a75537175a018645e6f8b14be7681791e701e0"}`))
		})
		require.NoError(t, call(c, []byte("PEM")), path)
		assert.True(t, sent, path)
	}
}

// createCalls make something at the bank; a repeat could make it twice or be
// refused because the first one worked.
func createCalls() map[string]func(c *Client) error {
	ctx := context.Background()

	return map[string]func(c *Client) error{
		"Auth": func(c *Client) error { _, err := c.Auth(ctx, "", auth.PermSt); return err },
		"AuthWithOptions": func(c *Client) error {
			_, err := c.AuthWithOptions(ctx, "", AuthOptions{SendIDs: []string{"jar/9FbwRMoYJt"}}, auth.PermJar)
			return err
		},
		"Register": func(c *Client) error { _, err := c.Register(ctx, validRegistration()); return err },
		"SignatureCreate": func(c *Client) error {
			_, err := c.SignatureCreate(ctx, &SignatureCreateRequest{Documents: []Document{goodDocument()}})
			return err
		},
	}
}

func attempts(t *testing.T, call func(c *Client) error, opts ...monobank.Option) int32 {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		n.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	c, err := New(stubMaker{}, append([]monobank.Option{
		monobank.WithBaseURL(srv.URL), monobank.WithRetry(3, time.Millisecond, time.Millisecond)}, opts...)...)
	require.NoError(t, err)
	var apiErr *monobank.APIError
	require.ErrorAs(t, call(c), &apiErr)

	return n.Load()
}

func TestCreatesAreSentOnce(t *testing.T) {
	for name, call := range createCalls() {
		assert.EqualValues(t, 1, attempts(t, call), name)
		assert.EqualValues(t, 1, attempts(t, call, monobank.WithUnsafeRetries(true)), name)
	}
}

func TestRegistrationStatusIsRetriedLikeARead(t *testing.T) {
	call := func(c *Client) error { _, err := c.RegistrationStatus(context.Background(), []byte("PEM")); return err }
	assert.EqualValues(t, 3, attempts(t, call))
}
