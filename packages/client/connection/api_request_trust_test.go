// Port of DSH packages/client/connection/tests/api-request-trust.host.spec.ts.

package connection

import (
	"net/http"
	"regexp"
	"testing"
)

func trustRequest(headers map[string]string) *ConnectionTrustRequest {
	h := http.Header{}
	for name, value := range headers {
		h.Set(name, value)
	}
	return &ConnectionTrustRequest{Headers: h}
}

func trusted(headers map[string]string, hosts []string, bindHost ...string) bool {
	bind := ""
	if len(bindHost) > 0 {
		bind = bindHost[0]
	}
	return IsTrustedAPIRequest(trustRequest(headers), hosts, bind, "")
}

func expectTrust(t *testing.T, got, want bool, label string) {
	t.Helper()
	if got != want {
		t.Errorf("%s: got %v, want %v", label, got, want)
	}
}

func TestTrustMarkerlessRequestsHeldToHostFence(t *testing.T) {
	expectTrust(t, trusted(map[string]string{"host": "127.0.0.1:3080"}, nil), true, "loopback")
	expectTrust(t, trusted(map[string]string{"host": "192.168.1.5:3080"}, []string{"192.168.1.5"}), true, "trusted")
	expectTrust(t, trusted(map[string]string{"host": "192.168.1.5:3080"}, nil), false, "lan")
	expectTrust(t, trusted(map[string]string{"host": "harness.example"}, nil), false, "domain")
	expectTrust(t, trusted(map[string]string{}, nil), false, "no host")
}

func TestTrustLoopbackSpellings(t *testing.T) {
	for _, host := range []string{"localhost", "localhost:3080", "127.0.0.1", "127.0.0.1:3080", "127.8.9.10:80", "[::1]", "[::1]:3080", "LOCALHOST:3080"} {
		expectTrust(t, trusted(map[string]string{"host": host, "origin": "http://" + host}, nil), true, host)
	}
}

func TestTrustBindAddress(t *testing.T) {
	for _, host := range []string{"10.1.2.3", "10.1.2.3:3080", "10.1.2.3:9999"} {
		expectTrust(t, trusted(map[string]string{"host": host}, nil, "10.1.2.3"), true, host)
	}
	expectTrust(t, trusted(map[string]string{"host": "10.1.2.4:3080"}, nil, "10.1.2.3"), false, "other ip")
	expectTrust(t, trusted(map[string]string{"host": "dsh-direct.lan:3080"}, nil, "10.1.2.3"), false, "name")
	expectTrust(t, trusted(map[string]string{"host": "10.1.2.3:3080"}, nil), false, "no bind")
	for _, host := range []string{"[fd00::1]", "[fd00::1]:3080", "[::ffff:a01:203]:3080", "[::ffff:10.1.2.3]:3080"} {
		bind := "fd00::1"
		if host[:7] == "[::ffff" {
			bind = "::ffff:10.1.2.3"
		}
		expectTrust(t, trusted(map[string]string{"host": host}, nil, bind), true, host)
	}
	expectTrust(t, trusted(map[string]string{"host": "[fd00::2]:3080"}, nil, "fd00::1"), false, "fd00::2")
	expectTrust(t, trusted(map[string]string{"host": "[fd00::1]:3080"}, nil, "fe80::1%lo"), false, "zone other")
	expectTrust(t, trusted(map[string]string{"host": "[fe80::1]:3080"}, nil, "fe80::1%lo"), true, "zone")
}

func TestTrustRefusesReboundHost(t *testing.T) {
	expectTrust(t, trusted(map[string]string{"host": "evil.example:3080", "origin": "http://evil.example:3080", "sec-fetch-site": "same-origin"}, nil), false, "rebound")
}

func TestTrustComparesOriginUnderItsScheme(t *testing.T) {
	h := []string{"harness.internal"}
	cases := []struct {
		host, origin, site string
		want               bool
	}{
		{"harness.internal:443", "https://harness.internal", "", true},
		{"harness.internal:443", "https://harness.internal:443", "", true},
		{"harness.internal", "https://harness.internal:443", "", true},
		{"harness.internal:80", "http://harness.internal", "", true},
		{"harness.internal", "https://harness.internal", "", true},
		{"harness.internal:443", "https://harness.internal:444", "", false},
		{"harness.internal:80", "https://harness.internal", "", false},
		{"harness.internal:443", "http://harness.internal", "", false},
		{"harness.internal:443", "https://evil.example", "", false},
		{"harness.internal:443", "https://harness.internal", "cross-site", false},
	}
	for _, c := range cases {
		headers := map[string]string{"host": c.host, "origin": c.origin}
		if c.site != "" {
			headers["sec-fetch-site"] = c.site
		}
		expectTrust(t, trusted(headers, h), c.want, c.host+" "+c.origin)
	}
	for _, origin := range []string{"ftp://harness.internal", "file://harness.internal", "ws://harness.internal", "null"} {
		expectTrust(t, trusted(map[string]string{"host": "harness.internal", "origin": origin}, h), false, origin)
	}
}

func TestTrustDeclaredPublicAuthority(t *testing.T) {
	headers := map[string]string{"host": "harness.internal:3080", "origin": "http://harness.internal:3080"}
	expectTrust(t, trusted(headers, []string{"harness.internal:3080"}), true, "exact")
	expectTrust(t, trusted(headers, []string{"harness.internal"}), true, "portless")
	expectTrust(t, trusted(headers, []string{"harness.internal:9999"}), false, "other port")
	expectTrust(t, trusted(headers, nil), false, "none")
}

func TestTrustWHATWGNormalization(t *testing.T) {
	expectTrust(t, trusted(map[string]string{"host": "Harness.INTERNAL:3080", "origin": "http://harness.internal:3080"}, []string{"harness.internal:3080"}), true, "case")
	expectTrust(t, trusted(map[string]string{"host": "harness.internal", "origin": "http://harness.internal"}, []string{"HARNESS.internal:80"}), true, "default port")
	expectTrust(t, trusted(map[string]string{"host": "harness.internal", "origin": "http://harness.internal"}, []string{"bad entry", "harness.internal"}), true, "bad first")
	expectTrust(t, trusted(map[string]string{"host": "harness.internal", "origin": "http://harness.internal"}, []string{"bad entry"}), false, "bad only")
}

func TestTrustRefusesCrossOriginMarkersOnLoopback(t *testing.T) {
	expectTrust(t, trusted(map[string]string{"host": "127.0.0.1:3080", "origin": "http://evil.example"}, nil), false, "origin")
	expectTrust(t, trusted(map[string]string{"host": "127.0.0.1:3080", "sec-fetch-site": "cross-site"}, nil), false, "site")
	expectTrust(t, trusted(map[string]string{"host": "127.0.0.1:3080", "origin": "null"}, nil), false, "null")
}

func TestTrustAcceptsSameOrigin(t *testing.T) {
	expectTrust(t, trusted(map[string]string{"host": "localhost:3080", "origin": "http://localhost:3080", "sec-fetch-site": "same-origin"}, nil), true, "origin")
	expectTrust(t, trusted(map[string]string{"host": "localhost:3080", "sec-fetch-site": "same-origin"}, nil), true, "no origin")
}

// DSH "reads Fetch Headers while preserving absent browser markers": Go reads
// http.Header in every case; the case is covered by the tests above.

func TestAssertTrustedAuthority(t *testing.T) {
	for _, entry := range []string{"harness.internal", "harness.internal:3080", "HARNESS.internal:80", "10.0.0.9", "[::1]:3080"} {
		if err := AssertTrustedAuthority(entry); err != nil {
			t.Errorf("%q: %v", entry, err)
		}
	}
	pattern := regexp.MustCompile(`not a bare host\[:port\] authority`)
	for _, entry := range []string{
		"harness.internal/path", "harness.internal/", "user@harness.internal", "harness.internal?x", "harness.internal#f", `harness.internal\path`, "bad entry", "",
		"harness.internal:3080 ", " harness.internal", "harness.internal:30\t80",
		"harness.internal:", "[::1]:", "harness.internal:0080", "0x7f.0.0.1", "[0:0:0:0:0:0:0:1]",
	} {
		err := AssertTrustedAuthority(entry)
		if err == nil || !pattern.MatchString(err.Error()) {
			t.Errorf("%q: %v", entry, err)
		}
	}
	if err := AssertTrustedAuthority("a b"); err == nil || err.Error() != `client-connection: trustedHosts entry "a b" is not a bare host[:port] authority` {
		t.Errorf("message %v", err)
	}
}

func TestTrustWhitespaceNeverBroadensExactPort(t *testing.T) {
	h := []string{"harness.internal:3080 "}
	expectTrust(t, trusted(map[string]string{"host": "harness.internal:9999", "origin": "http://harness.internal:9999"}, h), false, "9999")
	expectTrust(t, trusted(map[string]string{"host": "harness.internal:3080", "origin": "http://harness.internal:3080"}, h), true, "3080")
}

func TestTrustRefusesMalformedAuthorities(t *testing.T) {
	site := "same-origin"
	expectTrust(t, trusted(map[string]string{"sec-fetch-site": site}, nil), false, "absent")
	for _, host := range []string{"", "bad host", "127.0.0.999", "128.0.0.1"} {
		h := http.Header{}
		h["Host"] = []string{host}
		h.Set("sec-fetch-site", site)
		expectTrust(t, IsTrustedAPIRequest(&ConnectionTrustRequest{Headers: h}, nil, "", ""), false, host)
	}
}
