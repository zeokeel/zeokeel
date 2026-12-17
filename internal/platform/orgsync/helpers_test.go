package orgsync_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/zeokeel/zeokeel/internal/outbound"
)

// fakeAPI 启动伪造的外部 API；客户端经 outbound（出站默认允许回环地址与 http，ADR-027）。
func fakeAPI(t *testing.T, h http.Handler) (*httptest.Server, *outbound.Client) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := outbound.New(outbound.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return srv, c
}
