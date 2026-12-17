package bundle

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
)

const appSrc = `apiVersion: paas.old.example/v1alpha1
kind: Application
metadata:
  name: crm
  id: app_01
spec:
  displayName: 客户管理
---
apiVersion: paas.old.example/v1alpha1
kind: Object
metadata:
  name: customer
  id: obj_01
spec:
  fields: []
`

func TestEncodeDecodeRoundTrip(t *testing.T) {
	at := time.Date(2026, 12, 11, 8, 0, 0, 0, time.UTC)
	b := New("crm", "客户管理", "paas.old.example", 3, appSrc, at)
	raw, err := Encode(b)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || m["format"] != Format {
		t.Fatalf("导出包为 JSON 文本且带 format: %s", raw)
	}
	got, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.App.Key != "crm" || got.App.Name != "客户管理" || got.VersionNo != 3 || got.DSL != appSrc || !got.ExportedAt.Equal(at) {
		t.Fatalf("往返: %+v", got)
	}
}

func wantInvalid(t *testing.T, raw string, contains string) {
	t.Helper()
	_, err := Decode([]byte(raw))
	ce := contract.AsError(err)
	if err == nil || ce.Code != contract.CodeValidationFailed || !strings.Contains(ce.Message, contains) {
		t.Fatalf("%q 应为 validation_failed（含 %q）: %v", raw, contains, err)
	}
}

func TestDecodeRejects(t *testing.T) {
	enc := func(f func(*Bundle)) string {
		b := New("crm", "x", "g.example", 1, appSrc, time.Now())
		f(b)
		raw, _ := Encode(b)
		return string(raw)
	}
	wantInvalid(t, "not json", "不是有效的导出包")
	wantInvalid(t, enc(func(b *Bundle) { b.Format = "zeokeel.app-bundle/v9" }), "格式")
	wantInvalid(t, enc(func(b *Bundle) { b.DSL = "" }), "DSL")
	wantInvalid(t, enc(func(b *Bundle) { b.DSL = "kind: [" }), "DSL")
	wantInvalid(t, enc(func(b *Bundle) { b.DSL = strings.SplitN(appSrc, "---\n", 2)[1] }), "Application")
	wantInvalid(t, enc(func(b *Bundle) { b.DSL = appSrc + "---\n" + strings.SplitN(appSrc, "---\n", 2)[0] }), "Application")
}

// 导入：组名改写为本部署的组名，应用 key 改为新 key（第 5.2.4 节）。
func TestSource(t *testing.T) {
	b := New("crm", "x", "paas.old.example", 1, appSrc, time.Now())
	src, err := b.Source("crmcopy", "paas.new.example")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	if strings.Contains(s, "paas.old.example") || !strings.Contains(s, "apiVersion: paas.new.example/v1alpha1") {
		t.Fatalf("组名未改写: %s", s)
	}
	if !strings.Contains(s, "name: crmcopy") || !strings.Contains(s, "name: customer") {
		t.Fatalf("应用 key 未改写: %s", s)
	}
}
