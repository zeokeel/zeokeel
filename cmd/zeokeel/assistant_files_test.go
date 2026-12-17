package main

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

// 保存为记录附件的 cmd 适配（ADR-301）：多文件字段判定、内容 MIME 检测后原样转交。
func TestAttachFieldMultiple(t *testing.T) {
	in := []byte(`{"type":"object","properties":{"files":{"type":"array","items":{"type":"string"}},"cover":{"type":["string","null"]}}}`)
	if !attachFieldMultiple(in, "files") || attachFieldMultiple(in, "cover") || attachFieldMultiple(in, "none") || attachFieldMultiple(nil, "files") {
		t.Fatal("多文件字段判定错误")
	}
}

func TestSniffAttachMIME(t *testing.T) {
	body := "%PDF-1.4\n" + strings.Repeat("x", 5000)
	mime, r, err := sniffAttachMIME(strings.NewReader(body))
	if err != nil || mime != "application/pdf" {
		t.Fatalf("mime = %q %v", mime, err)
	}
	got, _ := io.ReadAll(r)
	if !bytes.Equal(got, []byte(body)) {
		t.Fatal("检测后内容应完整保留")
	}
	mime, _, _ = sniffAttachMIME(strings.NewReader("a,b\n1,2\n"))
	if !strings.HasPrefix(mime, "text/") {
		t.Fatalf("文本 mime = %q", mime)
	}
}
