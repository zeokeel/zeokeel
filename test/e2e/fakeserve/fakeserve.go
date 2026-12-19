// Package fakeserve 是端到端假服务（fakellm、extsink）可执行入口的公共部分：监听地址、
// 向标准输出公布 "<NAME>=<URL>" 一行（Playwright 等调用方据此取得地址），直到 ctx 取消后优雅退出。
package fakeserve

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/zeokeel/zeokeel/internal/run"
)

// Serve 在 addr 上提供 h，监听成功后向 out 写一行 "<name>=http://<实际地址>"；ctx 取消时关闭并返回 nil。
func Serve(ctx context.Context, addr, name string, h http.Handler, out io.Writer) error {
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("监听 %s: %w", addr, err)
	}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second}
	if _, err := fmt.Fprintf(out, "%s=http://%s\n", name, l.Addr().String()); err != nil {
		l.Close()
		return fmt.Errorf("公布地址: %w", err)
	}
	run.Go(ctx, "fakeserve-shutdown", func(ctx context.Context) error {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return srv.Shutdown(sctx)
	}, nil)
	if err := srv.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("服务: %w", err)
	}
	return nil
}
