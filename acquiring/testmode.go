package acquiring

import (
	"errors"
	"slices"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/acquiringopt"
)

// Mode is the kind of token a [Client] is used with, as declared with
// [WithMode].
type Mode string

// Possible Mode values.
const (
	// ModeProduction is for a token from the business cabinet. It is the
	// default, and such a client refuses nothing.
	ModeProduction Mode = "production"
	// ModeTest is for a test token, the one issued at
	// https://api.monobank.ua/. Payments made with it take no money. The
	// client refuses the calls listed at [ErrTestMode] before sending
	// them.
	ModeTest Mode = "test"
)

// ErrTestMode is wrapped by the error of a call that a client in
// [ModeTest] refuses to send, so nothing reached the bank. The error text
// says why the call was refused and how to test it.
//
// Refused are:
//
//   - [Client.SplitReceivers] and [Client.SplitReceiverByID];
//   - [Client.CreateInvoice], [Client.PaymentDirect] and
//     [Client.WalletPayment], when any line of
//     MerchantPaymInfo.BasketOrder has a SplitReceiverID;
//   - [Client.Receipt], with or without an email: monobank's docs say the
//     endpoint does not work with a test token.
//
// monobank support (December 2026) described test mode as taking no
// money, delivering webhooks, and making all acquiring actions
// available. The SDK keeps the refusals above: the Receipt refusal rests
// on monobank's docs, which say the endpoint does not work with a test
// token, and the split refusals rest on developers' reports.
//
// The split calls are refused because developers report that split cannot
// be switched off on a test token: after one split invoice, or one call
// of split-receiver/list, every later invoice needs basketOrder, and a new
// test token does not undo it. monobank does not document this.
// [WithSplitOnTestToken] allows these calls. Nothing allows Receipt.
var ErrTestMode = errors.New("acquiring: refused on a test token")

// WithMode declares what kind of token the client is used with. The
// default is [ModeProduction]. A value that is neither ModeProduction nor
// ModeTest is taken as ModeTest, so that a mistyped value from a
// configuration file leaves the guards on.
//
//	cli := acquiring.New(token, acquiring.WithMode(acquiring.ModeTest))
//
// Nothing changes on the wire: monobank tells a test payment from a real
// one by the token alone. The SDK cannot check the declaration, so a
// production token declared ModeTest still moves real money.
//
// The mode is visible when the client is printed with fmt, and a test
// client adds mode=test to the records of [monobank.WithLogger].
//
// The option has an effect only in [New].
func WithMode(m Mode) monobank.Option {
	return func(c *monobank.Client) {
		acquiringopt.Of(c).Mode = string(m)
	}
}

// WithSplitOnTestToken lets a client in [ModeTest] send the split calls
// that it otherwise refuses; see [ErrTestMode] for what they can do to the
// token. Use it only with a test token you can spare. [Client.Receipt]
// stays refused. A client in [ModeProduction] is not affected.
func WithSplitOnTestToken() monobank.Option {
	return func(c *monobank.Client) {
		acquiringopt.Of(c).SplitOnTestToken = true
	}
}

// Mode returns the mode the client was built with; see [WithMode].
func (c *Client) Mode() Mode {
	if c.mode == "" {
		return ModeProduction
	}

	return c.mode
}

// guideURL is the testing guide the refusals link to. It is the English
// page, because the messages are English.
const guideURL = "https://monobank.ishawyha.dev/go/en/guides/acquiring/testing/"

// testModeError is the error of a refused call. It names no token, id or
// part of the request.
type testModeError struct {
	method  string
	why     string
	how     string
	section string
}

func (e *testModeError) Error() string {
	return "acquiring: " + e.method + " refused on a test token: " + e.why +
		"\nTo test this: " + e.how + "; see " + guideURL + e.section
}

func (e *testModeError) Unwrap() error { return ErrTestMode }

// guardSplit refuses method, which uses payment splitting, on a test
// client without [WithSplitOnTestToken].
func (c *Client) guardSplit(method string) error {
	if c.mode != ModeTest || c.splitOnTestToken {
		return nil
	}

	return &testModeError{
		method:  method,
		why:     "split mode cannot be switched off on a test token, and every later invoice would need basketOrder",
		how:     "use a test token you can spare with acquiring.WithSplitOnTestToken(), or test without the bank with monobanktest",
		section: "#split-payments",
	}
}

// guardSplitLines is [Client.guardSplit] for the methods that use
// splitting only when a basket line names a receiver.
func (c *Client) guardSplitLines(method string, info *MerchantPaymInfo) error {
	if info == nil {
		return nil
	}
	split := slices.ContainsFunc(info.BasketOrder, func(line BasketItem) bool {
		return line.SplitReceiverID != ""
	})
	if !split {
		return nil
	}

	return c.guardSplit(method)
}

// guardReceipt refuses [Client.Receipt] on a test client.
func (c *Client) guardReceipt() error {
	if c.mode != ModeTest {
		return nil
	}

	return &testModeError{
		method:  "Receipt", //nolint:goconst // a method name in a message; the other "Receipt" strings are test names
		why:     "monobank does not support invoice/receipt with a test token",
		how:     "mock the call with monobanktest, or pay a small invoice with a production token and refund it (live test, refund opt-in)",
		section: "#receipts",
	}
}
