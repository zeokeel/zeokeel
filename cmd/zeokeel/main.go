// Command zeokeel 是 apps/cli（DSH @deepseek-ai/dsh）的可执行入口。
//
//	zeokeel web [--host 127.0.0.1] [--port N] [--no-open]
package main

import (
	"os"
	"os/signal"
	"syscall"

	cli "github.com/zeokeel/zeokeel/apps/cli"
)

func main() {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr, signals))
}
