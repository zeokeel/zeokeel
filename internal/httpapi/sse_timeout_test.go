package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSSEWriteTimeoutDefault(t *testing.T) {
	if DefaultSSEWriteTimeout != 30*time.Second {
		t.Fatalf("DefaultSSEWriteTimeout = %v，规格为 30s", DefaultSSEWriteTimeout)
	}
}

// 客户端连上后不读数据：内核缓冲写满后 Emit 必须在写超时内返回错误，之后的 Emit 立即返回已结束。
func TestSSEEmitSlowClientTimesOut(t *testing.T) {
	type outcome struct {
		err, after error
		took       time.Duration
	}
	done := make(chan outcome, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sink := newSSESink(r.Context(), w, time.Hour, slog.Default())
		sink.writeTimeout = 200 * time.Millisecond
		payload, _ := json.Marshal(strings.Repeat("x", 64<<10))
		start := time.Now()
		var err error
		for i := 0; i < 100000 && err == nil; i++ {
			err = sink.Emit(r.Context(), "delta", payload)
		}
		took := time.Since(start)
		done <- outcome{err: err, after: sink.Emit(r.Context(), "delta", payload), took: took}
	}))
	defer srv.Close()

	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetReadBuffer(4 << 10)
	}
	fmt.Fprintf(conn, "POST /x HTTP/1.1\r\nHost: x\r\nContent-Length: 0\r\n\r\n")
	// 只读到响应头，之后不再读取
	br := bufio.NewReaderSize(conn, 1024)
	if _, err := br.ReadString('\n'); err != nil {
		t.Fatal(err)
	}

	select {
	case o := <-done:
		if o.err == nil {
			t.Fatal("慢客户端不读数据时 Emit 应返回错误")
		}
		if !errors.Is(o.after, errStreamClosed) {
			t.Fatalf("超时后再次 Emit 应返回流已结束，得到 %v", o.after)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Emit 在慢客户端上挂住，未按写超时返回")
	}
}

// 正常读取的客户端：多次写出之间的间隔超过写超时也不应失败（截止时间按每次写出续期）。
func TestSSEWriteDeadlineRenewedPerWrite(t *testing.T) {
	errc := make(chan error, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sink := newSSESink(r.Context(), w, time.Hour, slog.Default())
		sink.writeTimeout = 100 * time.Millisecond
		var err error
		for i := 0; i < 3 && err == nil; i++ {
			err = sink.Emit(r.Context(), "tick", json.RawMessage(`{}`))
			time.Sleep(150 * time.Millisecond)
		}
		sink.finish(sseEventResult, []byte(`{}`))
		errc <- err
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	sc := bufio.NewScanner(resp.Body)
	n := 0
	for sc.Scan() {
		if strings.HasPrefix(sc.Text(), "event: ") {
			n++
		}
	}
	if err := <-errc; err != nil {
		t.Fatalf("正常客户端写出失败: %v", err)
	}
	if n != 4 {
		t.Fatalf("收到 %d 个事件，期望 4", n)
	}
}
