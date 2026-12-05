// Port of the @opentelemetry/otlp-exporter-base 0.222.0 shared environment
// configuration DSH merges in logTransportOptions
// (`getSharedConfigurationFromEnvironment('LOGS')`, read when an exporter is
// created). Only timeout and compression come from the environment; the
// endpoint, headers and TLS identity never do, so nothing is sent without
// an explicit collector URL.

package otel

import (
	"math"
	"os"
	"strconv"
	"strings"
	"time"
)

// lookupEnv is the environment seam (tests replace it).
var lookupEnv = os.LookupEnv

// stringFromEnv is core getStringFromEnv: unset, empty, or whitespace-only
// values are absent; others are returned untrimmed.
func stringFromEnv(key string) (string, bool) {
	raw, ok := lookupEnv(key)
	if !ok || strings.TrimFunc(raw, isJSWhitespace) == "" {
		return "", false
	}
	return raw, true
}

// numberFromEnv is core getNumberFromEnv: JS Number(raw); NaN is absent.
func numberFromEnv(key string) (float64, bool) {
	raw, ok := stringFromEnv(key)
	if !ok {
		return 0, false
	}
	value := jsNumber(raw)
	if math.IsNaN(value) {
		return 0, false
	}
	return value, true
}

// timeoutFromEnv: the signal-specific variable wins, then the generic one;
// each must be finite and > 0 (otherwise ignored, as after diag.warn).
func timeoutFromEnv() (float64, bool) {
	for _, key := range []string{"OTEL_EXPORTER_OTLP_LOGS_TIMEOUT", "OTEL_EXPORTER_OTLP_TIMEOUT"} {
		if value, ok := numberFromEnv(key); ok && !math.IsInf(value, 0) && value > 0 {
			return value, true
		}
	}
	return 0, false
}

// compressionFromEnv: trimmed `none` | `gzip`; the signal-specific
// variable wins, an invalid value is ignored.
func compressionFromEnv() (string, bool) {
	for _, key := range []string{"OTEL_EXPORTER_OTLP_LOGS_COMPRESSION", "OTEL_EXPORTER_OTLP_COMPRESSION"} {
		raw, ok := stringFromEnv(key)
		if !ok {
			continue
		}
		if value := strings.TrimFunc(raw, isJSWhitespace); value == "none" || value == "gzip" {
			return value, true
		}
	}
	return "", false
}

// sharedTimeout resolves mergeOtlpSharedConfigurationWithDefaults'
// timeoutMillis: explicit option, then environment, then 10000 ms.
func sharedTimeout(explicitMillis int) time.Duration {
	if explicitMillis > 0 {
		return time.Duration(explicitMillis) * time.Millisecond
	}
	if value, ok := timeoutFromEnv(); ok {
		return time.Duration(value * float64(time.Millisecond))
	}
	return 10000 * time.Millisecond
}

// sharedCompression resolves compression: explicit option, then
// environment, then `none`.
func sharedCompression(explicit string) string {
	if explicit != "" {
		return explicit
	}
	if value, ok := compressionFromEnv(); ok {
		return value
	}
	return "none"
}

// jsNumber is ECMAScript StringToNumber for the forms an environment value
// takes: trimmed decimal literals (no `_`, no Go-only `inf`/`nan` spellings),
// ±Infinity, and unsigned 0x/0o/0b integers; anything else is NaN.
func jsNumber(raw string) float64 {
	s := strings.TrimFunc(raw, isJSWhitespace)
	if s == "" {
		return 0
	}
	if len(s) > 2 && s[0] == '0' {
		base := 0
		switch s[1] {
		case 'x', 'X':
			base = 16
		case 'o', 'O':
			base = 8
		case 'b', 'B':
			base = 2
		}
		if base != 0 {
			value := 0.0
			for _, r := range s[2:] {
				digit, err := strconv.ParseUint(string(r), base, 8)
				if err != nil {
					return math.NaN()
				}
				value = value*float64(base) + float64(digit)
			}
			return value
		}
	}
	body := strings.TrimLeft(s, "+-")
	if len(s)-len(body) > 1 {
		return math.NaN()
	}
	if body == "Infinity" {
		if s[0] == '-' {
			return math.Inf(-1)
		}
		return math.Inf(1)
	}
	for _, r := range body {
		if !(r >= '0' && r <= '9' || r == '.' || r == 'e' || r == 'E' || r == '+' || r == '-') {
			return math.NaN()
		}
	}
	value, err := strconv.ParseFloat(s, 64)
	if err != nil {
		if numErr, ok := err.(*strconv.NumError); ok && numErr.Err == strconv.ErrRange {
			return value
		}
		return math.NaN()
	}
	return value
}

// isJSWhitespace is ECMAScript WhiteSpace plus LineTerminator.
func isJSWhitespace(r rune) bool {
	switch r {
	case 0x09, 0x0A, 0x0B, 0x0C, 0x0D, 0x20, 0xA0, 0x1680, 0x2028, 0x2029, 0x202F, 0x205F, 0x3000, 0xFEFF:
		return true
	}
	return r >= 0x2000 && r <= 0x200A
}
