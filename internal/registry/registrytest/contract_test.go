package registrytest

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func spec(h func(context.Context, *contract.Call) (*contract.Result, error)) contract.CapabilitySpec {
	return contract.CapabilitySpec{
		ID: "crm.opportunity.create", Scope: contract.ScopeApp, App: "crm", Kind: contract.KindMutation, Verb: contract.VerbCreate,
		Title: "新建商机", Description: "新建一条商机",
		Input:  json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"},"idempotency_key":{"type":"string"}},"required":["name"]}`),
		Output: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"},"name":{"type":"string"}},"required":["id"]}`),
		Examples: []contract.Example{
			{Title: "最简", Input: json.RawMessage(`{"name":"甲","idempotency_key":"k"}`), Output: json.RawMessage(`{"id":"o1","name":"甲"}`)},
			{Title: "第二个", Input: json.RawMessage(`{"name":"乙"}`)},
		},
		Idempotent: true, Expose: contract.Exposure{MCP: true, UI: true}, Handler: h,
	}
}

func okHandler(_ context.Context, call *contract.Call) (*contract.Result, error) {
	var in struct{ Name string }
	_ = json.Unmarshal(call.Args, &in)
	return &contract.Result{Value: map[string]any{"id": "o1", "name": in.Name}}, nil
}

func TestRunExamplesPass(t *testing.T) {
	var calls []*contract.Call
	s := spec(func(ctx context.Context, call *contract.Call) (*contract.Result, error) {
		calls = append(calls, call)
		return okHandler(ctx, call)
	})
	if errs := RunExamples(context.Background(), s); len(errs) != 0 {
		t.Fatal(errs)
	}
	if len(calls) != 2 {
		t.Fatal("每个示例执行一次")
	}
	c := calls[0]
	if string(c.Args) != `{"name":"甲"}` || c.IdempotencyKey != "k" || c.ArgsHash == "" || c.Principal == nil || c.CapabilityID != s.ID || c.RequestID == "" {
		t.Fatalf("call %+v", c)
	}
	if calls[1].IdempotencyKey == "" {
		t.Fatal("Idempotent 能力没有幂等键时由测试生成")
	}
	if errs := RunExamples(context.Background(), s, WithExactOutput()); len(errs) != 0 {
		t.Fatal(errs)
	}
	CheckExamples(t, s)
	CheckAll(t, []contract.CapabilitySpec{s})
}

func TestRunExamplesPrincipalOption(t *testing.T) {
	var got *contract.Principal
	s := spec(func(ctx context.Context, call *contract.Call) (*contract.Result, error) {
		got = call.Principal
		return okHandler(ctx, call)
	})
	p := &contract.Principal{ClientID: "x", Channel: contract.ChannelMCP}
	RunExamples(context.Background(), s, WithPrincipal(p))
	if got != p {
		t.Fatal("WithPrincipal")
	}
}

func TestRunExamplesFailures(t *testing.T) {
	cases := map[string]struct {
		s    contract.CapabilitySpec
		opts []Option
		want string
	}{
		"build": {func() contract.CapabilitySpec { s := spec(okHandler); s.Title = ""; return s }(), nil, "Title"},
		"handler error": {spec(func(context.Context, *contract.Call) (*contract.Result, error) {
			return nil, errors.New("炸了")
		}), nil, "炸了"},
		"nil result": {spec(func(context.Context, *contract.Call) (*contract.Result, error) { return nil, nil }), nil, "空结果"},
		"bad output": {spec(func(context.Context, *contract.Call) (*contract.Result, error) {
			return &contract.Result{Value: map[string]any{"name": "x"}}, nil
		}), nil, "outputSchema"},
		"exact mismatch": {spec(func(context.Context, *contract.Call) (*contract.Result, error) {
			return &contract.Result{Value: map[string]any{"id": "o2", "name": "甲"}}, nil
		}), []Option{WithExactOutput()}, "不一致"},
		"panic": {spec(func(context.Context, *contract.Call) (*contract.Result, error) { panic("boom") }), nil, "panic"},
	}
	for name, c := range cases {
		errs := RunExamples(context.Background(), c.s, c.opts...)
		if len(errs) == 0 || !strings.Contains(errors.Join(errs...).Error(), c.want) {
			t.Errorf("%s: %v", name, errs)
		}
	}
}
