// Command zeokeel 是平台的唯一二进制：子命令装配与依赖注入（规格第 3.4 节、第 15.2 节）。
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
)

func main() {
	os.Exit(execute(context.Background(), mainDeps(), os.Args[1:]))
}

// execute 运行命令行，返回进程退出码。
func execute(ctx context.Context, d *deps, args []string) int {
	root := newRootCmd(d)
	root.SetArgs(args)
	if err := root.ExecuteContext(ctx); err != nil {
		fmt.Fprintf(d.stderr, "错误：%v\n", err)
		var ee *exitCodeError // 指定退出码（dsl apply 等待人工确认时为 3，dslapply.go）
		if errors.As(err, &ee) {
			return ee.code
		}
		return 1
	}
	return 0
}

// mainDeps 是进程入口的依赖：serve 使用真实装配的启动步骤。
func mainDeps() *deps {
	return &deps{stdout: os.Stdout, stderr: os.Stderr, stdin: os.Stdin, hooks: productionHooks()}
}
