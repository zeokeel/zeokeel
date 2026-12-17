package main

import (
	"strings"
	"testing"
)

const mod = "github.com/zeokeel/zeokeel"

func TestDownwardImportAllowed(t *testing.T) {
	pkgs := []Package{{ImportPath: mod + "/internal/data", Imports: []string{mod + "/internal/store", mod + "/internal/expr", "fmt"}}}
	if v := Check(mod, pkgs); len(v) != 0 {
		t.Fatalf("unexpected %v", v)
	}
}

func TestSameLayerImportRejected(t *testing.T) {
	pkgs := []Package{{ImportPath: mod + "/internal/data", Imports: []string{mod + "/internal/authz"}}}
	v := Check(mod, pkgs)
	if len(v) != 1 || !strings.Contains(v[0], "data -> authz") {
		t.Fatalf("got %v", v)
	}
}

func TestUpwardImportRejectedIncludingSubpackagesAndTests(t *testing.T) {
	pkgs := []Package{{ImportPath: mod + "/internal/store/sub", TestImports: []string{mod + "/internal/registry/x"}}}
	if v := Check(mod, pkgs); len(v) != 1 {
		t.Fatalf("got %v", v)
	}
}

func TestSamePackageSubpackagesAllowed(t *testing.T) {
	pkgs := []Package{{ImportPath: mod + "/internal/schema/migrate", Imports: []string{mod + "/internal/schema/dsl"}}}
	if v := Check(mod, pkgs); len(v) != 0 {
		t.Fatalf("got %v", v)
	}
}

func TestUnknownInternalPackageRejected(t *testing.T) {
	pkgs := []Package{{ImportPath: mod + "/internal/mystery"}}
	if v := Check(mod, pkgs); len(v) != 1 || !strings.Contains(v[0], "未登记") {
		t.Fatalf("got %v", v)
	}
}

func TestCmdUnrestricted(t *testing.T) {
	pkgs := []Package{{ImportPath: mod + "/cmd/zeokeel", Imports: []string{mod + "/internal/web", mod + "/internal/store"}}}
	if v := Check(mod, pkgs); len(v) != 0 {
		t.Fatalf("got %v", v)
	}
}

func TestFacilityMayImportRunAndContract(t *testing.T) {
	pkgs := []Package{{ImportPath: mod + "/internal/store", Imports: []string{mod + "/internal/run", mod + "/internal/contract"}}}
	if v := Check(mod, pkgs); len(v) != 0 {
		t.Fatalf("got %v", v)
	}
}

// 第 3.3 节：用户隔离运行时相关的独立包已登记层次（sandbox/browser；agent/billing/skill 未拆包、实现于 platform，不登记）。
func TestAgentPlatformLayers(t *testing.T) {
	for _, name := range []string{"sandbox", "browser"} {
		pkgs := []Package{{ImportPath: mod + "/internal/" + name}}
		if v := Check(mod, pkgs); len(v) != 0 {
			t.Fatalf("%s 未登记在第 3.3 节层次表：%v", name, v)
		}
	}
}

// httpx 是第 5 层设施：第 1 层的 httpapi/auth/oauth/botweb 可向下 import，同层 import 被拒绝。
func TestHttpxFacilityLayer(t *testing.T) {
	for _, from := range []string{"httpapi", "auth", "oauth", "botweb"} {
		pkgs := []Package{{ImportPath: mod + "/internal/" + from, Imports: []string{mod + "/internal/httpx"}}}
		if v := Check(mod, pkgs); len(v) != 0 {
			t.Fatalf("%s 向下 import httpx 应允许：%v", from, v)
		}
	}
	same := []Package{{ImportPath: mod + "/internal/httpx", Imports: []string{mod + "/internal/store"}}}
	if v := Check(mod, same); len(v) != 1 || !strings.Contains(v[0], "httpx -> store") {
		t.Fatalf("httpx 同层 import 应被拒绝：%v", v)
	}
}

// sandbox 属第 5 层设施，可向下 import contract 与 run；platform（第 3 层，承载 Agent 运行时）import sandbox（第 5 层）
// 是合法的向下 import，archcheck 不拦——第 3.3 节已将其登记为已知例外（未按规则 2 抽接口）。
// 此处断言层次判定本身。
func TestSandboxLayerRelations(t *testing.T) {
	ok := []Package{{ImportPath: mod + "/internal/sandbox", Imports: []string{mod + "/internal/contract", mod + "/internal/run"}}}
	if v := Check(mod, ok); len(v) != 0 {
		t.Fatalf("sandbox 向下 import 应允许：%v", v)
	}
	down := []Package{{ImportPath: mod + "/internal/platform", Imports: []string{mod + "/internal/sandbox"}}}
	if v := Check(mod, down); len(v) != 0 {
		t.Fatalf("platform 向下 import sandbox 应允许：%v", v)
	}
	// 反向：sandbox 不能 import 领域包
	up := []Package{{ImportPath: mod + "/internal/sandbox", Imports: []string{mod + "/internal/platform"}}}
	if v := Check(mod, up); len(v) != 1 || !strings.Contains(v[0], "sandbox -> platform") {
		t.Fatalf("sandbox 向上 import platform 应被拒绝：%v", v)
	}
}
