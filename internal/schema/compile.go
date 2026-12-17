package schema

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
	"github.com/zeokeel/zeokeel/internal/schema/sysdb"
	"github.com/zeokeel/zeokeel/internal/snapshot"
	"github.com/zeokeel/zeokeel/internal/store"
)

// schema 注册到快照的产物键（第 3.8 节）。
const (
	ArtifactDSL        = "schema.dsl"        // *dsl.App：已校验的 DSL 资源
	ArtifactModel      = "schema.model"      // *physical.Model：物理模型
	ArtifactValidators = "schema.validators" // Validators：对象输入的已编译 JSON Schema
)

// Load 实现 snapshot.Loader：读取 current_state 指向的快照与已发布的 DSL。app 是应用引用：
// "<key>@test" 读取测试环境（Base.App 为应用 key，Base.Env = test，第 3.9 节）。
func (s *Service) Load(ctx context.Context, app string) (snapshot.Base, error) {
	var b snapshot.Base
	err := s.rw(ctx, app, uuid.Nil, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		st, err := sysdb.GetState(ctx, tx, n)
		if err != nil {
			return err
		}
		snap, err := sysdb.GetSnapshot(ctx, tx, n, st.SnapshotNo)
		if err != nil {
			return err
		}
		b = snapshot.Base{App: n.Key, Env: n.Env, No: st.SnapshotNo, Model: snap.Model}
		if st.PublishedVersionNo != nil {
			v, err := sysdb.GetVersion(ctx, tx, n, *st.PublishedVersionNo)
			if err != nil {
				return err
			}
			b.DSLVersion, b.Content, b.Sources = *st.PublishedVersionNo, v.Content, v.Sources
		}
		return nil
	})
	return b, err
}

// Compilers 返回 schema 注册到快照的编译器（顺序：DSL、物理模型、对象校验器）。
func (s *Service) Compilers() []snapshot.Compiler {
	return []snapshot.Compiler{dslCompiler{s}, modelCompiler{}, validatorCompiler{}}
}

type dslCompiler struct{ s *Service }

func (dslCompiler) Key() string { return ArtifactDSL }

// Compile 从 sources 重建类型化 DSL（已发布版本校验过，这里不再检查表达式）。
func (c dslCompiler) Compile(_ context.Context, b *snapshot.Build) (any, error) {
	if b.DSLVersion == 0 {
		return &dsl.App{Key: b.App}, nil
	}
	opts := dsl.Options{APIGroup: c.s.d.APIGroup, AppKey: b.App, Features: c.s.d.Features, Now: c.s.d.Now()}
	r := dsl.ValidateSource([]byte(JoinSources(b.Content, b.Sources)), opts)
	if r.App == nil {
		return nil, fmt.Errorf("已发布的 DSL 版本 %d 无法解析：%s", b.DSLVersion, r.Diagnostics.Errors().Error())
	}
	return r.App, nil
}

type modelCompiler struct{}

func (modelCompiler) Key() string { return ArtifactModel }

func (modelCompiler) Compile(_ context.Context, b *snapshot.Build) (any, error) {
	return physical.Unmarshal(b.Model)
}

// ObjectValidators 是一个对象的 create / update 输入校验器（第 10.4.4 节输入 Schema）。
type ObjectValidators struct {
	Create *jsonschema.Schema
	Update *jsonschema.Schema
}

// Validators 按对象名保存校验器。
type Validators map[string]*ObjectValidators

type validatorCompiler struct{}

func (validatorCompiler) Key() string { return ArtifactValidators }

func (validatorCompiler) Compile(_ context.Context, b *snapshot.Build) (any, error) {
	app, err := snapshot.ArtifactOf[*dsl.App](b, ArtifactDSL)
	if err != nil {
		return nil, err
	}
	out := make(Validators, len(app.Objects))
	for _, o := range app.Objects {
		ci, err := dsl.CreateInputSchema(o, nil)
		if err != nil {
			return nil, fmt.Errorf("对象 %s 的创建输入 Schema: %w", o.Metadata.Name, err)
		}
		ui, err := dsl.UpdateInputSchema(o, nil)
		if err != nil {
			return nil, fmt.Errorf("对象 %s 的更新输入 Schema: %w", o.Metadata.Name, err)
		}
		v := &ObjectValidators{}
		if v.Create, err = compileValidator(o.Metadata.Name+".create", ci.JSON); err != nil {
			return nil, err
		}
		if v.Update, err = compileValidator(o.Metadata.Name+".update", ui.JSON); err != nil {
			return nil, err
		}
		out[o.Metadata.Name] = v
	}
	return out, nil
}

// compileValidator 编译对象输入 Schema；按内容缓存（dsl.CompileJSONSchema），快照重建时未变的对象直接复用（第 3.8 节）。
func compileValidator(name string, raw json.RawMessage) (*jsonschema.Schema, error) {
	sch, err := dsl.CompileJSONSchema(raw)
	if err != nil {
		return nil, fmt.Errorf("编译 %s: %w", name, err)
	}
	return sch, nil
}
