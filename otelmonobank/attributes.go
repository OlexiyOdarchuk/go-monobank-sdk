package otelmonobank

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"
)

// Values of error.type for a request without an answer; the godoc of
// [WithTracer] lists them. They are a closed set: the type or the text of an
// error may come from an HTTPDoer of the application.
const (
	errTimeout    = "timeout"
	errDNS        = "dns_error"
	errTLS        = "tls_error"
	errConnection = "connection_error"
)

// resendKey is the key under which the root module puts the number of a repeat
// (an int, from 1) into the context of its request. The root module has the
// same key: an unnamed struct type with an exported field is one type in both,
// so this module still builds with released versions of it, which put none.
var resendKey any = struct{ MonobankResendCount struct{} }{}

// requestAttributes describes r, whose path has the route template tmpl, and
// returns the name of its span.
func requestAttributes(r *http.Request, tmpl string) (name string, attrs []attribute.KeyValue) {
	method, attrs := methodAttributes(r.Method)
	attrs = append(attrs, serverAttributes(r)...)
	attrs = append(attrs, semconv.URLFull(redactedURL(r.URL, tmpl)), semconv.URLTemplate(tmpl))
	if n, ok := r.Context().Value(resendKey).(int); ok && n > 0 {
		attrs = append(attrs, semconv.HTTPRequestResendCount(n))
	}

	return method + " " + tmpl, attrs
}

// methodAttributes returns the attributes of a method and what the name of a
// span says for it. The known methods are those of the convention.
func methodAttributes(method string) (name string, attrs []attribute.KeyValue) {
	switch method {
	case "":
		method = http.MethodGet // as net/http sends it
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch,
		http.MethodDelete, http.MethodConnect, http.MethodOptions, http.MethodTrace, "QUERY":
	default:
		return "HTTP", []attribute.KeyValue{semconv.HTTPRequestMethodOther, semconv.HTTPRequestMethodOriginal(method)}
	}

	return method, []attribute.KeyValue{semconv.HTTPRequestMethodKey.String(method)}
}

// serverAttributes takes the address and the port from the Host header, as the
// convention does: that is the host of the URL unless a hook has set another.
func serverAttributes(r *http.Request) []attribute.KeyValue {
	host := url.URL{Host: r.Host}
	if r.Host == "" {
		host.Host = r.URL.Host
	}
	attrs := []attribute.KeyValue{semconv.ServerAddress(host.Hostname())}
	port, err := strconv.Atoi(host.Port())
	switch {
	case err == nil:
	case r.URL.Scheme == "https":
		port = 443
	case r.URL.Scheme == "http":
		port = 80
	default:
		return attrs
	}

	return append(attrs, semconv.ServerPort(port))
}

// redactedURL is u for url.full: no user info and no query, and the word of the
// convention for each value that tmpl, the route template of u, leaves out.
// Unlike the template it is a valid URL.
func redactedURL(u *url.URL, tmpl string) string {
	segs := strings.Split(tmpl, "/")
	for i, s := range segs {
		if strings.HasPrefix(s, "{") {
			segs[i] = "REDACTED"
		}
	}

	return u.Scheme + "://" + u.Host + strings.Join(segs, "/")
}

// cancelled reports whether err is the end of ctx, the context of the caller,
// by a cancellation and not by a deadline. net/http returns its cause.
func cancelled(ctx context.Context, err error) (yes bool) {
	defer func() {
		if recover() != nil {
			yes = false
		}
	}()

	return errors.Is(ctx.Err(), context.Canceled) &&
		(errors.Is(err, context.Canceled) || errors.Is(err, context.Cause(ctx)))
}

// errorType is the error.type of err. The chain may hold a typed nil, whose
// methods panic.
func errorType(err error) (kind attribute.KeyValue) {
	defer func() {
		if recover() != nil {
			kind = semconv.ErrorTypeOther
		}
	}()
	var (
		timeout interface{ Timeout() bool }
		dns     *net.DNSError
		cert    *tls.CertificateVerificationError
		record  tls.RecordHeaderError
		op      *net.OpError
	)
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timeout) && timeout.Timeout():
		return semconv.ErrorTypeKey.String(errTimeout)
	case errors.As(err, &dns):
		return semconv.ErrorTypeKey.String(errDNS)
	case errors.As(err, &cert), errors.As(err, &record):
		return semconv.ErrorTypeKey.String(errTLS)
	case errors.As(err, &op):
		// crypto/tls gives an alert as an OpError with one of these two.
		if op.Op == "remote error" || op.Op == "local error" {
			return semconv.ErrorTypeKey.String(errTLS)
		}

		return semconv.ErrorTypeKey.String(errConnection)
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return semconv.ErrorTypeKey.String(errConnection)
	default:
		return semconv.ErrorTypeOther
	}
}
