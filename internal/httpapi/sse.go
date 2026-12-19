package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/run"
)

// SSE 模式（规格第 10.11 节）：请求头 Accept 含 text/event-stream 时，/api/call 把 sseSink 放入上下文；
// 能力输出的增量事件以 `event: <name>` 写出，最后以 `event: result`（结果值）或 `event: error`（统一错误结构）结束。
// 在第一个事件之前就结束的调用（参数错误、未配置、幂等重放等）按普通 JSON 响应返回。

// 由适配器写出的结束事件，能力不得使用。
const (
	sseEventResult = "result"
	sseEventError  = "error"
)

var sseEventNameRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

func wantsSSE(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept"), ",") {
		mt, _, _ := strings.Cut(strings.TrimSpace(part), ";")
		if strings.EqualFold(strings.TrimSpace(mt), "text/event-stream") {
			return true
		}
	}
	return false
}

// DefaultSSEHeartbeat 是流式响应的默认心跳间隔：流开始后每隔该时间写一个注释行 ": ping"，
// 避免长时间没有事件（例如工具调用较慢）时被代理或负载均衡断开。
const DefaultSSEHeartbeat = 15 * time.Second

// DefaultSSEWriteTimeout 是流式响应单次写出（事件或心跳）的写超时：慢客户端不读数据时，写出在该时间后失败并关闭流，
// 生产方的 Emit 返回错误，不会无限期挂住（ADR-474）。
const DefaultSSEWriteTimeout = 30 * time.Second

// sseSink 实现 contract.StreamSink：第一个事件时写出响应头（200）并开始心跳，之后逐个事件写出并 flush。并发安全。
type sseSink struct {
	mu        sync.Mutex
	ctx       context.Context
	w         http.ResponseWriter
	rc        *http.ResponseController
	heartbeat time.Duration
	// writeTimeout 是单次写出的写超时，默认 DefaultSSEWriteTimeout（测试可改小）。
	writeTimeout time.Duration
	log          *slog.Logger
	stop         context.CancelFunc
	started      bool
	closed       bool
}

var errStreamClosed = errors.New("流式响应已结束")

func newSSESink(ctx context.Context, w http.ResponseWriter, heartbeat time.Duration, log *slog.Logger) *sseSink {
	return &sseSink{ctx: ctx, w: w, rc: http.NewResponseController(w), heartbeat: heartbeat,
		writeTimeout: DefaultSSEWriteTimeout, log: log}
}

// beat 定期写心跳，直到流结束或请求取消。
func (s *sseSink) beat(ctx context.Context) error {
	t := time.NewTicker(s.heartbeat)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return nil
		}
		s.extendDeadlineLocked()
		_, err := io.WriteString(s.w, ": ping\n\n")
		if err == nil {
			err = s.rc.Flush()
		}
		if err != nil {
			s.abortLocked() // 客户端已断开或写超时：关闭流，之后的 Emit 返回错误
		}
		s.mu.Unlock()
		if err != nil {
			return nil
		}
	}
}

// Start 实现 contract.StreamStarter：立即写响应头并启动心跳（即使还没有任何事件）。
func (s *sseSink) Start(_ context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errStreamClosed
	}
	s.startLocked()
	s.extendDeadlineLocked()
	if err := s.rc.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
		s.abortLocked()
		return fmt.Errorf("启动流式响应: %w", err)
	}
	return nil
}

// startLocked 在尚未开始时写响应头并启动心跳；调用方须持有 s.mu。
func (s *sseSink) startLocked() {
	if s.started {
		return
	}
	s.started = true
	h := s.w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	s.w.WriteHeader(http.StatusOK)
	var hb context.Context
	hb, s.stop = context.WithCancel(s.ctx)
	run.Go(hb, "sse-heartbeat", s.beat, func(name string, err error) {
		s.log.Error("SSE 心跳失败", "error", err)
	})
}

// Emit 实现 contract.StreamSink。
func (s *sseSink) Emit(_ context.Context, event string, data json.RawMessage) error {
	if !sseEventNameRe.MatchString(event) || event == sseEventResult || event == sseEventError {
		return fmt.Errorf("非法的流式事件名 %q", event)
	}
	return s.write("", event, data)
}

// EmitWithID 实现 contract.StreamIDSink：在 event 行前写 `id: <id>`（ADR-326）。
func (s *sseSink) EmitWithID(_ context.Context, id, event string, data json.RawMessage) error {
	if !sseEventNameRe.MatchString(event) || event == sseEventResult || event == sseEventError {
		return fmt.Errorf("非法的流式事件名 %q", event)
	}
	if strings.ContainsAny(id, "\r\n\x00") {
		return fmt.Errorf("非法的流式事件 ID %q", id)
	}
	return s.write(id, event, data)
}

func (s *sseSink) write(id, event string, data []byte) error {
	var buf bytes.Buffer
	if err := json.Compact(&buf, data); err != nil {
		return fmt.Errorf("流式事件 %s 的数据不是合法 JSON: %w", event, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errStreamClosed
	}
	s.startLocked()
	s.extendDeadlineLocked()
	if err := s.writeEventLocked(id, event, buf.Bytes()); err != nil {
		s.abortLocked()
		return fmt.Errorf("写出流式事件: %w", err)
	}
	return nil
}

func (s *sseSink) writeEventLocked(id, event string, data []byte) error {
	if id != "" {
		if _, err := fmt.Fprintf(s.w, "id: %s\n", id); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(s.w, "event: %s\ndata: %s\n\n", event, data); err != nil {
		return err
	}
	if err := s.rc.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	return nil
}

// extendDeadlineLocked 在每次写出前把连接写截止时间设为 now + writeTimeout（ADR-474）：慢客户端不读数据时写出按时失败，
// 而不是无限期阻塞持锁的写出与生产方。请求结束后 net/http 会清除写截止时间，不影响连接复用。调用方须持有 s.mu。
func (s *sseSink) extendDeadlineLocked() {
	if s.writeTimeout > 0 {
		_ = s.rc.SetWriteDeadline(time.Now().Add(s.writeTimeout))
	}
}

// abortLocked 在写出失败（断开或写超时）后关闭流：停止心跳，之后的 Emit 返回 errStreamClosed。调用方须持有 s.mu。
func (s *sseSink) abortLocked() {
	s.closed = true
	if s.stop != nil {
		s.stop()
	}
}

// finish 结束流：已开始时写出结束事件并返回 true；尚未开始时返回 false（调用方按普通 JSON 响应）。
// 之后的 Emit 返回错误。
func (s *sseSink) finish(event string, data []byte) bool {
	s.mu.Lock()
	started := s.started
	s.mu.Unlock()
	if started {
		_ = s.write("", event, data)
	}
	s.mu.Lock()
	s.closed = true
	if s.stop != nil {
		s.stop()
	}
	s.mu.Unlock()
	return started
}

var (
	_ contract.StreamSink    = (*sseSink)(nil)
	_ contract.StreamStarter = (*sseSink)(nil)
	_ contract.StreamIDSink  = (*sseSink)(nil)
)
