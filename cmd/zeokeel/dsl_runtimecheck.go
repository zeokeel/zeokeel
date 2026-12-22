package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/cmd/zeokeel/internal/adapt"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/internal/schema/bi"
	"github.com/zeokeel/zeokeel/internal/schema/diff"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
	"github.com/zeokeel/zeokeel/internal/schema/plan"
	"github.com/zeokeel/zeokeel/internal/workflow"
)

// runtimeCheck 返回 dsl.Options.Runtime 的实现（第 8 步，ADR-508）：按服务端发布与加载快照的链路离线编译草稿——
// 物理模型（含行级策略与汇总函数）、BI 视图、首次发布的迁移计划、数据模型与生成能力、流程与审批定义、Action 能力、
// 能力注册与能力集合。任何一步失败都报告为草稿错误，保证 "过了检查就能发布、能加载"。
// 不连数据库：含外部对象（来源表结构要连库读取）时跳过数据模型及之后依赖它的步骤；其他应用的能力不在这里检查。
// 同一份草稿（保存与随后的发布）只编译一次。
func runtimeCheck(eng *expr.Engine) func(app *dsl.App) []dsl.RuntimeIssue {
	var cache struct {
		sync.Mutex
		key [sha256.Size]byte
		out []dsl.RuntimeIssue
	}
	return func(app *dsl.App) []dsl.RuntimeIssue {
		a, content, ok := adapt.DraftContent(app)
		if !ok {
			return nil // 补不上临时 ID：前 7 步已通过，这里不重复报告
		}
		key := sha256.Sum256(append([]byte(app.Key+"\x00"), content...))
		cache.Lock()
		if cache.key == key {
			out := cache.out
			cache.Unlock()
			return out
		}
		cache.Unlock()
		out := compileDraft(eng, a, content)
		cache.Lock()
		cache.key, cache.out = key, out
		cache.Unlock()
		return out
	}
}

func compileDraft(eng *expr.Engine, app *dsl.App, content []byte) (out []dsl.RuntimeIssue) {
	issue := func(kind dsl.Kind, name, format string, args ...any) {
		out = append(out, dsl.RuntimeIssue{Kind: kind, Name: name, Message: fmt.Sprintf(format, args...)})
	}
	defer func() {
		if p := recover(); p != nil {
			issue("", "", "运行时编译器异常：%v", p)
		}
	}()
	key := app.Key
	if key == "" {
		key = "app"
	}
	now := time.Now()
	target, err := physical.Compile(app, physical.Options{Key: key, Content: content, Policies: &adapt.PolicyCompiler{Engine: eng}, Expr: eng, Now: now})
	if err != nil {
		issue("", "", "编译物理模型：%v", err)
		return out
	}
	if _, err := bi.Views(app, target); err != nil {
		issue("", "", "生成 BI 视图：%v", err)
	}
	tz := ""
	trash := 0
	if a := app.Application; a != nil {
		tz, trash = a.Spec.Timezone, a.Spec.TrashDaysOrDefault()
	}
	p, err := plan.Build(diff.Diff(diff.Input{Cur: physical.Empty(key), Target: target, TargetApp: app}), target,
		plan.Options{Key: key, Timezone: tz, TrashDays: trash})
	switch {
	case err != nil:
		issue("", "", "生成建表计划：%v", err)
	case !p.Supported() || len(p.Blocked) > 0:
		issue("", "", "建表计划不可执行：%s", strings.Join(p.Blocked, "；"))
	}
	var specs []contract.CapabilitySpec
	if !hasExternalObject(app) {
		dm, err := adapt.BuildDataModel(context.Background(), app, target, adapt.DataModelOptions{APIGroup: app.Group(),
			Crypto: func(string) (model.FieldCrypto, error) { return adapt.NoFieldCrypto{}, nil }})
		if err != nil {
			issue("", "", "生成数据模型：%v", err)
			return out
		}
		objSpecs, err := data.New(data.Deps{}).AppCapabilities(dm)
		if err != nil {
			issue("", "", "生成对象能力：%v", err)
			return out
		}
		specs = append(specs, objSpecs...)
	}
	var loc *time.Location
	if tz != "" {
		loc, _ = time.LoadLocation(tz)
	}
	wfBad := false
	var doc struct {
		Resources []workflow.Resource `json:"resources"`
	}
	_ = json.Unmarshal(content, &doc)
	for _, r := range doc.Resources {
		if r.Kind != string(dsl.KindWorkflow) {
			continue
		}
		if _, err := workflow.CompileWorkflow(workflow.WorkflowResource{ID: r.Metadata.ID, Name: r.Metadata.Name, Annotations: r.Metadata.Annotations, Spec: r.Spec},
			eng, loc, app.Group()); err != nil {
			issue(dsl.KindWorkflow, r.Metadata.Name, "%v", err)
			wfBad = true
		}
	}
	if !wfBad {
		if _, err := workflow.BuildAppDefs(key, 1, content, eng, app.Group()); err != nil {
			issue("", "", "流程与审批定义：%v", err)
		}
	}
	specs = append(specs, actionSpecs(app, nil, func(id string, err error) {
		issue(dsl.KindAction, actionName(app, id), "动作能力 %s 无效：%v", id, err)
	})...)
	bad := false
	for _, s := range specs {
		if _, err := registry.Build(s); err != nil {
			kind, name := specResource(app, s.ID)
			issue(kind, name, "能力 %s 无效：%v", s.ID, err)
			bad = true
		}
	}
	if !bad {
		if _, err := registry.BuildAppSet(registry.AppCapabilities{App: key, SnapshotNo: 1, Specs: specs}); err != nil {
			issue("", "", "能力集合：%v", err)
		}
	}
	return out
}

func hasExternalObject(app *dsl.App) bool {
	for _, o := range app.Objects {
		if _, ok, _ := dsl.ExternalOf(o, app.Group()); ok {
			return true
		}
	}
	return false
}

// actionName 按能力 ID（<app>.<action> 或 <app>.<object>.<action>）找出 Action 名。
func actionName(_ *dsl.App, id string) string {
	if i := strings.LastIndexByte(id, '.'); i >= 0 {
		return id[i+1:]
	}
	return id
}

// specResource 把能力 ID 定位到资源：<app>.<object>.<verb> 定位到对象，其余落到 Application。
func specResource(app *dsl.App, id string) (dsl.Kind, string) {
	parts := strings.Split(id, ".")
	if len(parts) >= 3 && app.Object(parts[1]) != nil {
		return dsl.KindObject, parts[1]
	}
	return "", ""
}
