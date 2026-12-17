// Package relayseal holds the type that seals webhook.Relay: only a
// package of this module can name it, so only this module can implement
// the interface. Unsealing it later breaks nobody; sealing it later
// would.
package relayseal

// Seal is the parameter of webhook.Relay's Sealed method.
type Seal struct{}
