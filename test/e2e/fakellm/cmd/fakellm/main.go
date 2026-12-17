// Command fakellm 启动 OpenAI 兼容的模型假服务（test/e2e/fakellm），供 Playwright 等非 Go 端到端测试使用。
//
//	go run ./test/e2e/fakellm/cmd/fakellm -listen 127.0.0.1:0 -script cases.json [-api-key sk-e2e]
//
// 监听成功后在标准输出打印一行 FAKELLM_URL=http://host:port；模型 base_url 设为该地址加 /v1。
// 运行中可经 POST /_fakellm/script 替换脚本，GET /_fakellm/requests 读取记录。SIGINT / SIGTERM 退出。
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/zeokeel/zeokeel/test/e2e/fakellm"
	"github.com/zeokeel/zeokeel/test/e2e/fakeserve"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := runMain(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "fakellm:", err)
		os.Exit(1)
	}
}

func runMain(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("fakellm", flag.ContinueOnError)
	listen := fs.String("listen", "127.0.0.1:0", "监听地址")
	script := fs.String("script", "", "JSON 脚本文件（可省略，之后经 /_fakellm/script 设置）")
	key := fs.String("api-key", "", "要求的 API key（空为不检查）")
	chunk := fs.Int("chunk", 8, "流式输出每个分片的字符数")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("参数: %w", err)
	}
	var sc fakellm.Script
	if *script != "" {
		var err error
		if sc, err = fakellm.LoadScript(*script); err != nil {
			return err
		}
	}
	return fakeserve.Serve(ctx, *listen, "FAKELLM_URL", fakellm.New(fakellm.Options{Script: sc, APIKey: *key, ChunkSize: *chunk}), out)
}
