// Command dslschema 由 Go 类型生成各 kind 的 JSON Schema，写入 dsl/schemas/（规格第 3.7、5.16 节）。
// 用法（在仓库根目录）：go run ./tools/dslschema [-out dsl/schemas] [-api-group paas.example.com]
// 也可以 go generate ./internal/schema/dsl。
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

func main() {
	out := flag.String("out", "dsl/schemas", "输出目录")
	group := flag.String("api-group", dsl.ExampleAPIGroup, "API 组名")
	flag.Parse()
	files, err := dsl.GenerateSchemaFiles(*group)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := os.MkdirAll(*out, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	for name, b := range files {
		if err := os.WriteFile(filepath.Join(*out, name), b, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
}
