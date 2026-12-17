package dsl

import (
	"strings"
	"testing"
)

const convertSrc = `apiVersion: acme.example.com/v1alpha1   # 旧版本
kind: Role
metadata:
  name: sales
  id: rol_01JF8Z6X3T8ZK4MNT9Q2W7E4R5
spec: {}
---
apiVersion: "acme.example.com/v1"
kind: Role
metadata:
  name: viewer
`

// TestConvertVersion：中心辐射式转换（第 5.2.2 节）——只改每个资源 apiVersion 的版本部分，保留组名、注释与键顺序。
func TestConvertVersion(t *testing.T) {
	out, changed, ds := ConvertVersion([]byte(convertSrc), VersionV1)
	if ds.HasErrors() {
		t.Fatal(ds)
	}
	if !changed {
		t.Fatal("应报告已转换")
	}
	s := string(out)
	if !strings.Contains(s, "apiVersion: acme.example.com/v1   # 旧版本\n") || !strings.Contains(s, `apiVersion: "acme.example.com/v1"`) {
		t.Fatalf("转换结果:\n%s", s)
	}
	if strings.Contains(s, "v1alpha1") {
		t.Fatalf("仍有旧版本:\n%s", s)
	}
	// 已是目标版本时不变
	out2, changed, ds := ConvertVersion(out, VersionV1)
	if ds.HasErrors() || changed || string(out2) != s {
		t.Fatalf("幂等: %v %v", changed, ds)
	}
	// 反向转换（v1 → v1alpha1）
	back, changed, ds := ConvertVersion(out, VersionV1Alpha1)
	if ds.HasErrors() || !changed || strings.Count(string(back), "/v1alpha1") != 2 {
		t.Fatalf("反向转换: %v %v\n%s", changed, ds, back)
	}
}

func TestConvertVersionInvalid(t *testing.T) {
	if _, _, ds := ConvertVersion([]byte(convertSrc), "v9"); !ds.HasErrors() {
		t.Fatal("不支持的目标版本")
	}
	_, _, ds := ConvertVersion([]byte("apiVersion: acme.example.com/v0\nkind: Role\nmetadata: {name: a}\n"), VersionV1)
	if !ds.HasErrors() || ds[0].Code != CodeAPIVersion {
		t.Fatalf("不支持的源版本: %v", ds)
	}
}

func TestStorageVersion(t *testing.T) {
	if StorageVersion != VersionV1 {
		t.Fatal(StorageVersion)
	}
}
