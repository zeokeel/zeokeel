// Port of DSH packages/web/web-fetch-http/src/transport-failure.ts.
//
// Classification of fetch transport failures: maps the system error code
// found in a rejection's cause chain to a stable WebError code and a short
// model-visible summary, and keeps a bounded technical detail.
//
// Go adaptation: undici's `TypeError: fetch failed` is net/http's *url.Error;
// Node's `code`-bearing system errors are recognized from Go's typed network
// errors (systemCodeOf), or from any error exposing `ErrorCode() string`.

package webfetchhttp

import (
	"bytes"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"os"
	"strconv"
	"syscall"
	"time"
)

// TransportFailure is a classified transport failure.
type TransportFailure struct {
	// Code is the stable WebError code of the failure class.
	Code string
	// Message is model-visible text: the class summary, the system code when
	// known, and the bounded detail.
	Message string
}

type failureClass struct {
	code        string
	summary     string
	systemCodes []string
}

// unreachable is the class a dual-stack connection attempt yields when its
// address family has no route.
var unreachable = &failureClass{
	code:        "WEB_FETCH_NETWORK_UNREACHABLE",
	summary:     "the network or host is unreachable",
	systemCodes: []string{"ENETUNREACH", "EHOSTUNREACH", "ENETDOWN", "EHOSTDOWN"},
}

var failureClasses = []*failureClass{
	{
		code:        "WEB_FETCH_DNS_FAILED",
		summary:     "could not resolve the host name",
		systemCodes: []string{"ENOTFOUND", "EAI_AGAIN", "EAI_FAIL", "EAI_NONAME", "EAI_NODATA"},
	},
	{code: "WEB_FETCH_CONNECTION_REFUSED", summary: "the server refused the connection", systemCodes: []string{"ECONNREFUSED"}},
	{code: "WEB_FETCH_CONNECTION_TIMEOUT", summary: "the connection timed out", systemCodes: []string{"ETIMEDOUT", "UND_ERR_CONNECT_TIMEOUT"}},
	{
		code:    "WEB_FETCH_CERTIFICATE_INVALID",
		summary: "the server certificate could not be verified",
		systemCodes: []string{
			"CERT_HAS_EXPIRED", "CERT_NOT_YET_VALID", "CERT_REVOKED", "CERT_UNTRUSTED", "CERT_REJECTED",
			"CERT_SIGNATURE_FAILURE", "DEPTH_ZERO_SELF_SIGNED_CERT", "SELF_SIGNED_CERT_IN_CHAIN",
			"UNABLE_TO_GET_ISSUER_CERT", "UNABLE_TO_GET_ISSUER_CERT_LOCALLY", "UNABLE_TO_VERIFY_LEAF_SIGNATURE",
			"UNABLE_TO_DECRYPT_CERT_SIGNATURE", "CERT_CHAIN_TOO_LONG", "INVALID_CA", "HOSTNAME_MISMATCH",
			"ERR_TLS_CERT_ALTNAME_INVALID",
		},
	},
	{
		code:        "WEB_FETCH_CONNECTION_INTERRUPTED",
		summary:     "the connection was interrupted",
		systemCodes: []string{"ECONNRESET", "ECONNABORTED", "EPIPE", "UND_ERR_SOCKET"},
	},
	unreachable,
}

// unclassified is the code and summary of a failure whose system code is
// missing, mixed, or unrecognized.
var unclassified = &failureClass{code: "WEB_FETCH_NETWORK_ERROR", summary: "the network request failed"}

const (
	// maxCauseHops: cause hops followed below a transport rejection.
	maxCauseHops = 4
	// maxAttempts: aggregate members named in a transport failure; the rest are counted.
	maxAttempts = 4
	// maxDetailChars: characters of the technical detail kept in the message.
	maxDetailChars = 500
)

// ClassifyTransportFailure classifies a transport rejection. A failure is
// classified only when its code, or every attempt's code, belongs to one
// class; an unreachable attempt beside attempts of one other class takes that
// other class. A Go aggregate is an error with `Unwrap() []error`.
func ClassifyTransportFailure(err error) TransportFailure {
	innermost := innermostCause(err)
	members, aggregate := aggregateMembers(innermost)
	attempts := []error{innermost}
	if aggregate {
		attempts = make([]error, len(members))
		for i, member := range members {
			attempts[i] = innermostCause(member)
		}
	}
	systemCodes := make([]string, len(attempts))
	classes := map[*failureClass]bool{}
	distinct := map[string]bool{}
	for i, attempt := range attempts {
		systemCodes[i] = systemCodeOf(attempt)
		distinct[systemCodes[i]] = true
		classes[classOf(systemCodes[i])] = true
	}
	if len(classes) == 2 {
		delete(classes, unreachable)
	}
	failure := unclassified
	if len(classes) == 1 {
		for class := range classes {
			if class != nil {
				failure = class
			}
		}
	}
	systemCode := ""
	if len(distinct) == 1 {
		systemCode = systemCodes[0]
	}
	var detail string
	if aggregate {
		detail = attemptsDetail(attempts, err)
	} else {
		detail = messageOf(innermost, err)
	}
	message := failure.summary
	if systemCode != "" {
		message += " (" + systemCode + ")"
	}
	return TransportFailure{Code: failure.code, Message: message + ": " + bounded(detail)}
}

func classOf(code string) *failureClass {
	if code == "" {
		return nil
	}
	for _, class := range failureClasses {
		for _, candidate := range class.systemCodes {
			if candidate == code {
				return class
			}
		}
	}
	return nil
}

func aggregateMembers(err error) ([]error, bool) {
	multi, ok := err.(interface{ Unwrap() []error })
	if !ok {
		return nil, false
	}
	members := multi.Unwrap()
	return members, len(members) > 0
}

// innermostCause follows Unwrap up to the hop cap, stopping at the first
// error that carries a system code (Go errors keep unwrapping below the
// system error Node would report) or at an aggregate.
func innermostCause(err error) error {
	current := err
	for hop := 0; hop < maxCauseHops && current != nil; hop++ {
		if systemCodeOf(current) != "" {
			break
		}
		if _, ok := current.(interface{ Unwrap() []error }); ok {
			break
		}
		next := errors.Unwrap(current)
		if next == nil {
			break
		}
		current = next
	}
	return current
}

// systemCodeOf is the Node/undici system code of err itself ("" when none).
func systemCodeOf(err error) string {
	if err == nil {
		return ""
	}
	if coded, ok := err.(interface{ ErrorCode() string }); ok {
		return coded.ErrorCode()
	}
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		// undici: `SocketError: other side closed`.
		return "UND_ERR_SOCKET"
	}
	switch e := err.(type) {
	case *net.DNSError:
		return dnsCode(e)
	case syscall.Errno:
		return errnoName(e)
	case *net.OpError:
		var dns *net.DNSError
		if errors.As(e.Err, &dns) {
			return dnsCode(dns)
		}
		if code := certificateCode(e.Err); code != "" {
			return code
		}
		var errno syscall.Errno
		if errors.As(e.Err, &errno) {
			if name := errnoName(errno); name != "" {
				return name
			}
		}
		if errors.Is(e.Err, os.ErrDeadlineExceeded) || e.Timeout() {
			if e.Op == "dial" {
				return "UND_ERR_CONNECT_TIMEOUT"
			}
			return "ETIMEDOUT"
		}
		return ""
	}
	return certificateCode(err)
}

func dnsCode(e *net.DNSError) string {
	switch {
	case e.IsNotFound:
		return "ENOTFOUND"
	case e.IsTimeout, e.IsTemporary:
		return "EAI_AGAIN"
	}
	return "EAI_FAIL"
}

// certificateCode maps Go's x509 verification failures to OpenSSL codes.
func certificateCode(err error) string {
	var hostname x509.HostnameError
	if errors.As(err, &hostname) {
		return "ERR_TLS_CERT_ALTNAME_INVALID"
	}
	var authority x509.UnknownAuthorityError
	if errors.As(err, &authority) {
		if authority.Cert != nil && bytes.Equal(authority.Cert.RawIssuer, authority.Cert.RawSubject) {
			return "DEPTH_ZERO_SELF_SIGNED_CERT"
		}
		return "UNABLE_TO_GET_ISSUER_CERT_LOCALLY"
	}
	var invalid x509.CertificateInvalidError
	if errors.As(err, &invalid) {
		if invalid.Reason == x509.Expired {
			if invalid.Cert != nil && time.Now().Before(invalid.Cert.NotBefore) {
				return "CERT_NOT_YET_VALID"
			}
			return "CERT_HAS_EXPIRED"
		}
		return "CERT_REJECTED"
	}
	return ""
}

var errnoNames = map[syscall.Errno]string{
	syscall.ECONNREFUSED: "ECONNREFUSED",
	syscall.ECONNRESET:   "ECONNRESET",
	syscall.ECONNABORTED: "ECONNABORTED",
	syscall.EPIPE:        "EPIPE",
	syscall.ETIMEDOUT:    "ETIMEDOUT",
	syscall.ENETUNREACH:  "ENETUNREACH",
	syscall.EHOSTUNREACH: "EHOSTUNREACH",
	syscall.ENETDOWN:     "ENETDOWN",
	syscall.EHOSTDOWN:    "EHOSTDOWN",
}

func errnoName(errno syscall.Errno) string {
	for known, name := range errnoNames {
		if errno == known || errors.Is(errno, known) {
			return name
		}
	}
	return ""
}

// attemptsDetail names at most maxAttempts attempts and counts the rest.
func attemptsDetail(attempts []error, fallback error) string {
	named := attempts
	if len(named) > maxAttempts {
		named = named[:maxAttempts]
	}
	detail := ""
	for i, attempt := range named {
		if i > 0 {
			detail += "; "
		}
		detail += messageOf(attempt, fallback)
	}
	if rest := len(attempts) - len(named); rest > 0 {
		detail += "; " + strconv.Itoa(rest) + " more"
	}
	return detail
}

// messageOf is an error's message, or the rejection's text when the message
// is empty. A closed socket reads as undici's "other side closed".
func messageOf(err, fallback error) string {
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		return "other side closed"
	}
	message := ""
	if err != nil {
		message = err.Error()
	}
	if message == "" && fallback != nil {
		return fallback.Error()
	}
	return message
}

// bounded cuts a detail to maxDetailChars characters.
func bounded(detail string) string {
	runes := []rune(detail)
	if len(runes) > maxDetailChars {
		return string(runes[:maxDetailChars]) + "…"
	}
	return detail
}
