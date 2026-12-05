// copyManifestIcon 的口径：清单声明的图标必须随包进产物，DSH 的插件元信息才读得到
// （缺失时 app-boot 的 iconOf 会把整条元信息报成 "icon must be a regular file"）。

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func writeFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCopyManifestIconCollectsDeclaredIcon(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()
	writeFile(t, filepath.Join(src, "icon.svg"), "<svg/>")
	copyManifestIcon(src, dst, manifest{Name: "p", Icon: "./icon.svg"})
	data, err := os.ReadFile(filepath.Join(dst, "icon.svg"))
	if err != nil || string(data) != "<svg/>" {
		t.Fatalf("icon.svg: %v %q", err, data)
	}
}

func TestCopyManifestIconKeepsNestedPath(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()
	writeFile(t, filepath.Join(src, "assets", "icon.png"), "png")
	copyManifestIcon(src, dst, manifest{Name: "p", Icon: "assets/icon.png"})
	if _, err := os.Stat(filepath.Join(dst, "assets", "icon.png")); err != nil {
		t.Fatal(err)
	}
}

// 没有声明图标时什么都不做，也不建目录。
func TestCopyManifestIconWithoutIcon(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()
	copyManifestIcon(src, dst, manifest{Name: "p"})
	entries, err := os.ReadDir(dst)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("dst 应保持空，实际 %d 项", len(entries))
	}
}

// 声明了但文件不在（或不是普通文件）时只跳过，不造出不存在的产物。
func TestCopyManifestIconMissingFile(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()
	writeFile(t, filepath.Join(src, "icon.svg"), "x")
	copyManifestIcon(src, dst, manifest{Name: "p", Icon: "./icon.svg"})
	if err := os.Remove(filepath.Join(src, "icon.svg")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dst, "icon.svg")); err != nil {
		t.Fatal(err)
	}
	copyManifestIcon(src, dst, manifest{Name: "p", Icon: "./icon.svg"})
	if _, err := os.Stat(filepath.Join(dst, "icon.svg")); !os.IsNotExist(err) {
		t.Fatalf("缺失的图标不应被收集：%v", err)
	}
}

// 运行时拒绝的清单值（绝对路径、带 scheme、跳出包目录）不收集。
func TestCopyManifestIconRejectsUnsafeValues(t *testing.T) {
	src := t.TempDir()
	writeFile(t, filepath.Join(src, "icon.svg"), "<svg/>")
	writeFile(t, filepath.Join(filepath.Dir(src), "outside.svg"), "<svg/>")
	for _, declared := range []string{"/etc/passwd", "https://example.test/icon.svg", "../outside.svg", "..", "assets/../../outside.svg"} {
		dst := t.TempDir()
		copyManifestIcon(src, dst, manifest{Name: "p", Icon: declared})
		entries, err := os.ReadDir(dst)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("%q 不应被收集，dst 实际 %d 项", declared, len(entries))
		}
	}
}
