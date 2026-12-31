package business

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/apphook"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/bodyread"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/eventjson"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

const (
	// accessTokenExpiresIn is the expires_in of every token, in seconds. The
	// specification recommends 5 to 15 minutes.
	accessTokenExpiresIn = 600

	// accessTokenPastMinutes is how many minutes before the current one still
	// have their token in force. A token issued in the last second of a
	// minute has to last expires_in, 10 minutes, and one more covers a
	// delivery sent at the very end and a clock up to a minute ahead.
	accessTokenPastMinutes = 11

	// accessTokenLabel separates these tokens from any other use of the same
	// secret. Its number changes with the way a token is computed.
	accessTokenLabel = "monobank/business/token/1"

	// minTokenSecretBytes is the shortest TokenSecret NewTokenHandler takes.
	minTokenSecretBytes = 32

	// maxTokenRequestBytes caps the body of a token request, which holds two
	// short strings.
	maxTokenRequestBytes = 64 << 10
)

var (
	// ErrInvalidTokenHandler indicates options [NewTokenHandler] refuses. The
	// error text names the field and the rule that failed (for example
	// "Credentials: the list is empty") and never includes a value.
	ErrInvalidTokenHandler = errors.New("business: invalid token handler options")
	// ErrTokenRequest indicates a token request that could not be read. The
	// error text names the field and never includes a value.
	ErrTokenRequest = errors.New("business: token request refused")
	// ErrTokenCredentials indicates a token request whose client_id and
	// client_secret are not one of [TokenHandlerOptions.Credentials].
	ErrTokenCredentials = errors.New("business: token request credentials refused")
)

// TokenCredentials is what the bank presents to the token endpoint, as it was
// given to [Client.SaveWebhook].
//
// [TokenCredentials.LogValue], [TokenCredentials.Format] and
// [TokenCredentials.MarshalJSON] hide both fields.
type TokenCredentials struct {
	// Login is [WebhookRequest.Login], exactly the same text. The bank sends
	// it as client_id.
	Login string
	// TokenSecret is [WebhookRequest.TokenSecret], exactly the same text. The
	// bank sends it as client_secret, and the tokens are computed with it as
	// the key. It has to be at least 32 bytes long: use a random one, for
	// example 32 random bytes encoded as base64.
	TokenSecret string
}

// LogValue implements [slog.LogValuer]: both fields are shown as "***".
func (c TokenCredentials) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("login", redact.Secret(c.Login)),
		slog.String("tokenSecret", redact.Secret(c.TokenSecret)),
	)
}

// Format prints, for every verb, the masked view that
// [TokenCredentials.LogValue] gives slog.
func (c TokenCredentials) Format(f fmt.State, verb rune) { redact.Format(f, verb, c.LogValue()) }

// MarshalJSON writes both fields masked, so credentials that end up in a JSON
// dump of a configuration do not show there. [NewTokenHandler] refuses
// credentials read back from such a dump.
func (c TokenCredentials) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct{ Login, TokenSecret string }{redact.Secret(c.Login), redact.Secret(c.TokenSecret)})
}

// TokenHandlerOptions configures [NewTokenHandler].
//
// [TokenHandlerOptions.LogValue] and [TokenHandlerOptions.Format] show how
// many credentials there are, not the credentials. Do not keep the options
// after the handler is built: their fields hold the credentials as they are.
type TokenHandlerOptions struct {
	// Credentials is required. Normally it is one pair; while you replace the
	// secret it is two, see [TokenHandler]. Both fields of a pair have to be
	// non-empty and valid UTF-8, and TokenSecret at least 32 bytes long.
	// NewTokenHandler copies the list.
	//
	// All pairs are of one company: Tokens returns the tokens of each. For
	// several companies build a handler for each one.
	Credentials []TokenCredentials

	// BodyTimeout bounds the reading of the whole body; 0 means 10 s. When
	// it ends first the answer is 408. A negative value means no limit of
	// the handler's own. A positive server ReadTimeout no longer than this
	// limit is kept. Otherwise the handler sets a fresh deadline when
	// it gets the request; a deadline set by middleware is replaced. Set
	// ReadHeaderTimeout and ReadTimeout on the server too: only the latter
	// bounds the body behind a ResponseWriter that has neither
	// SetReadDeadline nor Unwrap() http.ResponseWriter.
	BodyTimeout time.Duration

	// OnError is optional. It receives the reason of every refusal, except
	// the 405 for another method, and a Content-Type other than
	// application/json, which refuses nothing. Refusals match
	// [ErrTokenRequest], also *http.MaxBytesError for a body that is too
	// large, or [ErrTokenCredentials]. The texts contain no client_id,
	// secret, token or other value from the request. A panic of OnError is
	// swallowed and changes no answer.
	OnError func(err error)
}

// LogValue implements [slog.LogValuer]: the number of credentials and whether
// OnError is set.
func (o TokenHandlerOptions) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Int("credentials", len(o.Credentials)),
		slog.Duration("bodyTimeout", o.BodyTimeout),
		slog.Bool("onErrorSet", o.OnError != nil),
	)
}

// Format prints, for every verb, the masked view that
// [TokenHandlerOptions.LogValue] gives slog.
func (o TokenHandlerOptions) Format(f fmt.State, verb rune) { redact.Format(f, verb, o.LogValue()) }

// TokenHandler is an http.Handler for the token endpoint of the payment
// webhooks: mount it at the address given to [Client.SaveWebhook] as
// [WebhookRequest.TokenURL], and give its method [TokenHandler.Tokens] to
// [WebhookHandlerOptions.Tokens]. Build it with [NewTokenHandler]; the zero
// value answers POST with 503.
//
// # Setting up
//
// The bank calls the token endpoint while SaveWebhook runs, and saves the
// settings only when it gets a token. So first serve this handler and the
// [WebhookHandler], then call SaveWebhook. The address may not redirect.
//
// # Tokens
//
// Tokens are computed and not stored. A token is
//
//	base64url(HMAC-SHA256(TokenSecret, "monobank/business/token/1\n" + minute + "\n" + Login))
//
// without padding, where minute is the Unix time in seconds divided by 60 and
// rounded down, in decimal. Handlers with the same credentials therefore
// issue and accept the same tokens: several instances need no shared store,
// and a token issued before a restart is accepted after it. Requests within
// one minute get the same token.
//
// expires_in is 600 seconds. A token is accepted for that long and for 1 to 2
// minutes more, and also by an instance whose clock is up to a minute behind.
// Keep the clocks synchronised: a delivery whose token is not in force is
// answered 401 by [WebhookHandler], and the bank does not repeat it.
//
// A single token cannot be revoked; replacing the secret ends all of them.
//
// # Replacing the secret
//
// Keeping the old pair does not extend a token that was already issued: it
// is refused after at most 12 minutes, and a repeat answered 401 does not
// come again. The old pair stays because the bank may still ask for a token
// with it. So:
//
//  1. Add the new pair to Credentials beside the old one in every instance.
//     If the signing secret changes too, add the new one to
//     [WebhookHandlerOptions.SigningSecrets] beside the old one.
//  2. Wait until no delivery waits for a repeat: for 30 minutes after that
//     rollout no instance was down, and every delivery was answered within
//     15 s and not with a 3xx, 408, 429 or 5xx. Then call
//     [Client.SaveWebhook] with the new values. If the signing secret stays,
//     pass the current one.
//  3. If SaveWebhook returned an error, keep the old values and call it
//     again: the old settings may still be in force. After it succeeds, wait
//     at least 30 minutes more, then remove the old pair and the old signing
//     secret from every instance.
//  4. Compare the statement ([Client.Statement]) with the payments received
//     since before the change: an event the bank gave up on is only there.
//
// The 30 minutes are a margin, not a number from the bank: five attempts
// (bank support, 2026-12-24) 4 to 5 minutes apart take 16 to 20 minutes, and
// the specification guarantees neither number. The docs do not say whether a
// repeat carries a new token, so step 2 matters. For a leaked secret do not
// wait in either step: call SaveWebhook as soon as every instance has the new
// values, remove the old ones as soon as it succeeds, and rely on the
// statement.
//
// # Answers
//
//   - the method is not POST → 405;
//   - the body is over 64 KiB → 413, or did not arrive whole → 408;
//   - the body is not a JSON object, or client_id or client_secret is
//     missing, empty, repeated or not a string → 400;
//   - the two are not one of Credentials → 401. The answer does not tell
//     which one is wrong;
//   - otherwise 200 with access_token and expires_in.
//
// Unknown fields are ignored. The body of a refusal is {"error":"…"} with a
// fixed text; details go only to OnError. SaveWebhook reports a 401 as the
// error code [ErrCodeWebhookTokenUnauthorized] and the other refusals as
// [ErrCodeWebhookTokenUnreachable].
//
// The handler starts no goroutines. See [TokenHandlerOptions.BodyTimeout].
//
// https://corp-api.monobank.ua/docs/#tag/webhooks
type TokenHandler struct {
	// issuer returns the tokenIssuer, which holds the secrets. It is a
	// function and not a field for the reason given in WebhookHandler: fmt
	// prints the fields of a struct, and of a function only the address.
	issuer func() *tokenIssuer
}

// tokenIssuer is what a [TokenHandler] does and holds. Nothing in it changes
// after the constructor.
type tokenIssuer struct {
	bodyTimeout time.Duration
	credentials []tokenCredential
	onError     func(err error)
}

// tokenCredential is a TokenCredentials with the digests a request is
// compared with. They are arrays, so every comparison is of equal lengths.
type tokenCredential struct {
	login, secret       string
	loginSum, secretSum [sha256.Size]byte
}

// NewTokenHandler validates opts and returns a handler. It does no I/O. A
// refusal matches [ErrInvalidTokenHandler] and names the field and the rule,
// never the value.
//
//	tokens, err := business.NewTokenHandler(business.TokenHandlerOptions{
//		Credentials: []business.TokenCredentials{{Login: login, TokenSecret: tokenSecret}},
//		OnError:     func(err error) { log.Print(err) },
//	})
//	if err != nil {
//		return err
//	}
//	payments, err := business.NewWebhookHandler(business.WebhookHandlerOptions{
//		Tokens: tokens.Tokens,
//		// SigningSecrets, OnEvent, OnUnparsed, …
//	})
//	if err != nil {
//		return err
//	}
//	http.Handle("POST /webhooks/token", tokens)
//	http.Handle("POST /webhooks/payments", payments)
func NewTokenHandler(opts TokenHandlerOptions) (*TokenHandler, error) {
	if err := checkTokenCredentials(opts.Credentials); err != nil {
		return nil, err
	}
	issuer := &tokenIssuer{bodyTimeout: opts.BodyTimeout, credentials: newTokenCredentials(opts.Credentials), onError: opts.OnError}

	return &TokenHandler{issuer: func() *tokenIssuer { return issuer }}, nil
}

func checkTokenCredentials(list []TokenCredentials) error {
	invalid := func(field, rule string) error {
		return fmt.Errorf("%w: %s: %s", ErrInvalidTokenHandler, field, rule)
	}
	if len(list) == 0 {
		return invalid("Credentials", "the list is empty")
	}
	for i, c := range list {
		for _, f := range []struct{ name, value string }{{"Login", c.Login}, {"TokenSecret", c.TokenSecret}} {
			field := fmt.Sprintf("Credentials[%d].%s", i, f.name)
			if strings.TrimSpace(f.value) == "" {
				return invalid(field, "it is empty or blank")
			}
			// The bank sends the pair in JSON, which cannot carry such a value.
			if !utf8.ValidString(f.value) {
				return invalid(field, "it is not valid UTF-8")
			}
		}
		if len(c.TokenSecret) < minTokenSecretBytes {
			return invalid(fmt.Sprintf("Credentials[%d].TokenSecret", i),
				fmt.Sprintf("it is shorter than %d bytes", minTokenSecretBytes))
		}
	}

	return nil
}

func newTokenCredentials(list []TokenCredentials) []tokenCredential {
	out := make([]tokenCredential, len(list))
	for i, c := range list {
		out[i] = tokenCredential{
			login: c.Login, secret: c.TokenSecret,
			loginSum: sha256.Sum256([]byte(c.Login)), secretSum: sha256.Sum256([]byte(c.TokenSecret)),
		}
	}

	return out
}

// Tokens returns every access token in force now, for
// [WebhookHandlerOptions.Tokens]: 13 for each pair of Credentials. It does no
// I/O and does not use ctx. Only a TokenHandler that was not built with
// [NewTokenHandler] returns an error, which matches [ErrInvalidTokenHandler].
func (h *TokenHandler) Tokens(_ context.Context) ([]string, error) {
	if h.issuer == nil {
		return nil, fmt.Errorf("%w: build the handler with NewTokenHandler", ErrInvalidTokenHandler)
	}

	return accessTokensAt(h.issuer().credentials, time.Now()), nil
}

// ServeHTTP implements http.Handler.
func (h *TokenHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var bodyTimeout time.Duration
	var onError func(error)
	if h.issuer != nil {
		bodyTimeout, onError = h.issuer().bodyTimeout, h.issuer().onError
	}
	reader := bodyread.Begin(w, r, bodyTimeout)
	apphook.Serve(onError, "business", func() { h.serve(w, r, reader) })
}

func (h *TokenHandler) serve(w http.ResponseWriter, r *http.Request, reader *bodyread.Body) {
	switch {
	case r.Method != http.MethodPost:
		w.Header().Set("Allow", http.MethodPost)
		writeWebhookProblem(w, &webhookProblem{http.StatusMethodNotAllowed, "method not allowed", nil})
	case h.issuer == nil:
		// A TokenHandler{} has no credentials, and no OnError.
		writeWebhookProblem(w, &webhookProblem{http.StatusServiceUnavailable, "token handler is not ready", nil})
	default:
		h.issuer().serve(w, r, reader)
	}
}

// serve answers a POST.
func (is *tokenIssuer) serve(w http.ResponseWriter, r *http.Request, reader *bodyread.Body) {
	if text := webhookContentTypeProblem(r.Header); text != "" {
		is.report(errors.New("business: unusual token request, not refused for it: " + text))
	}
	accessToken, problem := is.issue(reader)
	if problem != nil {
		is.report(problem.err)
		writeWebhookProblem(w, problem)

		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	// The bank may have hung up, and there is nobody else to tell.
	_ = json.NewEncoder(w).Encode(struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int32  `json:"expires_in"`
	}{accessToken, accessTokenExpiresIn})
}

// issue reads a request and returns the token of the pair it presents.
func (is *tokenIssuer) issue(reader *bodyread.Body) (string, *webhookProblem) {
	body, err := reader.Read(maxTokenRequestBytes)
	if err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			return "", &webhookProblem{
				http.StatusRequestEntityTooLarge, "request body too large", fmt.Errorf("%w: %w", ErrTokenRequest, err),
			}
		}

		return "", &webhookProblem{
			http.StatusRequestTimeout, "request body did not arrive whole", &tokenReadError{err},
		}
	}
	clientID, clientSecret, err := readTokenRequest(body)
	if err != nil {
		return "", &webhookProblem{http.StatusBadRequest, "malformed token request", err}
	}
	matched, ok := matchTokenCredentials(is.credentials, clientID, clientSecret)
	if !ok {
		return "", &webhookProblem{http.StatusUnauthorized, "unknown client credentials", ErrTokenCredentials}
	}

	return accessTokenAt(matched.login, matched.secret, unixMinute(time.Now())), nil
}

func (is *tokenIssuer) report(err error) {
	apphook.Report(is.onError, err)
}

// tokenReadError hides the text of a failed read, as internal/bodyread does,
// and matches both ErrTokenRequest and the cause.
type tokenReadError struct{ cause error }

func (*tokenReadError) Error() string {
	return ErrTokenRequest.Error() + ": the body did not arrive whole"
}

func (e *tokenReadError) Unwrap() []error { return []error{ErrTokenRequest, e.cause} }

// Format prints the text of Error for every verb: %#v and %d would show the
// cause.
func (e *tokenReadError) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, e.Error()) }

// readTokenRequest reads client_id and client_secret. It does not use
// encoding/json, which ignores the case of a name, takes the last of two
// equal names and replaces invalid Unicode in a value.
func readTokenRequest(body []byte) (clientID, clientSecret string, err error) {
	root, valid := eventjson.Read(body)
	object, isObject := root.(eventjson.Object)
	if !valid || !isObject {
		return "", "", fmt.Errorf("%w: the body is not a JSON object", ErrTokenRequest)
	}
	if clientID, err = tokenRequestField(object, "client_id"); err != nil {
		return "", "", err
	}
	if clientSecret, err = tokenRequestField(object, "client_secret"); err != nil {
		return "", "", err
	}

	return clientID, clientSecret, nil
}

func tokenRequestField(object eventjson.Object, name string) (string, error) {
	value, found, single := object.Member(name)
	text, isString := value.(string)
	problem := ""
	switch {
	case !found:
		problem = "missing"
	case !single:
		problem = "repeated"
	case !isString:
		problem = "not a string"
	case text == "":
		problem = "empty"
	}
	if problem != "" {
		return "", fmt.Errorf("%w: %s: %s", ErrTokenRequest, name, problem)
	}

	return text, nil
}

// matchTokenCredentials looks for the pair a request presents. Digests are
// compared, so the time does not depend on a length, and both fields of every
// pair always are, so it does not tell which field differs or which pair
// matched.
func matchTokenCredentials(credentials []tokenCredential, clientID, clientSecret string) (tokenCredential, bool) {
	loginSum, secretSum := sha256.Sum256([]byte(clientID)), sha256.Sum256([]byte(clientSecret))
	match, index := 0, 0
	for i := range credentials {
		login := subtle.ConstantTimeCompare(loginSum[:], credentials[i].loginSum[:])
		secret := subtle.ConstantTimeCompare(secretSum[:], credentials[i].secretSum[:])
		match |= login & secret
		index = subtle.ConstantTimeSelect(login&secret, i, index)
	}
	if match != 1 {
		return tokenCredential{}, false
	}

	return credentials[index], true
}

// unixMinute numbers the minutes since the Unix epoch.
func unixMinute(t time.Time) int64 { return t.Unix() / 60 }

// accessTokenAt computes the token issued during minute; the rule is in the
// documentation of TokenHandler.
func accessTokenAt(login, secret string, minute int64) string {
	mac := hmac.New(sha256.New, []byte(secret))
	// Write on a hash never returns an error.
	_, _ = io.WriteString(mac, accessTokenLabel+"\n"+strconv.FormatInt(minute, 10)+"\n"+login)

	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// accessTokensAt computes the tokens in force at now: of the current minute,
// of the accessTokenPastMinutes before it, and of the next one, which an
// instance whose clock is ahead may already issue.
func accessTokensAt(credentials []tokenCredential, now time.Time) []string {
	current := unixMinute(now)
	out := make([]string, 0, len(credentials)*(accessTokenPastMinutes+2))
	for _, c := range credentials {
		for minute := current + 1; minute >= current-accessTokenPastMinutes; minute-- {
			out = append(out, accessTokenAt(c.login, c.secret, minute))
		}
	}

	return out
}
