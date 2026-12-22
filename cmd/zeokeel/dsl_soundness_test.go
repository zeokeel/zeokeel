package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/zeokeel/zeokeel/cmd/zeokeel/internal/adapt"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/schema/bi"
	"github.com/zeokeel/zeokeel/internal/schema/diff"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
	"github.com/zeokeel/zeokeel/internal/schema/plan"
	"github.com/zeokeel/zeokeel/internal/snapshot"
	"github.com/zeokeel/zeokeel/internal/workflow"
)

// soundEngine 是检查器与运行时共用的表达式引擎（与 wire.go 一致）。
var soundEngine = expr.NewEngine(expr.EngineOptions{})

// soundOptions 与服务端保存草稿时的校验选项一致（离线部分：表达式与本应用能力参数）。
func soundOptions(key string) dsl.Options {
	return dsl.Options{APIGroup: dsl.ExampleAPIGroup, AppKey: key, Features: dsl.FeaturesAll,
		Expr: adapt.NewExprChecker(soundEngine), OwnCapabilities: adapt.DraftInputSchemas,
		Now: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}
}

// errRejected 表示检查器拒绝了这份 DSL（判定器不再往下走）。
var errRejected = errors.New("检查器拒绝")

// loadLikeRuntime 按 "检查器 → 发布 → 加载快照 → 注册能力" 的服务端链路离线编译一份应用 DSL（ADR-508）：
// 检查器拒绝时返回 errRejected（附诊断）；检查器通过后任何一步失败都是检查器的漏洞——过了检查器就必须能发布、能加载。
// 不连数据库：发布计划从空模型生成，外部对象来源表与其他应用的能力不在离线范围内。
func loadLikeRuntime(key string, src []byte) (*dsl.Result, error) {
	l, err := compileLikeRuntime(key, src)
	return l.r, err
}

// loaded 是判定器编译出的发布产物（供数据库预演）。
type loaded struct {
	r      *dsl.Result
	target *physical.Model
	plan   *plan.Plan
}

func compileLikeRuntime(key string, src []byte) (l loaded, _ error) {
	// 与模板导入一致：把 DSL 中的应用 key 改写为目标 key（document.namespace 等）。
	if out, ds := dsl.RewriteAppKey(src, key); !ds.HasErrors() {
		src = out
	}
	src, _, ds := dsl.AssignIDs(src)
	if ds.HasErrors() {
		return l, fmt.Errorf("%w：%s", errRejected, ds.Error())
	}
	r := dsl.ValidateSource(src, soundOptions(key))
	l.r = r
	if !r.OK() {
		return l, fmt.Errorf("%w：%s", errRejected, r.Diagnostics.Errors().Error())
	}
	docs, _ := dsl.Parse(src)
	content := dsl.Content(docs)
	sources, err := dsl.Sources(docs)
	if err != nil {
		return l, fmt.Errorf("资源原文: %w", err)
	}
	// 发布：物理模型、BI 视图、迁移计划（schema/draft.go planDraft）。
	pol := &adapt.PolicyCompiler{Engine: soundEngine}
	target, err := physical.Compile(r.App, physical.Options{Key: key, Content: content, Policies: pol, Expr: soundEngine, Now: soundOptions(key).Now})
	if err != nil {
		return l, fmt.Errorf("编译物理模型: %w", err)
	}
	if _, err := bi.Views(r.App, target); err != nil {
		return l, fmt.Errorf("BI 视图: %w", err)
	}
	cur := physical.Empty(key)
	ops := diff.Diff(diff.Input{Cur: cur, Target: target, TargetApp: r.App})
	p, err := plan.Build(ops, target, plan.Options{Key: key, Timezone: r.App.Application.Spec.Timezone, TrashDays: r.App.Application.Spec.TrashDaysOrDefault()})
	if err != nil {
		return l, fmt.Errorf("迁移计划: %w", err)
	}
	if !p.Supported() || len(p.Blocked) > 0 {
		return l, fmt.Errorf("首次发布的迁移计划不可执行：%s", p.Text())
	}
	l.target, l.plan = target, p
	// 加载快照（wire.go：schema 编译器 + 授权 + 数据模型）。
	modelJSON, err := json.Marshal(target)
	if err != nil {
		return l, err
	}
	svc := schema.New(schema.Deps{APIGroup: dsl.ExampleAPIGroup, Features: dsl.FeaturesAll, Expr: adapt.NewExprChecker(soundEngine), Policies: pol})
	compilers := append(svc.Compilers(), adapt.AuthzCompiler{Engine: soundEngine},
		adapt.DataModelCompiler{APIGroup: dsl.ExampleAPIGroup, DeploymentID: "dep_sound",
			Crypto: func(string) (model.FieldCrypto, error) { return soundCrypto{}, nil }})
	snap, err := snapshot.Compile(context.Background(), snapshot.Base{App: key, No: 1, DSLVersion: 1, Content: content, Sources: sources, Model: modelJSON}, compilers...)
	if err != nil {
		return l, fmt.Errorf("加载快照: %w", err)
	}
	// 注册能力（wire_registry.go putApp）：对象能力、流程与审批定义、Action；逐个校验，丢弃任何一个都算失败。
	var specs []contract.CapabilitySpec
	dm, err := snapshot.ArtifactOf[*model.App](snap, adapt.ArtifactDataModel)
	if err != nil {
		return l, fmt.Errorf("数据模型产物: %w", err)
	}
	objSpecs, err := data.New(data.Deps{}).AppCapabilities(dm)
	if err != nil {
		return l, fmt.Errorf("生成对象能力: %w", err)
	}
	specs = append(specs, objSpecs...)
	defs, err := workflow.BuildAppDefs(key, 1, content, soundEngine, dsl.ExampleAPIGroup)
	if err != nil {
		return l, fmt.Errorf("流程定义: %w", err)
	}
	_ = defs
	var invalid []error
	specs = append(specs, actionSpecs(r.App, nil, func(id string, err error) { invalid = append(invalid, fmt.Errorf("动作 %s: %w", id, err)) })...)
	if len(invalid) > 0 {
		return l, errors.Join(invalid...)
	}
	for _, s := range specs {
		if _, err := registry.Build(s); err != nil {
			return l, fmt.Errorf("能力 %s 无效: %w", s.ID, err)
		}
	}
	if _, err := registry.BuildAppSet(registry.AppCapabilities{App: key, SnapshotNo: 1, Specs: specs}); err != nil {
		return l, fmt.Errorf("能力集合: %w", err)
	}
	return l, nil
}

// soundCrypto 是判定器用的加密字段编解码器：只用于生成能力，不加解密数据。
type soundCrypto struct{}

var errSoundCrypto = errors.New("判定器不加解密字段")

func (soundCrypto) Seal(string, any) (any, any, error) { return nil, nil, errSoundCrypto }
func (soundCrypto) Open(any) (any, error)              { return nil, errSoundCrypto }
func (soundCrypto) Predicate(string, string, string, string, any, func(any) string) (string, error) {
	return "", errSoundCrypto
}
