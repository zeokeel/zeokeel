package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/registry"
)

func loadTestSpec(id string, example string) contract.CapabilitySpec {
	return contract.CapabilitySpec{
		ID: id, Scope: contract.ScopeApp, App: "crm", Kind: contract.KindQuery, Verb: contract.VerbQuery,
		Title: "查询", Description: "查询记录",
		Input:    json.RawMessage(`{"type":"object","properties":{"limit":{"type":"integer"}},"additionalProperties":false}`),
		Output:   json.RawMessage(`{"type":"object"}`),
		Examples: []contract.Example{{Title: "示例", Input: json.RawMessage(example)}},
		Tier:     contract.TierCore, Expose: contract.Exposure{MCP: true, UI: true},
		Handler: func(context.Context, *contract.Call) (*contract.Result, error) {
			return &contract.Result{Value: map[string]any{}}, nil
		},
	}
}

// 应用能力注册（ADR-468）：无效能力单独丢弃，其余照常注册；结果（含丢弃原因、整体失败原因）记入加载记录。
func TestRegisterAppCapabilities(t *testing.T) {
	book := registry.NewLoadStatusBook()
	at := time.Date(2026, 12, 18, 8, 0, 0, 0, time.UTC)
	ac := registry.AppCapabilities{App: "crm", Env: contract.EnvTest, SnapshotNo: 5, Specs: []contract.CapabilitySpec{
		loadTestSpec("crm.price.query", `{"limit":1}`), loadTestSpec("crm.price.aggregate", `{"bad":1}`),
	}}
	var got registry.AppCapabilities
	st := registerAppCapabilities(ac, func(a registry.AppCapabilities) error { got = a; return nil }, book, at)
	if len(got.Specs) != 1 || got.Specs[0].ID != "crm.price.query" {
		t.Fatalf("应只注册有效能力: %+v", got.Specs)
	}
	if !st.OK || st.Capabilities != 1 || len(st.Dropped) != 1 || st.Dropped[0].Capability != "crm.price.aggregate" {
		t.Fatalf("结果: %+v", st)
	}
	rec, ok := book.Get("crm", contract.EnvTest)
	if !ok || rec.SnapshotNo != 5 || !rec.At.Equal(at) {
		t.Fatalf("加载记录: %+v", rec)
	}
	src := loadStatusSource{book}
	ls, ok := src.CapabilityLoadStatus("crm", contract.EnvTest)
	if !ok || ls.Env != "test" || len(ls.Dropped) != 1 || !strings.Contains(ls.Summary, "crm.price.aggregate") {
		t.Fatalf("schema 视图: %+v", ls)
	}

	st = registerAppCapabilities(ac, func(registry.AppCapabilities) error { return errors.New("工具名 \"x\" 重复") }, book, at)
	if st.OK || !strings.Contains(st.Error, "工具名") {
		t.Fatalf("整体失败: %+v", st)
	}
	if msg := (registryAppStates{loads: book}).AppLoadError("crm", contract.EnvTest); !strings.Contains(msg, "应用能力注册失败") {
		t.Fatalf("AppLoadError: %q", msg)
	}
}
