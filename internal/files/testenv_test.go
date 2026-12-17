package files

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 第 6.20.4 节：测试环境附件放在 apps/<key>/test/ 下；删除测试环境附件只删该前缀。
func TestObjectKeyTestEnv(t *testing.T) {
	sha := strings.Repeat("ab", 32)
	k := ObjectKey{App: "crm@test", SHA256: sha}
	if err := k.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := k.rel(); got != "apps/crm/test/ab/"+sha {
		t.Fatal(got)
	}
	if got := (ObjectKey{App: "crm", SHA256: sha}).rel(); got != "apps/crm/ab/"+sha {
		t.Fatal(got)
	}
	if err := (ObjectKey{App: "crm@prod", SHA256: sha}).Validate(); err == nil {
		t.Fatal("未知环境应拒绝")
	}
	dir := t.TempDir()
	s, err := NewLocalStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, app := range []string{"crm", "crm@test"} {
		if err := s.Put(ctx, ObjectKey{App: app, SHA256: sha}, strings.NewReader("x"), 1); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DeleteApp(ctx, "crm@test"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "apps/crm/test")); !os.IsNotExist(err) {
		t.Fatal("测试环境附件应删除")
	}
	if ok, _ := s.Exists(ctx, ObjectKey{App: "crm", SHA256: sha}); !ok {
		t.Fatal("正式版附件不应受影响")
	}
}

// 测试环境的附件能力与正式版同 ID（按 key），处理函数使用应用引用。
func TestSpecsTestEnvRef(t *testing.T) {
	s := &Service{}
	for _, sp := range s.Specs("crm@test") {
		if !strings.HasPrefix(sp.ID, "crm.file.") || sp.App != "crm" || strings.Contains(strings.Join(sp.Scopes, ","), "@") {
			t.Fatalf("%s %s %v", sp.ID, sp.App, sp.Scopes)
		}
	}
	if _, _, ok := pathIDOf("crm@test", "01900000-0000-7000-8000-000000000001"); !ok {
		t.Fatal("下载路径应接受测试环境引用")
	}
	if _, _, ok := pathIDOf("crm@x", "01900000-0000-7000-8000-000000000001"); ok {
		t.Fatal("非法引用")
	}
}
