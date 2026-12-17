package adapt

import (
	"context"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/authz"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/snapshot"
)

// 测试环境快照（Base.Env = test）：数据模型与权限策略使用 <sk> = <key>_test（第 6.20 节）。
func TestSnapshotCompilersTestEnv(t *testing.T) {
	app := fixtureApp(t, nil)
	var b *snapshot.Build
	arts := []snapshot.Compiler{constCompiler{schema.ArtifactDSL, app}, constCompiler{schema.ArtifactModel, fixtureModel(t, app)}, captureCompiler{&b}}
	if _, err := snapshot.Compile(context.Background(), snapshot.Base{App: fixtureKey, Env: contract.EnvTest, No: 3}, arts...); err != nil {
		t.Fatal(err)
	}
	v, err := (DataModelCompiler{}).Compile(context.Background(), b)
	if err != nil {
		t.Fatal(err)
	}
	if m := v.(*model.App); m.Key != fixtureKey || m.Env != contract.EnvTest || m.Schema() != "app_"+fixtureKey+"_test" {
		t.Fatalf("model = %s %s", m.Key, m.Schema())
	}
	pv, err := (AuthzCompiler{Engine: newChecker().Engine}).Compile(context.Background(), b)
	if err != nil {
		t.Fatal(err)
	}
	p := pv.(*authz.Policy)
	if p.Env != contract.EnvTest {
		t.Fatalf("policy env = %q", p.Env)
	}
	for _, o := range p.ObjectNames() {
		if s, ok := p.Object(o); ok && !strings.Contains(s.Table, "_test") {
			t.Fatalf("表应在测试 schema：%s", s.Table)
		}
	}
}
