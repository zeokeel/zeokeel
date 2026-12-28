package outbound

import (
	"context"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 企业内部 CA 签发证书的上游（如内网 Keycloak）：默认客户端不信任；WithExtraRootCAs 追加该 CA 后可以访问，
// 且原客户端不受影响（ADR-550）。
func TestWithExtraRootCAs(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok")) }))
	t.Cleanup(srv.Close)
	base, err := New(Options{})
	require.NoError(t, err)
	get := func(c *Client) error {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
		resp, err := c.Do(context.Background(), req)
		if err == nil {
			_ = resp.Body.Close()
		}
		return err
	}
	require.Error(t, get(base), "未追加 CA 时应校验失败")

	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	c, err := base.WithExtraRootCAs(caPEM)
	require.NoError(t, err)
	assert.NoError(t, get(c))
	assert.Error(t, get(base), "原客户端不受影响")

	same, err := base.WithExtraRootCAs(nil)
	require.NoError(t, err)
	assert.Same(t, base, same, "没有追加证书时返回原客户端")

	_, err = base.WithExtraRootCAs([]byte("不是证书"))
	assert.ErrorContains(t, err, "证书")
}
