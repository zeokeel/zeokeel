package main

import (
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

// guardViolations 解析一份临时样例源码并返回守卫违规。
func guardViolations(t *testing.T, path, src string) []string {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, src, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	return CheckGuards(fset, path, f)
}

func wantGuard(t *testing.T, v []string, n int, sub string) {
	t.Helper()
	if len(v) != n {
		t.Fatalf("期望 %d 条违规，得到 %v", n, v)
	}
	for _, s := range v {
		if !strings.Contains(s, sub) {
			t.Fatalf("违规描述应包含 %q: %v", sub, v)
		}
	}
}

// 守卫 a：禁止 http.DefaultClient 与 http.Get / Post / PostForm / Head；自建 http.Client 必须设 Timeout（白名单除外）。
func TestGuardHTTPClient(t *testing.T) {
	src := `package p
import (
	nethttp "net/http"
	"time"
)
func f() {
	_ = nethttp.DefaultClient
	nethttp.Get("http://x")
	nethttp.Post("http://x", "", nil)
	_ = &nethttp.Client{}
	_ = nethttp.Client{Transport: nil}
	_ = &nethttp.Client{Timeout: time.Second}
	_ = nethttp.StatusOK
}`
	wantGuard(t, guardViolations(t, "internal/x/a.go", src), 5, "http")
	// 白名单（平台出站实现）中自建 Client 不要求 Timeout，但仍禁止全局函数。
	src2 := `package p
import "net/http"
func f() { _ = &http.Client{}; http.Get("x") }`
	wantGuard(t, guardViolations(t, "internal/outbound/client.go", src2), 1, "http.Get")
	// 没有 import net/http 的同名标识符不算。
	src3 := `package p
type c struct{ DefaultClient int }
func f(http c) { _ = http.DefaultClient }`
	wantGuard(t, guardViolations(t, "internal/x/b.go", src3), 0, "")
}

// 守卫 b：每个 http.Server 字面量必须设 ReadHeaderTimeout 和 IdleTimeout。
func TestGuardHTTPServer(t *testing.T) {
	src := `package p
import (
	"net/http"
	"time"
)
func f() {
	_ = &http.Server{Addr: ":1"}
	_ = http.Server{ReadHeaderTimeout: time.Second}
	_ = &http.Server{ReadHeaderTimeout: time.Second, IdleTimeout: time.Minute}
}`
	wantGuard(t, guardViolations(t, "cmd/x/a.go", src), 3, "http.Server")
}

// 守卫 c：包级 sync.Map / map 变量必须带 "// bounded:" 注释说明淘汰方式。
func TestGuardPackageMaps(t *testing.T) {
	src := `package p
import "sync"
var a sync.Map
var b = map[string]int{}
var c = make(map[string]int)
var d map[string]int
var e *sync.Map
var (
	// bounded: 只读常量表，初始化后不再写入
	ok1 = map[string]int{"x": 1}
	ok2 sync.Map // bounded: 任务结束时删除
)
// bounded: 最多 1000 项，超过时整体清空
var ok3 = map[int]int{}
var notMap = []int{}
func f() { var local = map[int]int{}; _ = local }`
	wantGuard(t, guardViolations(t, "internal/x/a.go", src), 5, "bounded:")
}

// 守卫 d：run.Go 的 onErr 不得为 nil。
func TestGuardRunGoNilOnErr(t *testing.T) {
	src := `package p
import (
	"context"
	"github.com/zeokeel/zeokeel/internal/run"
)
func f(ctx context.Context, h func(string, error)) {
	run.Go(ctx, "a", func(context.Context) error { return nil }, nil)
	run.Go(ctx, "b", func(context.Context) error { return nil }, h)
}`
	wantGuard(t, guardViolations(t, "internal/x/a.go", src), 1, "run.Go")
}
