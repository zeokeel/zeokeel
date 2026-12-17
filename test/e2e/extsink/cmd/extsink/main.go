// Command extsink 启动记录请求的外部 HTTP 假服务（test/e2e/extsink），供 Playwright 等非 Go 端到端测试使用。
//
//	go run ./test/e2e/extsink/cmd/extsink -listen 127.0.0.1:0
//
// 监听成功后在标准输出打印一行 EXTSINK_URL=http://host:port。GET /_sink/requests 读取记录，
// POST /_sink/reset 清空。SIGINT / SIGTERM 退出。
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/zeokeel/zeokeel/test/e2e/extsink"
	"github.com/zeokeel/zeokeel/test/e2e/fakeserve"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := runMain(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "extsink:", err)
		os.Exit(1)
	}
}

func runMain(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("extsink", flag.ContinueOnError)
	listen := fs.String("listen", "127.0.0.1:0", "监听地址")
	status := fs.Int("status", 200, "对被记录请求的应答状态码")
	body := fs.String("body", "", `应答正文（默认 {"ok":true}）`)
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("参数: %w", err)
	}
	return fakeserve.Serve(ctx, *listen, "EXTSINK_URL", extsink.New(extsink.Options{Status: *status, Body: *body}), out)
}
