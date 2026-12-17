package main

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/search"
	"github.com/zeokeel/zeokeel/internal/workflow"
)

type fakeTodoStore struct {
	got []platform.ApprovalTodo
	app string
	env contract.Env
}

func (f *fakeTodoStore) UpsertApprovalTodos(_ context.Context, app string, env contract.Env, items []platform.ApprovalTodo) error {
	f.got, f.app, f.env = items, app, env
	return nil
}

func (f *fakeTodoStore) OpenApprovalTodos(context.Context, string, contract.Env) (map[string][]uuid.UUID, error) {
	return map[string][]uuid.UUID{"t1": {uuid.Nil}}, nil
}

func TestTodoWriterAdapter(t *testing.T) {
	st := &fakeTodoStore{}
	var w workflow.TodoWriter = todoWriter{st}
	due, from := time.Now(), uuid.New()
	in := workflow.ApprovalTodo{Source: "approval", RefID: "t1", UserID: uuid.New(), Title: "标题", Summary: "摘要",
		Link: json.RawMessage(`{"app":"crm"}`), Status: "open", DueAt: &due, DelegatedFrom: &from, CreatedAt: due}
	if err := w.UpsertApprovalTodos(context.Background(), "crm", contract.EnvTest, []workflow.ApprovalTodo{in}); err != nil {
		t.Fatal(err)
	}
	got := st.got[0]
	if st.app != "crm" || st.env != contract.EnvTest || got.Source != in.Source || got.RefID != in.RefID || got.UserID != in.UserID ||
		got.Title != in.Title || got.Summary != in.Summary || string(got.Link) != string(in.Link) || got.Status != in.Status ||
		got.DueAt != in.DueAt || got.DelegatedFrom != in.DelegatedFrom || !got.CreatedAt.Equal(in.CreatedAt) {
		t.Fatalf("转换: %+v", got)
	}
	if m, _ := w.OpenApprovalTodos(context.Background(), "crm", contract.EnvProd); len(m["t1"]) != 1 {
		t.Fatalf("OpenApprovalTodos: %v", m)
	}
}

// workflow 与 platform 的默认通知渠道必须一致（ADR-093）。
func TestDefaultNotifyChannelsAgree(t *testing.T) {
	for _, k := range platform.NotifyKinds {
		if !slices.Equal(workflow.DefaultNotifyChannels(k), platform.DefaultNotifyChannels(k)) {
			t.Errorf("%s: workflow %v，platform %v", k, workflow.DefaultNotifyChannels(k), platform.DefaultNotifyChannels(k))
		}
	}
}

func searchableApp(title string, objs ...[2]string) *dsl.App {
	a := &dsl.App{Application: &dsl.Application{}}
	a.Application.Metadata.Title = title
	for i, o := range objs {
		obj := &dsl.Object{}
		obj.Metadata.Name, obj.Metadata.Title = o[0], o[1]
		if i == 0 {
			obj.Spec.Search = &dsl.ObjectSearch{Fields: []string{"name"}}
		}
		a.Objects = append(a.Objects, obj)
	}
	return a
}

func TestSearchAppDirectory(t *testing.T) {
	apps := map[string]*dsl.App{
		"crm": searchableApp("客户管理", [2]string{"contract", "合同"}, [2]string{"note", "备注"}),
		"oa":  {Application: &dsl.Application{}, Objects: []*dsl.Object{{}}}, // 没有可检索对象
	}
	d := searchAppDirectory{
		prodApps: func(context.Context, uuid.UUID) ([]platform.LaunchedApp, error) {
			return []platform.LaunchedApp{{Key: "crm", Name: "CRM"}, {Key: "oa", Name: "OA"}, {Key: "gone", Name: "未加载"}}, nil
		},
		dslApp: func(k string) *dsl.App { return apps[k] },
	}
	got, err := d.SearchableApps(context.Background(), &contract.Principal{UserID: uuid.New()})
	if err != nil {
		t.Fatal(err)
	}
	// 应用名取应用名称（用户起的名字），不取品牌标题：两个应用品牌标题相同时能分清（复查第 1 项，ADR-103）
	want := []search.AppRef{{Key: "crm", Title: "CRM", Objects: map[string]string{"contract": "合同", "note": "备注"}}}
	if len(got) != 1 || got[0].Key != want[0].Key || got[0].Title != want[0].Title || got[0].Objects["contract"] != "合同" {
		t.Fatalf("SearchableApps: %+v", got)
	}
}
