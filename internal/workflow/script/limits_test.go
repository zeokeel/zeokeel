package script

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/run"
)

func TestTimeoutInfiniteLoop(t *testing.T) {
	start := time.Now()
	_, err := NewRunner(0).Run(context.Background(), Request{
		Source:  `function main() { for (;;) {} }`,
		Timeout: 100 * time.Millisecond,
	})
	wantCode(t, err, contract.CodeUnavailable)
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("超时过慢 %v", d)
	}
}

func TestTimeoutAsyncLoop(t *testing.T) {
	_, err := NewRunner(0).Run(context.Background(), Request{
		Source:  `async function main() { await null; while (true) {} }`,
		Timeout: 100 * time.Millisecond,
	})
	wantCode(t, err, contract.CodeUnavailable)
}

func TestTimeoutCountsCallTime(t *testing.T) {
	cbCanceled := make(chan bool, 1)
	start := time.Now()
	_, err := NewRunner(0).Run(context.Background(), Request{
		Source:  `async function main(ctx) { try { await ctx.call("x", {}); } catch (e) {} return 1; }`,
		Timeout: 100 * time.Millisecond,
		Call: func(ctx context.Context, _ int, _ string, _ json.RawMessage) (json.RawMessage, error) {
			<-ctx.Done()
			cbCanceled <- true
			return nil, ctx.Err()
		},
	})
	wantCode(t, err, contract.CodeUnavailable)
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("超时过慢 %v", d)
	}
	select {
	case <-cbCanceled:
	case <-time.After(time.Second):
		t.Fatal("回调的 context 未被取消")
	}
}

func TestTimeoutCallbackIgnoresContext(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	start := time.Now()
	_, err := NewRunner(0).Run(context.Background(), Request{
		Source:  `async function main(ctx) { await ctx.call("x", {}); }`,
		Timeout: 100 * time.Millisecond,
		Call: func(context.Context, int, string, json.RawMessage) (json.RawMessage, error) {
			<-release
			return json.RawMessage(`{}`), nil
		},
	})
	wantCode(t, err, contract.CodeUnavailable)
	if d := time.Since(start); d > time.Second {
		t.Fatalf("回调阻塞时 Run 应按时返回，实际 %v", d)
	}
}

func TestTimeoutDefaultAndMax(t *testing.T) {
	if got := effectiveTimeout(0); got != DefaultTimeout {
		t.Fatalf("默认超时 %v", got)
	}
	if got := effectiveTimeout(time.Hour); got != MaxTimeout {
		t.Fatalf("上限 %v", got)
	}
	if got := effectiveTimeout(2 * time.Second); got != 2*time.Second {
		t.Fatalf("超时 %v", got)
	}
}

func TestCallerCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	_, err := NewRunner(0).Run(ctx, Request{Source: `function main() { for (;;) {} }`, Timeout: 5 * time.Second})
	wantCode(t, err, contract.CodeUnavailable)
}

func TestStackOverflow(t *testing.T) {
	_, err := NewRunner(0).Run(context.Background(), Request{Source: `function f(n) { return f(n + 1) + 1; } function main() { return f(0); }`})
	ce := wantCode(t, err, contract.CodeInternal)
	if !strings.Contains(ce.Message, "256") {
		t.Fatalf("消息应说明调用栈超过 256：%q", ce.Message)
	}
}

func TestStackOverflowAsync(t *testing.T) {
	_, err := NewRunner(0).Run(context.Background(), Request{Source: `function f(n) { return f(n + 1) + 1; } async function main() { await null; return f(0); }`})
	ce := wantCode(t, err, contract.CodeInternal)
	if !strings.Contains(ce.Message, "256") {
		t.Fatalf("消息应说明调用栈超过 256：%q", ce.Message)
	}
}

func TestStackDepthAllowsModerateRecursion(t *testing.T) {
	res := runOK(t, Request{Source: `function f(n) { return n === 0 ? 0 : f(n - 1) + 1; } function main() { return f(200); }`})
	jsonEq(t, res.Output, `200`)
}

func TestInputTooLarge(t *testing.T) {
	big := json.RawMessage(`"` + strings.Repeat("a", MaxIOBytes) + `"`)
	_, err := NewRunner(0).Run(context.Background(), Request{Source: `function main() { return 1; }`, Input: big})
	wantCode(t, err, contract.CodeInvalidInput)
}

func TestInputInvalidJSON(t *testing.T) {
	_, err := NewRunner(0).Run(context.Background(), Request{Source: `function main() { return 1; }`, Input: json.RawMessage(`{bad`)})
	wantCode(t, err, contract.CodeInvalidInput)
}

func TestOutputTooLarge(t *testing.T) {
	_, err := NewRunner(0).Run(context.Background(), Request{Source: `function main() { return "a".repeat(1 << 20); }`})
	wantCode(t, err, contract.CodeInvalidInput)
}

func TestOutputNotSerializable(t *testing.T) {
	_, err := NewRunner(0).Run(context.Background(), Request{Source: `function main() { const a = {}; a.a = a; return a; }`})
	wantCode(t, err, contract.CodeInvalidInput)
}

func TestSourceTooLarge(t *testing.T) {
	src := `function main() { return 1; }` + "\n//" + strings.Repeat("x", MaxSourceBytes)
	_, err := NewRunner(0).Run(context.Background(), Request{Source: src})
	wantCode(t, err, contract.CodeInvalidInput)
}

func TestESModuleSyntaxRejected(t *testing.T) {
	for _, src := range []string{
		`import x from "y"; function main() {}`,
		`export function main() { return 1; }`,
	} {
		_, err := NewRunner(0).Run(context.Background(), Request{Source: src})
		wantCode(t, err, contract.CodeInvalidInput)
	}
}

func TestMainMissing(t *testing.T) {
	for _, src := range []string{`var x = 1;`, `var main = 3;`} {
		_, err := NewRunner(0).Run(context.Background(), Request{Source: src})
		wantCode(t, err, contract.CodeInternal)
	}
}

func TestNoHostGlobals(t *testing.T) {
	res := runOK(t, Request{Source: `function main(ctx) {
		return [typeof console, typeof require, typeof setTimeout, typeof setInterval, typeof setImmediate,
			typeof process, typeof module, typeof exports, typeof ctx === "object", typeof globalThis.ctx];
	}`})
	jsonEq(t, res.Output, `["undefined","undefined","undefined","undefined","undefined","undefined","undefined","undefined",true,"undefined"]`)
}

func TestNoSharedState(t *testing.T) {
	r := NewRunner(0)
	src := `globalThis.counter = (globalThis.counter || 0) + 1; Object.prototype.polluted = true;
		function main() { return counter; }`
	for i := 0; i < 2; i++ {
		res, err := r.Run(context.Background(), Request{Source: src})
		if err != nil {
			t.Fatal(err)
		}
		jsonEq(t, res.Output, `1`)
	}
	res, err := r.Run(context.Background(), Request{Source: `function main() { return ({}).polluted === undefined; }`})
	if err != nil {
		t.Fatal(err)
	}
	jsonEq(t, res.Output, `true`)
}

func TestConcurrencyQueueCountsTowardTimeout(t *testing.T) {
	r := NewRunner(1)
	started := make(chan struct{})
	release := make(chan struct{})
	firstDone := make(chan error, 1)
	run.Go(context.Background(), "test.first", func(context.Context) error {
		_, err := r.Run(context.Background(), Request{
			Source:  `async function main(ctx) { await ctx.call("x", {}); return 1; }`,
			Timeout: 5 * time.Second,
			Call: func(context.Context, int, string, json.RawMessage) (json.RawMessage, error) {
				close(started)
				<-release
				return json.RawMessage(`{}`), nil
			},
		})
		firstDone <- err
		return nil
	}, nil)
	<-started
	start := time.Now()
	_, err := r.Run(context.Background(), Request{Source: `function main() { return 1; }`, Timeout: 100 * time.Millisecond})
	wantCode(t, err, contract.CodeUnavailable)
	if d := time.Since(start); d < 90*time.Millisecond || d > 2*time.Second {
		t.Fatalf("排队等待 %v", d)
	}
	close(release)
	if err := <-firstDone; err != nil {
		t.Fatalf("第一个执行失败: %v", err)
	}
	// 释放后可以继续执行
	res, err := r.Run(context.Background(), Request{Source: `function main() { return 2; }`})
	if err != nil {
		t.Fatal(err)
	}
	jsonEq(t, res.Output, `2`)
}

func TestNewRunnerDefaultConcurrency(t *testing.T) {
	if c := cap(NewRunner(0).sem); c < 4 {
		t.Fatalf("默认并发 %d", c)
	}
	if c := cap(NewRunner(3).sem); c != 3 {
		t.Fatalf("并发 %d", c)
	}
}

func TestValidateSource(t *testing.T) {
	ok := []string{
		`async function main(ctx, input) { return 1; }`,
		`function main() {}`,
		`var main = function () {};`,
		`const main = async (ctx) => 1;`,
		`let helper = 1; function main() { return helper; }`,
	}
	for _, src := range ok {
		if err := ValidateSource(src); err != nil {
			t.Errorf("%q 应通过: %v", src, err)
		}
	}
	bad := []string{
		``,
		`function notMain() {}`,
		`var main = 1;`,
		`function f() { function main() {} }`,
		`function main( {`,
		`import x from "y"; function main() {}`,
		`export function main() {}`,
		`function main() {}` + "\n//" + strings.Repeat("x", MaxSourceBytes),
	}
	for _, src := range bad {
		wantCode(t, ValidateSource(src), contract.CodeInvalidInput)
	}
}
