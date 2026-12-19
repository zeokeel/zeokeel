package platform

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 工作区文件下载与预览的空闲写超时（ADR-481，补 ADR-474 遗留）：客户端不读数据时处理器在超时内返回，不挂住协程。
func TestWorkspaceDownloadWriteIdle(t *testing.T) {
	root := wsTempDir(t)
	// 稀疏大文件：远超套接字缓冲
	p := filepath.Join(root, "big.mp4") // 打包时不压缩
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(512 << 20); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	old := workspaceDownloadWriteIdle
	workspaceDownloadWriteIdle = 200 * time.Millisecond
	t.Cleanup(func() { workspaceDownloadWriteIdle = old })

	cases := map[string]func(w http.ResponseWriter, r *http.Request){
		"下载": func(w http.ResponseWriter, r *http.Request) { serveWorkspaceFile(w, r, root, "big.mp4") },
		"预览": func(w http.ResponseWriter, r *http.Request) {
			serveWorkspaceInline(w, r, root, &workspaceTokenClaims{Kind: workspaceTokenView, Path: "big.mp4"})
		},
		"打包": func(w http.ResponseWriter, r *http.Request) {
			_ = writeWorkspaceZip(r.Context(), httpWriteIdle(w), root, []zipEntry{{Rel: "big.mp4", ZipName: "big.mp4"}})
		},
	}
	for name, h := range cases {
		t.Run(name, func(t *testing.T) {
			done := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer close(done)
				h(w, r)
			}))
			defer srv.Close()
			c, err := net.Dial("tcp", srv.Listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			fmt.Fprintf(c, "GET /x HTTP/1.1\r\nHost: x\r\n\r\n")
			select {
			case <-done:
			case <-time.After(15 * time.Second):
				t.Fatal("客户端不读数据时下载挂住")
			}
		})
	}
}
