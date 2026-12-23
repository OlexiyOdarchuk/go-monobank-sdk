//go:build !go1.27

package personal_test

// protocolErrorStatusRequests is how many requests the server reads for the
// status call in the PROTOCOL_ERROR case of TestCreatePayment_sentOnceOverHTTP2.
// The number depends on the Go version.
const protocolErrorStatusRequests = 2
