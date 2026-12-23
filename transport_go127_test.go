//go:build go1.27

package monobank

// transportRepeatsProtocolError is whether net/http repeats a request by
// itself after RST_STREAM with PROTOCOL_ERROR. Go 1.27 stopped doing so.
const transportRepeatsProtocolError = false
