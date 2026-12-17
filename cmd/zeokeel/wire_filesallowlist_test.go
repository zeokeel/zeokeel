package main

import (
	"context"
	"errors"
	"slices"
	"testing"
)

type fakeMIMEOverride struct {
	l   []string
	err error
}

func (f fakeMIMEOverride) FileMIMEAllowlist(context.Context) ([]string, error) { return f.l, f.err }

// 附件 MIME 白名单：platform.setting 的 files.mime_allowlist 覆盖配置文件默认值（第 13.1.3 节）。
func TestFilesAllowlist(t *testing.T) {
	def := []string{"image/png"}
	got, err := filesAllowlist(def, fakeMIMEOverride{})(t.Context())
	if err != nil || !slices.Equal(got, def) {
		t.Fatalf("未覆盖: %v %v", got, err)
	}
	got, err = filesAllowlist(def, fakeMIMEOverride{l: []string{"application/pdf"}})(t.Context())
	if err != nil || !slices.Equal(got, []string{"application/pdf"}) {
		t.Fatalf("覆盖: %v %v", got, err)
	}
	got, err = filesAllowlist(def, fakeMIMEOverride{l: []string{}})(t.Context())
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("空数组覆盖: %#v %v", got, err)
	}
	if _, err := filesAllowlist(def, fakeMIMEOverride{err: errors.New("x")})(t.Context()); err == nil {
		t.Fatal("应返回错误")
	}
}
