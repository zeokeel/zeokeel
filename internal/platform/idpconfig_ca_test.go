package platform

import (
	"crypto/x509"
	"encoding/pem"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 身份源的 caCert（ADR-550）：为空时沿用原有证书池；非空时必须是 PEM 证书，校验时在系统根证书之外追加。
func TestIdPCACert(t *testing.T) {
	srv := httptest.NewTLSServer(nil)
	defer srv.Close()
	caPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))

	o := OIDCConfig{Issuer: "https://idp.example.com", ClientID: "c", CACert: "随便写的"}
	assert.ErrorContains(t, o.Validate(), "caCert")
	o.CACert = caPEM
	assert.NoError(t, o.Validate())

	l := LDAPConfig{URL: "ldaps://dc.example.com", BaseDN: "dc=example,dc=com", CACert: "-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----"}
	assert.ErrorContains(t, l.Validate(), "caCert")

	base := x509.NewCertPool()
	l.CACert = ""
	got, err := l.TrustedRoots(base)
	require.NoError(t, err)
	assert.Same(t, base, got, "没有 caCert 时沿用原证书池")

	l.CACert = caPEM
	got, err = l.TrustedRoots(nil)
	require.NoError(t, err)
	_, err = srv.Certificate().Verify(x509.VerifyOptions{Roots: got})
	assert.NoError(t, err, "追加的 CA 应被信任")
}
