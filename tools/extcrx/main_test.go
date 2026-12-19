package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	browserext "github.com/zeokeel/zeokeel/browser-extension"
)

// 没有私钥：跳过并说明（构建不失败，私钥不进仓库，ADR-475）。
func TestRunWithoutKeySkips(t *testing.T) {
	var out bytes.Buffer
	if err := run(options{out: t.TempDir()}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "跳过") || !strings.Contains(out.String(), envKeyFile) {
		t.Fatalf("应说明跳过原因与环境变量: %s", out.String())
	}
}

// 生成私钥（0600，不覆盖已有文件）→ 打包：输出 crx、update.xml 与扩展 ID。
func TestGenKeyAndPackage(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "ext.pem")
	var out bytes.Buffer
	if err := run(options{genKey: key}, &out); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(key); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("私钥文件权限应为 0600: %v %v", st, err)
	}
	if err := run(options{genKey: key}, &out); err == nil {
		t.Fatal("已有私钥文件时不应覆盖")
	}
	dist := filepath.Join(dir, "dist")
	out.Reset()
	if err := run(options{key: key, out: dist, updateURL: "https://paas.example.com/browser/ext/update.xml"}, &out); err != nil {
		t.Fatal(err)
	}
	pemBytes, _ := os.ReadFile(key)
	k, _ := browserext.ParsePrivateKey(pemBytes)
	id, _ := browserext.ExtensionID(&k.PublicKey)
	if !strings.Contains(out.String(), id) {
		t.Fatalf("应输出扩展 ID %s: %s", id, out.String())
	}
	crx := filepath.Join(dist, browserext.CRXFileName())
	b, err := os.ReadFile(crx)
	if err != nil || string(b[:4]) != "Cr24" {
		t.Fatalf("应生成 crx: %v", err)
	}
	xml, err := os.ReadFile(filepath.Join(dist, "update.xml"))
	if err != nil || !strings.Contains(string(xml), id) || !strings.Contains(string(xml), "https://paas.example.com/browser/ext/"+browserext.CRXFileName()) {
		t.Fatalf("update.xml: %s %v", xml, err)
	}
}
