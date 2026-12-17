package web

import (
	"strings"
	"testing"
	"testing/fstest"
)

func TestCheckBuild(t *testing.T) {
	page := &fstest.MapFile{Data: []byte("<!doctype html>")}
	cases := []struct {
		name    string
		fsys    fstest.MapFS
		wantErr string
	}{
		{"未构建前端（只有占位文件）", fstest.MapFS{".keep": {}}, ""},
		{"桌面端与移动端都已构建", fstest.MapFS{"index.html": page, "m/index.html": page}, ""},
		{"只构建了桌面端", fstest.MapFS{"index.html": page, "assets/a.js": page}, "移动端"},
		{"只构建了移动端", fstest.MapFS{"m/index.html": page}, "桌面端"},
	}
	for _, c := range cases {
		err := CheckBuild(c.fsys)
		if c.wantErr == "" && err != nil {
			t.Errorf("%s: err = %v", c.name, err)
		}
		if c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)) {
			t.Errorf("%s: err = %v，应包含 %q", c.name, err, c.wantErr)
		}
	}
}

// 内嵌的构建产物必须完整：桌面端已构建而移动端缺失时，所有 /m 路由都会返回 503（第 12.6 节、第 17.5 节）。
// 这里让 go test 大声失败，而不是发布一个移动端不可用的二进制。
func TestEmbeddedBuildComplete(t *testing.T) {
	if err := CheckBuild(Dist()); err != nil {
		t.Fatal(err)
	}
}
