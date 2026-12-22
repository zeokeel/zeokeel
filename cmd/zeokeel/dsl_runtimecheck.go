package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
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
	"github.com/zeokeel/zeokeel/internal/run"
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
	tz := ""
	trash := 0
	if a := app.Application; a != nil {
		tz, trash = a.Spec.Timezone, a.Spec.TrashDaysOrDefault()
	}
	var loc *time.Location
	if tz != "" {
		loc, _ = time.LoadLocation(tz)
	}
	external := hasExternalObject(app)
	// 与物理模型无关的两部分（流程与审批定义、按对象增量的能力检查）与物理模型并行编译（大应用，ADR-512）；
	// 问题按串行时的顺序合并。
	var wfIssues []dsl.RuntimeIssue
	var sums []registry.Summary // 按对象缓存、已通过 Check 的对象能力
	incremental := false
	g, _ := run.WithContext(context.Background())
	g.Go("dsl-step8-workflows", func(context.Context) error {
		wfIssues = workflowIssues(eng, app, key, content, loc)
		return nil
	})
	if !external {
		g.Go("dsl-step8-objects", func(context.Context) error {
			sums, incremental = objectSummaries(app)
			return nil
		})
	}
	target, err := physical.Compile(app, physical.Options{Key: key, Content: content, Policies: &adapt.PolicyCompiler{Engine: eng, App: app}, Expr: eng, Now: time.Now()})
	if werr := g.Wait(); werr != nil {
		var pe *run.PanicError
		if errors.As(werr, &pe) {
			panic(pe.Value)
		}
		panic(werr)
	}
	if err != nil {
		issue("", "", "编译物理模型：%v", err)
		return out
	}
	if _, err := bi.Views(app, target); err != nil {
		issue("", "", "生成 BI 视图：%v", err)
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
	switch {
	case external:
	case incremental:
		stub := &model.App{Key: app.Key}
		for _, o := range app.Objects {
			stub.Objects = append(stub.Objects, &model.Object{Name: o.Metadata.Name})
		}
		specs = append(specs, data.New(data.Deps{}).CommentCapabilities(stub)...)
	default:
		sums = nil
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
	out = append(out, wfIssues...)
	specs = append(specs, actionSpecs(app, nil, func(id string, err error) {
		issue(dsl.KindAction, actionName(app, id), "动作能力 %s 无效：%v", id, err)
	})...)
	bad := false
	for _, s := range specs {
		if err := registry.Check(s); err != nil {
			kind, name := specResource(app, s.ID)
			issue(kind, name, "能力 %s 无效：%v", s.ID, err)
			bad = true
		}
	}
	if !bad {
		if err := registry.CheckAppSetSummaries(registry.AppCapabilities{App: key, SnapshotNo: 1, Specs: specs}, sums); err != nil {
			issue("", "", "能力集合：%v", err)
		}
	}
	return out
}

// workflowIssues 编译草稿中的每个流程（按 "定义 JSON、时区、API 组" 缓存结论），全部通过时再生成整应用的流程与审批定义。
func workflowIssues(eng *expr.Engine, app *dsl.App, key string, content []byte, loc *time.Location) (out []dsl.RuntimeIssue) {
	var doc struct {
		Resources []json.RawMessage `json:"resources"`
	}
	_ = json.Unmarshal(content, &doc)
	wfBad := false
	for _, raw := range doc.Resources {
		if !bytes.Contains(raw, []byte(`"Workflow"`)) {
			continue
		}
		var r workflow.Resource
		if json.Unmarshal(raw, &r) != nil || r.Kind != string(dsl.KindWorkflow) {
			continue
		}
		wr := workflow.WorkflowResource{ID: r.Metadata.ID, Name: r.Metadata.Name, Annotations: r.Metadata.Annotations, Spec: r.Spec}
		if _, err := compileWorkflowCached(eng, wr, loc, app.Group()); err != nil {
			out = append(out, dsl.RuntimeIssue{Kind: dsl.KindWorkflow, Name: r.Metadata.Name, Message: err.Error()})
			wfBad = true
		}
	}
	if !wfBad {
		if _, err := workflow.BuildAppDefsWith(key, 1, content, eng, app.Group(), workflow.BuildOptions{
			CompileWorkflow: func(r workflow.WorkflowResource, loc *time.Location) (*workflow.Workflow, error) {
				return compileWorkflowCached(eng, r, loc, app.Group())
			}}); err != nil {
			out = append(out, dsl.RuntimeIssue{Message: fmt.Sprintf("流程与审批定义：%v", err)})
		}
	}
	return out
}

// compileWorkflowCached 按 "引擎、时区、API 组与流程定义" 缓存 workflow.CompileWorkflow 的结果（第 8 步只读不改）。
func compileWorkflowCached(eng *expr.Engine, r workflow.WorkflowResource, loc *time.Location, group string) (*workflow.Workflow, error) {
	locName := "<nil>"
	if loc != nil {
		locName = loc.String()
	}
	ann, _ := json.Marshal(r.Annotations)
	k := sha256.Sum256([]byte(fmt.Sprintf("%p\x00%s\x00%s\x00%s\x00%s\x00%s\x00", eng, locName, group, r.ID, r.Name, ann) + string(r.Spec)))
	if e, ok := workflowCompiles.get(k); ok {
		return e.w, e.err
	}
	w, err := workflow.CompileWorkflow(r, eng, loc, group)
	workflowCompiles.put(k, compiledWorkflow{w, err})
	return w, err
}

type compiledWorkflow struct {
	w   *workflow.Workflow
	err error
}

// workflowCompiles 缓存流程的编译结果。
// bounded: 条目数上限 maxWorkflowEntries，超过时整体清空。
var workflowCompiles = &resultMemo[compiledWorkflow]{max: maxWorkflowEntries}

const maxWorkflowEntries = 20000

// objectSummaries 是第 8 步按对象增量的部分（ADR-512）：dsl 在大应用增量检查时给出每个对象生成能力的输入指纹
// （App.CapabilityFingerprint），按指纹缓存 "该对象的能力（DraftObjectSpecs）逐个通过 registry.Check" 的结论与集合级摘要，
// 只为指纹变了的对象重新生成与检查。拿不到指纹（小应用、全量校验）、生成失败或有能力不通过时返回 ok=false，
// 由整应用链路生成并报告（错误文本与全量一致）。整应用的物理模型、建表计划、BI 视图、流程定义与集合级检查照常执行。
func objectSummaries(app *dsl.App) (out []registry.Summary, ok bool) {
	for _, o := range app.Objects {
		fp, ok := app.CapabilityFingerprint(o.Metadata.Name)
		if !ok {
			return nil, false
		}
		e, hit := objectSpecCache.get(fp)
		if !hit {
			e = objectSpecEntry{ok: true}
			specs, err := adapt.DraftObjectSpecs(app, []string{o.Metadata.Name})
			if err != nil {
				e.ok = false
			}
			for _, sp := range specs {
				if registry.Check(sp) != nil {
					e.ok = false
					break
				}
				e.sums = append(e.sums, registry.Summarize(sp))
			}
			objectSpecCache.put(fp, e)
		}
		if !e.ok {
			return nil, false
		}
		out = append(out, e.sums...)
	}
	return out, true
}

type objectSpecEntry struct {
	ok   bool
	sums []registry.Summary
}

// objectSpecCache 缓存 objectSummaries 每个对象的结论。
// bounded: 条目数上限 maxObjectSpecEntries，超过时整体清空（每条只有能力 ID 与暴露方式）。
var objectSpecCache = &resultMemo[objectSpecEntry]{}

const maxObjectSpecEntries = 100000

// resultMemo 是按输入哈希缓存的结论，条目数上限 max。
type resultMemo[V any] struct {
	mu  sync.Mutex
	m   map[[sha256.Size]byte]V
	max int // 0 时为 maxObjectSpecEntries
}

func (c *resultMemo[V]) get(k [sha256.Size]byte) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[k]
	return e, ok
}

func (c *resultMemo[V]) put(k [sha256.Size]byte, e V) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := c.max
	if n == 0 {
		n = maxObjectSpecEntries
	}
	if c.m == nil || len(c.m) >= n {
		c.m = map[[sha256.Size]byte]V{}
	}
	c.m[k] = e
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
