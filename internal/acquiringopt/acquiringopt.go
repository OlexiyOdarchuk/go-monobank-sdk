// Package acquiringopt lets the options of package acquiring reach a
// monobank.Client.
//
// acquiring.New takes ...monobank.Option, and that signature is
// published, so acquiring's own settings have to arrive as
// monobank.Options. Such an option is handed nothing but the
// *monobank.Client. Package monobank installs the functions below, which
// give acquiring access to unexported fields without adding anything to
// monobank's exported API.
package acquiringopt

import "log/slog"

// Settings is what acquiring's options record in a monobank.Client.
type Settings struct {
	// Mode is the value given to acquiring.WithMode, "" without it.
	Mode string
	// SplitOnTestToken is set by acquiring.WithSplitOnTestToken.
	SplitOnTestToken bool
	// InvalidCMS is set by acquiring.WithCMS for values it cannot send.
	InvalidCMS bool
}

// Both are set by package monobank when it is initialized. client is a
// *monobank.Client.
var (
	// Of returns the Settings kept in client.
	Of func(client any) *Settings
	// AddLogAttr adds attr to every record client logs. A client without
	// a logger is left as it is.
	AddLogAttr func(client any, attr slog.Attr)
)
