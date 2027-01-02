package httpx

import (
	"errors"
	"io"
	"net/http"
	"time"
)

// 服务器级的连接超时（规格第 15.1 节、ADR-474）：http.Server 只设 ReadHeaderTimeout 与 IdleTimeout，
// 不设整体 ReadTimeout / WriteTimeout（会截断流式响应与大文件下载）；请求体读取由 BodyReadTimeout 按路由限制，
// 流式写出与下载在每次写出前续期写截止时间（SSE、CopyWithWriteIdle）。

// BodyReadTimeout 按路由限制请求体读取：policy 返回 idle（两次读取之间允许的最长等待，每次读取续期）与
// total（从请求开始起读取请求体的总时长上限，0 表示不限，用于上传）。idle ≤ 0 时不限制。
//
// 只处理有请求体的请求：没有请求体时 net/http 会立刻在连接上启动后台读取（检测断开），此时设读截止时间
// 会让后台读取超时并取消请求上下文。读到 EOF 或出错后不再设截止时间（net/http 随后启动后台读取并清除截止时间）。
func BodyReadTimeout(next http.Handler, policy func(*http.Request) (idle, total time.Duration)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body == nil || r.Body == http.NoBody || r.ContentLength == 0 {
			next.ServeHTTP(w, r)
			return
		}
		idle, total := policy(r)
		if idle <= 0 {
			next.ServeHTTP(w, r)
			return
		}
		b := &deadlineBody{ReadCloser: r.Body, rc: http.NewResponseController(w), idle: idle}
		if total > 0 {
			b.limit = time.Now().Add(total)
		}
		r2 := *r
		r2.Body = b
		next.ServeHTTP(w, &r2)
	})
}

type deadlineBody struct {
	io.ReadCloser
	rc    *http.ResponseController
	idle  time.Duration
	limit time.Time // 零值表示不限总时长
	done  bool
}

func (b *deadlineBody) Read(p []byte) (int, error) {
	if b.done {
		return b.ReadCloser.Read(p)
	}
	dl := time.Now().Add(b.idle)
	if !b.limit.IsZero() && dl.After(b.limit) {
		dl = b.limit
	}
	_ = b.rc.SetReadDeadline(dl)
	n, err := b.ReadCloser.Read(p)
	if err != nil {
		b.done = true
	}
	return n, err
}

// WriteIdle 包装 w：每次写出前把写截止时间设为 now + idle（与 CopyWithWriteIdle 同一规则），
// 用于交给 http.ServeContent、zip.Writer 等自行写出的场景；客户端不读数据时写出在 idle 内失败（ADR-481）。
// idle ≤ 0 时原样返回 w。
func WriteIdle(w http.ResponseWriter, idle time.Duration) http.ResponseWriter {
	if idle <= 0 {
		return w
	}
	return &idleWriter{ResponseWriter: w, rc: http.NewResponseController(w), idle: idle}
}

type idleWriter struct {
	http.ResponseWriter
	rc   *http.ResponseController
	idle time.Duration
}

func (w *idleWriter) Write(p []byte) (int, error) {
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	}
	_ = w.rc.SetWriteDeadline(time.Now().Add(w.idle))
	return w.ResponseWriter.Write(p)
}

// Unwrap 供 http.ResponseController 找到底层连接。
func (w *idleWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// CopyWithWriteIdle 把 r 分块写到 w（文件下载）：每块写出前把写截止时间设为 now + idle，客户端不读数据时
// 写出在 idle 后失败并返回错误；持续读取的慢速下载不受总时长限制。请求结束后 net/http 会清除写截止时间。
func CopyWithWriteIdle(w http.ResponseWriter, r io.Reader, idle time.Duration) (int64, error) {
	rc := http.NewResponseController(w)
	buf := make([]byte, 32<<10)
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	var total int64
	for {
		n, rerr := r.Read(buf)
		if n > 0 {
			if idle > 0 {
				_ = rc.SetWriteDeadline(time.Now().Add(idle))
			}
			m, werr := w.Write(buf[:n])
			total += int64(m)
			if werr != nil {
				return total, werr
			}
		}
		if errors.Is(rerr, io.EOF) {
			return total, nil
		}
		if rerr != nil {
			return total, rerr
		}
	}
}
