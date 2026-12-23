package corporate

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// The expected values below are from the published corporate-API spec
// (corporate.json, schema RegistrationKeyRequest, lines 581-632, and the 400
// examples of POST /personal/auth/registration, lines 1331-1366):
//
//	name           string, maxLength 200      "Назва — до 200 символів."
//	description    string, maxLength 94       "Мета використання API (description) — до 94 символів."
//	contactPerson  string, maxLength 100      "Контактна особа — до 100 символів"
//	phone          string, no pattern         "Телефон має складатися з 10 або 12 цифр, без плюса та пробілів
//	                                           (наприклад, 380671234567)."
//
// All seven fields are required. The spec also names rules that only the bank
// can apply: a name that is unique "без урахування регістру та пробілів", and
// an email not used by another application in Draft or New. An empty name and
// an empty contactPerson are 400 examples too, but they are not length limits
// and are left to the bank.

// registrationProbe is a client whose server, request hook and rate limiter
// all count what reaches them, so that a refusal can be shown to have happened
// before every one of them.
type registrationProbe struct {
	c      *Client
	hooks  atomic.Int32
	waits  atomic.Int32
	mu     sync.Mutex
	bodies [][]byte
}

type registrationWaitCounter struct{ n *atomic.Int32 }

func (w registrationWaitCounter) Wait(context.Context) error {
	w.n.Add(1)

	return nil
}

func newRegistrationProbe(t *testing.T) *registrationProbe {
	t.Helper()
	p := &registrationProbe{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		p.mu.Lock()
		p.bodies = append(p.bodies, b)
		p.mu.Unlock()
		_, _ = w.Write([]byte(`{"status":"Draft"}`))
	}))
	t.Cleanup(srv.Close)
	c, err := New(stubMaker{}, monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()),
		monobank.WithRequestHook(func(*http.Request) { p.hooks.Add(1) }),
		monobank.WithRateLimiter(registrationWaitCounter{&p.waits}))
	require.NoError(t, err)
	p.c = c

	return p
}

func (p *registrationProbe) sent() [][]byte {
	p.mu.Lock()
	defer p.mu.Unlock()

	return append([][]byte(nil), p.bodies...)
}

func (p *registrationProbe) requireNothingSent(t *testing.T) {
	t.Helper()
	assert.Empty(t, p.sent(), "a refused call sends no request")
	assert.Zero(t, p.hooks.Load(), "a refused call runs no request hook")
	assert.Zero(t, p.waits.Load(), "a refused call does not wait on the limiter")
}

// requireRefusal registers in and checks the sentinel, that the error is not an
// API error, that nothing was sent, and the text.
func (p *registrationProbe) requireRefusal(t *testing.T, in *RegistrationRequest, want string) {
	t.Helper()
	out, err := p.c.Register(t.Context(), in)
	assert.Nil(t, out)
	require.ErrorIs(t, err, ErrInvalidRegistration)
	var apiErr *monobank.APIError
	assert.NotErrorAs(t, err, &apiErr)
	assert.NotErrorIs(t, err, ErrLogoTooLarge)
	assert.EqualError(t, err, "corporate: invalid registration request: "+want)
	p.requireNothingSent(t)
}

// requireSent registers in and checks that exactly the JSON of in was sent.
func (p *registrationProbe) requireSent(t *testing.T, in *RegistrationRequest) {
	t.Helper()
	want, err := json.Marshal(in)
	require.NoError(t, err)
	out, err := p.c.Register(t.Context(), in)
	require.NoError(t, err)
	assert.Equal(t, RegistrationDraft, out.Status)
	sent := p.sent()
	require.Len(t, sent, 1)
	assert.JSONEq(t, string(want), string(sent[0]))
}

// validRegistration is a request every field of which is inside the limits.
func validRegistration() *RegistrationRequest {
	return &RegistrationRequest{
		Pubkey:        []byte("PEM"),
		Name:          `ТОВ "Приклад"`,
		Description:   "Сервіс обліку персональних фінансів",
		ContactPerson: "Роман Шевченко",
		Phone:         "380671234567",
		Email:         "etc@example.com",
		Logo:          []byte{1},
	}
}

func TestRegister_validRequestIsSent(t *testing.T) {
	newRegistrationProbe(t).requireSent(t, validRegistration())
}

// lengthCase is a field with a maximum length in characters.
type lengthCase struct {
	field string
	max   int
	set   func(in *RegistrationRequest, v string)
}

func lengthCases() []lengthCase {
	return []lengthCase{
		{"name", 200, func(in *RegistrationRequest, v string) { in.Name = v }},
		{"description", 94, func(in *RegistrationRequest, v string) { in.Description = v }},
		{"contactPerson", 100, func(in *RegistrationRequest, v string) { in.ContactPerson = v }},
	}
}

func TestRegister_textFieldMaxLength(t *testing.T) {
	for _, lc := range lengthCases() {
		t.Run(lc.field, func(t *testing.T) {
			want := lc.field + " must be at most " + strconv.Itoa(lc.max) + " characters"
			// The limit is in characters, as maxLength is: 100 Cyrillic
			// letters are 200 bytes. Outside the Basic Multilingual Plane a
			// character is one code point, four bytes and two UTF-16 units.
			makers := map[string]func(n int) string{
				"ascii":    func(n int) string { return strings.Repeat("a", n) },
				"cyrillic": func(n int) string { return strings.Repeat("ж", n) },
				"emoji":    func(n int) string { return strings.Repeat("😀", n) },
				"mixed":    func(n int) string { return strings.Repeat("aж😀", n/3) + strings.Repeat("a", n%3) },
			}
			for kind, mk := range makers {
				for _, n := range []int{1, lc.max - 1, lc.max} {
					t.Run(fmt.Sprintf("sent %s %d", kind, n), func(t *testing.T) {
						in := validRegistration()
						lc.set(in, mk(n))
						newRegistrationProbe(t).requireSent(t, in)
					})
				}
				for _, n := range []int{lc.max + 1, lc.max + 2, 2 * lc.max, 100 * lc.max} {
					t.Run(fmt.Sprintf("refused %s %d", kind, n), func(t *testing.T) {
						in := validRegistration()
						lc.set(in, mk(n))
						newRegistrationProbe(t).requireRefusal(t, in, want)
					})
				}
			}
			t.Run("refused invalid UTF-8", func(t *testing.T) {
				// Each invalid byte counts as one character, as in checkLength
				// of the business package.
				in := validRegistration()
				lc.set(in, strings.Repeat("\xff", lc.max+1))
				newRegistrationProbe(t).requireRefusal(t, in, want)
			})
			t.Run("refused with a line break past the limit", func(t *testing.T) {
				in := validRegistration()
				lc.set(in, strings.Repeat("a", lc.max)+"\n")
				newRegistrationProbe(t).requireRefusal(t, in, want)
			})
		})
	}
}

// Empty text fields are not length limits: the bank answers for them, and the
// SDK sends them as before.
func TestRegister_emptyTextFieldsAreLeftToTheBank(t *testing.T) {
	for _, lc := range lengthCases() {
		t.Run(lc.field, func(t *testing.T) {
			in := validRegistration()
			lc.set(in, "")
			newRegistrationProbe(t).requireSent(t, in)
		})
	}
}

// Rules that only the bank can apply are not checked: a name is unique
// ignoring case and spaces, and an email is unique among applications in Draft
// or New. The spec lists "invalid email" as a 400 (line 1369) without defining
// the format, so the SDK checks none.
func TestRegister_serverSideRulesAreNotChecked(t *testing.T) {
	for name, set := range map[string]func(in *RegistrationRequest){
		"name with spaces":      func(in *RegistrationRequest) { in.Name = "  ТОВ   Приклад  " },
		"name in upper case":    func(in *RegistrationRequest) { in.Name = "ТОВ ПРИКЛАД" },
		"name only spaces":      func(in *RegistrationRequest) { in.Name = "   " },
		"empty email":           func(in *RegistrationRequest) { in.Email = "" },
		"email without at":      func(in *RegistrationRequest) { in.Email = "not-an-email" },
		"no pubkey":             func(in *RegistrationRequest) { in.Pubkey = nil },
		"no logo":               func(in *RegistrationRequest) { in.Logo = nil },
		"contact person spaces": func(in *RegistrationRequest) { in.ContactPerson = "  " },
	} {
		t.Run(name, func(t *testing.T) {
			in := validRegistration()
			set(in)
			newRegistrationProbe(t).requireSent(t, in)
		})
	}
}

// Pubkey is not parsed: the spec has the bank answer 400 when it cannot parse
// the PEM block (the invalid-pubkey example, corporate.json lines 1320-1325),
// and 500 when the key is not secp256k1 or its structure is damaged (line
// 1476), and the SDK leaves both to the bank. Whatever bytes the caller gives
// are sent.
func TestRegister_pubkeyIsNotParsed(t *testing.T) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	require.NoError(t, err)

	for name, pubkey := range map[string][]byte{
		"text that is not PEM":         []byte("not a key"),
		"a PEM block of another curve": pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}),
		"a PEM block with junk inside": pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: []byte{1, 2, 3}}),
		"a block labeled private key":  pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}),
	} {
		t.Run(name, func(t *testing.T) {
			in := validRegistration()
			in.Pubkey = pubkey
			newRegistrationProbe(t).requireSent(t, in)
		})
	}
}

func TestRegister_phoneIs10Or12Digits(t *testing.T) {
	const want = "phone must be 10 or 12 digits, without a plus or spaces"
	sent := map[string]string{
		"10 digits":               "0671234567",
		"12 digits":               "380671234567",
		"10 zeros":                "0000000000",
		"12 nines":                "999999999999",
		"10 digits, leading zero": "0123456789",
	}
	refused := map[string]string{
		"empty":                  "",
		"1 digit":                "0",
		"9 digits":               "067123456",
		"11 digits":              "38067123456",
		"13 digits":              "3806712345678",
		"14 digits":              "38067123456789",
		"100 digits":             strings.Repeat("1", 100),
		"plus and 12 digits":     "+380671234567", // 13 characters
		"plus and 11 digits":     "+38067123456",  // 12 characters: right length, wrong shape
		"plus and 9 digits":      "+067123456",    // 10 characters
		"spaces, 12 characters":  "380 67123456",
		"spaces, 10 characters":  "067 123 45",
		"leading space":          " 0671234567",
		"trailing space":         "0671234567 ",
		"trailing newline":       "0671234567\n",
		"dashes":                 "067-123-4567",
		"parentheses":            "(067)1234567",
		"letter in 10":           "067123456a",
		"letter in 12":           "38067123456O",
		"dot":                    "067.123.45",
		"arabic-indic digits":    "٠٦٧١٢٣٤٥٦٧",            // 10 digits, 20 bytes
		"fullwidth digits":       "０６７１２３４５６７",            // 10 digits, 30 bytes
		"devanagari 12":          "३८०६७१२३४५६७",          // 12 digits
		"10 emoji":               strings.Repeat("😀", 10), // 10 characters, 40 bytes
		"10 cyrillic letters":    strings.Repeat("ж", 10),
		"bad bytes, 10":          strings.Repeat("\xff", 10),
		"digits then NUL":        "067123456\x00",
		"superscript digits, 10": "⁰⁶⁷¹²³⁴⁵⁶⁷",
	}
	for name, phone := range sent {
		t.Run("sent "+name, func(t *testing.T) {
			in := validRegistration()
			in.Phone = phone
			newRegistrationProbe(t).requireSent(t, in)
		})
	}
	for name, phone := range refused {
		t.Run("refused "+name, func(t *testing.T) {
			in := validRegistration()
			in.Phone = phone
			newRegistrationProbe(t).requireRefusal(t, in, want)
		})
	}
}

// Nothing the caller typed comes back in the error: it names the field and its
// limit, never the value. Every other field of the request is a marker too.
func TestRegister_refusalsNeverCarryTheValue(t *testing.T) {
	markers := []string{"Шевченко-маркер", "Сервіс-маркер", "Назва-маркер", "380671234567", "marker@example.com"}
	base := func() *RegistrationRequest {
		return &RegistrationRequest{
			Pubkey: []byte("PEM-маркер"), Name: "Назва-маркер", Description: "Сервіс-маркер",
			ContactPerson: "Шевченко-маркер", Phone: "380671234567", Email: "marker@example.com", Logo: []byte{1},
		}
	}
	cases := map[string]func(in *RegistrationRequest){
		"name": func(in *RegistrationRequest) {
			in.Name = strings.Repeat("Н", 150) + "Назва-маркер" + strings.Repeat("Н", 50)
		},
		"description": func(in *RegistrationRequest) { in.Description = strings.Repeat("С", 90) + "Сервіс-маркер" },
		"contactPerson": func(in *RegistrationRequest) {
			in.ContactPerson = strings.Repeat("Ш", 90) + "Шевченко-маркер"
		},
		"phone":         func(in *RegistrationRequest) { in.Phone = "+380671234567" },
		"phone letters": func(in *RegistrationRequest) { in.Phone = "marker@example.com" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			in := base()
			mutate(in)
			p := newRegistrationProbe(t)
			_, err := p.c.Register(t.Context(), in)
			require.ErrorIs(t, err, ErrInvalidRegistration)
			p.requireNothingSent(t)
			texts := []string{err.Error(), fmt.Sprintf("%v", err), fmt.Sprintf("%+v", err),
				fmt.Sprintf("%#v", err), fmt.Sprintf("%q", err), fmt.Sprintf("%s", err)}
			for _, text := range texts {
				for _, m := range markers {
					assert.NotContains(t, text, m)
				}
				// No Cyrillic and no digit run of the phone either.
				assert.NotContains(t, text, "Н")
				assert.NotContains(t, text, "С")
				assert.NotContains(t, text, "Ш")
				assert.NotContains(t, text, "0671234567")
				assert.NotContains(t, text, "@")
			}
		})
	}
}

// The existing checks keep their order: nil, then the logo size, then the
// fields in the order of the struct (name, description, contactPerson, phone).
func TestRegister_orderOfChecks(t *testing.T) {
	long := func(n int) string { return strings.Repeat("a", n) }

	t.Run("nil", func(t *testing.T) {
		p := newRegistrationProbe(t)
		out, err := p.c.Register(t.Context(), nil)
		assert.Nil(t, out)
		require.ErrorIs(t, err, ErrNilRequest)
		assert.NotErrorIs(t, err, ErrInvalidRegistration)
		p.requireNothingSent(t)
	})
	t.Run("logo before fields", func(t *testing.T) {
		in := validRegistration()
		in.Logo = make([]byte, MaxRegistrationLogoBytes+1)
		in.Name = long(201)
		in.Phone = "+1"
		p := newRegistrationProbe(t)
		_, err := p.c.Register(t.Context(), in)
		require.ErrorIs(t, err, ErrLogoTooLarge)
		assert.NotErrorIs(t, err, ErrInvalidRegistration)
		p.requireNothingSent(t)
	})
	t.Run("name before description", func(t *testing.T) {
		in := validRegistration()
		in.Name, in.Description, in.ContactPerson, in.Phone = long(201), long(95), long(101), "1"
		newRegistrationProbe(t).requireRefusal(t, in, "name must be at most 200 characters")
	})
	t.Run("description before contactPerson", func(t *testing.T) {
		in := validRegistration()
		in.Description, in.ContactPerson, in.Phone = long(95), long(101), "1"
		newRegistrationProbe(t).requireRefusal(t, in, "description must be at most 94 characters")
	})
	t.Run("contactPerson before phone", func(t *testing.T) {
		in := validRegistration()
		in.ContactPerson, in.Phone = long(101), "1"
		newRegistrationProbe(t).requireRefusal(t, in, "contactPerson must be at most 100 characters")
	})
	t.Run("phone last", func(t *testing.T) {
		in := validRegistration()
		in.Phone = "1"
		newRegistrationProbe(t).requireRefusal(t, in, "phone must be 10 or 12 digits, without a plus or spaces")
	})
}

// The refusal is wrapped with %w: the sentinel stays reachable through a
// caller's own wrapping, and the sentinel has a stable text.
func TestRegister_refusalWrapsSentinel(t *testing.T) {
	in := validRegistration()
	in.Phone = "1"
	_, err := newRegistrationProbe(t).c.Register(t.Context(), in)
	wrapped := fmt.Errorf("registering: %w", err)
	assert.True(t, errors.Is(wrapped, ErrInvalidRegistration))
	assert.EqualError(t, ErrInvalidRegistration, "corporate: invalid registration request")
}
