package botweb

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// 网页嵌入的 SSE：客户端不读数据时，event 必须在写超时内返回错误，之后的写出立即返回（ADR-474）。
func TestSSEWriterSlowClientTimesOut(t *testing.T) {
	if sseWriteTimeout != 30*time.Second {
		t.Fatalf("sseWriteTimeout = %v，规格为 30s", sseWriteTimeout)
	}
	type outcome struct{ err, after error }
	done := make(chan outcome, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sw := newSSEWriter(w)
		sw.writeTimeout = 200 * time.Millisecond
		sw.start(context.Background())
		defer sw.stop()
		text := strings.Repeat("x", 64<<10)
		var err error
		for i := 0; i < 100000 && err == nil; i++ {
			err = sw.event("delta", map[string]string{"text": text})
		}
		done <- outcome{err: err, after: sw.event("delta", map[string]string{"text": "y"})}
	}))
	defer srv.Close()
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "GET /x HTTP/1.1\r\nHost: x\r\n\r\n")
	if _, err := bufio.NewReaderSize(conn, 1024).ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	select {
	case o := <-done:
		if o.err == nil {
			t.Fatal("慢客户端不读数据时 event 应返回错误")
		}
		if !errors.Is(o.after, errSSEClosed) {
			t.Fatalf("超时后再次写出应返回流已结束，得到 %v", o.after)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("event 在慢客户端上挂住，未按写超时返回")
	}
}
