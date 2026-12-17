package script

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/zeokeel/zeokeel/internal/contract"
)

type callRec struct {
	seq  int
	id   string
	args string
}

func TestCallSuccess(t *testing.T) {
	var calls []callRec
	res := runOK(t, Request{
		Source: `async function main(ctx) {
			const a = await ctx.call("crm.opportunity.get", {id: "o1"});
			const b = await ctx.call("crm.opportunity.update", {id: "o1", stage: a.stage});
			return {a: a, b: b};
		}`,
		Call: func(ctx context.Context, seq int, id string, args json.RawMessage) (json.RawMessage, error) {
			calls = append(calls, callRec{seq, id, string(args)})
			return json.RawMessage(fmt.Sprintf(`{"stage":"s%d"}`, seq)), nil
		},
	})
	jsonEq(t, res.Output, `{"a":{"stage":"s1"},"b":{"stage":"s2"}}`)
	if len(calls) != 2 || calls[0].seq != 1 || calls[1].seq != 2 {
		t.Fatalf("调用记录 %+v", calls)
	}
	if calls[0].id != "crm.opportunity.get" {
		t.Fatalf("能力 ID %q", calls[0].id)
	}
	jsonEq(t, json.RawMessage(calls[1].args), `{"id":"o1","stage":"s1"}`)
}

func TestCallReturnsPromise(t *testing.T) {
	res := runOK(t, Request{
		Source: `function main(ctx) { const p = ctx.call("x", {}); return p instanceof Promise; }`,
		Call: func(context.Context, int, string, json.RawMessage) (json.RawMessage, error) {
			return json.RawMessage(`null`), nil
		},
	})
	jsonEq(t, res.Output, `true`)
}

func TestCallErrorCaught(t *testing.T) {
	res := runOK(t, Request{
		Source: `async function main(ctx) {
			try { await ctx.call("x", {}); return "no"; }
			catch (e) { return {code: e.code, message: e.message, isError: e instanceof Error}; }
		}`,
		Call: func(context.Context, int, string, json.RawMessage) (json.RawMessage, error) {
			return nil, contract.Errorf(contract.CodeForbidden, "无权访问")
		},
	})
	jsonEq(t, res.Output, `{"code":"forbidden","message":"无权访问","isError":true}`)
}

func TestCallNonContractErrorIsInternal(t *testing.T) {
	res := runOK(t, Request{
		Source: `async function main(ctx) { try { await ctx.call("x", {}); } catch (e) { return e.code; } }`,
		Call: func(context.Context, int, string, json.RawMessage) (json.RawMessage, error) {
			return nil, fmt.Errorf("包装: %w", errors.New("db down"))
		},
	})
	jsonEq(t, res.Output, `"internal"`)
}

func TestCallWrappedContractError(t *testing.T) {
	res := runOK(t, Request{
		Source: `async function main(ctx) { try { await ctx.call("x", {}); } catch (e) { return e.code; } }`,
		Call: func(context.Context, int, string, json.RawMessage) (json.RawMessage, error) {
			return nil, fmt.Errorf("包装: %w", contract.Errorf(contract.CodeNotFound, "不存在"))
		},
	})
	jsonEq(t, res.Output, `"not_found"`)
}

func TestCallErrorUncaughtPropagatesCode(t *testing.T) {
	_, err := NewRunner(0).Run(context.Background(), Request{
		Source: `async function main(ctx) { await ctx.call("x", {}); return 1; }`,
		Call: func(context.Context, int, string, json.RawMessage) (json.RawMessage, error) {
			return nil, contract.Errorf(contract.CodeValidationFailed, "校验失败")
		},
	})
	ce := wantCode(t, err, contract.CodeValidationFailed)
	if !strings.Contains(ce.Message, "校验失败") {
		t.Fatalf("消息 %q", ce.Message)
	}
}

func TestThrownErrorWithCode(t *testing.T) {
	_, err := NewRunner(0).Run(context.Background(), Request{
		Source: `function main() { const e = new Error("自定义"); e.code = "conflict"; throw e; }`,
	})
	wantCode(t, err, contract.CodeConflict)
}

func TestThrownErrorWithBadCodeIsInternal(t *testing.T) {
	_, err := NewRunner(0).Run(context.Background(), Request{
		Source: `function main() { const e = new Error("坏码"); e.code = "boom"; throw e; }`,
	})
	ce := wantCode(t, err, contract.CodeInternal)
	if !strings.Contains(ce.Message, "坏码") {
		t.Fatalf("消息 %q", ce.Message)
	}
}

func TestThrownPlainError(t *testing.T) {
	_, err := NewRunner(0).Run(context.Background(), Request{Source: `async function main() { throw new TypeError("出错了"); }`})
	ce := wantCode(t, err, contract.CodeInternal)
	if !strings.Contains(ce.Message, "出错了") {
		t.Fatalf("消息 %q", ce.Message)
	}
}

func TestCallLimit(t *testing.T) {
	n := 0
	res := runOK(t, Request{
		Source: `async function main(ctx) {
			for (let i = 0; i < 100; i++) await ctx.call("x", {});
			try { ctx.call("x", {}); return "no"; } catch (e) { return {code: e.code, msg: e.message}; }
		}`,
		Call: func(context.Context, int, string, json.RawMessage) (json.RawMessage, error) {
			n++
			return json.RawMessage(`{}`), nil
		},
	})
	if n != MaxCalls {
		t.Fatalf("回调次数 %d", n)
	}
	var out struct{ Code, Msg string }
	_ = json.Unmarshal(res.Output, &out)
	if out.Code == "" || out.Msg == "" {
		t.Fatalf("第 101 次调用应同步抛出带 code 的异常，实际 %s", res.Output)
	}
}

func TestCallResultTooLarge(t *testing.T) {
	big := `"` + strings.Repeat("a", MaxIOBytes) + `"`
	res := runOK(t, Request{
		Source: `async function main(ctx) { try { await ctx.call("x", {}); return "no"; } catch (e) { return e.code; } }`,
		Call: func(context.Context, int, string, json.RawMessage) (json.RawMessage, error) {
			return json.RawMessage(big), nil
		},
	})
	jsonEq(t, res.Output, `"invalid_input"`)
}

func TestCallArgsNotSerializable(t *testing.T) {
	called := false
	res := runOK(t, Request{
		Source: `async function main(ctx) { const a = {}; a.self = a; try { await ctx.call("x", a); return "no"; } catch (e) { return e.code; } }`,
		Call: func(context.Context, int, string, json.RawMessage) (json.RawMessage, error) {
			called = true
			return json.RawMessage(`{}`), nil
		},
	})
	jsonEq(t, res.Output, `"invalid_input"`)
	if called {
		t.Fatal("参数无法序列化时不应调用回调")
	}
}

func TestCallWithoutCallback(t *testing.T) {
	_, err := NewRunner(0).Run(context.Background(), Request{Source: `async function main(ctx) { return await ctx.call("x", {}); }`})
	wantCode(t, err, contract.CodeInternal)
}

func TestLogs(t *testing.T) {
	res := runOK(t, Request{Source: `function main(ctx) {
		ctx.log("hello");
		ctx.log(42);
		for (let i = 0; i < 200; i++) ctx.log("n" + i);
		return null;
	}`})
	if len(res.Logs) != MaxLogs {
		t.Fatalf("日志条数 %d", len(res.Logs))
	}
	if res.Logs[0] != "hello" || res.Logs[1] != "42" || res.Logs[99] != "n97" {
		t.Fatalf("日志 %v", res.Logs[:3])
	}
}

func TestLogTruncateUTF8(t *testing.T) {
	res := runOK(t, Request{Source: `function main(ctx) { ctx.log("a" + "中".repeat(1000)); }`})
	l := res.Logs[0]
	if len(l) > MaxLogBytes || len(l) < MaxLogBytes-3 {
		t.Fatalf("截断后长度 %d", len(l))
	}
	if !utf8.ValidString(l) {
		t.Fatal("截断破坏了 UTF-8")
	}
}

func TestLogsReturnedOnError(t *testing.T) {
	res, err := NewRunner(0).Run(context.Background(), Request{Source: `function main(ctx) { ctx.log("before"); throw new Error("x"); }`})
	wantCode(t, err, contract.CodeInternal)
	if res == nil || len(res.Logs) != 1 || res.Logs[0] != "before" {
		t.Fatalf("出错时也应返回日志: %+v", res)
	}
}
