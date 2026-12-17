package files

import "testing"

func TestContentDisposition(t *testing.T) {
	cases := []struct {
		inline bool
		name   string
		want   string
	}{
		{false, "合同.pdf", "attachment; filename*=UTF-8''%E5%90%88%E5%90%8C.pdf"},
		{false, `a "b";c.txt`, "attachment; filename*=UTF-8''a%20%22b%22%3Bc.txt"},
		{true, "x.png", "inline; filename*=UTF-8''x.png"},
		{false, "", "attachment; filename*=UTF-8''file"},
	}
	for _, c := range cases {
		if got := ContentDisposition(c.inline, c.name); got != c.want {
			t.Errorf("%q: %s", c.name, got)
		}
	}
}

func TestPreviewable(t *testing.T) {
	for _, m := range []string{"image/png", "image/jpeg", "image/gif", "image/webp", "application/pdf"} {
		if !Previewable(m) {
			t.Errorf("%s 应允许预览", m)
		}
	}
	for _, m := range []string{"image/svg+xml", "text/html", "text/xml", "application/xml", "text/plain", "application/octet-stream", ""} {
		if Previewable(m) {
			t.Errorf("%s 不得预览", m)
		}
	}
}

func TestSanitizeName(t *testing.T) {
	cases := map[string]string{
		"../../etc/passwd":  "passwd",
		`C:\Users\a\合同.pdf`: "合同.pdf",
		"a\x00b\nc.txt":     "abc.txt",
		"  ":                "file",
		".":                 "file",
		"..":                "file",
	}
	for in, want := range cases {
		if got := SanitizeName(in); got != want {
			t.Errorf("%q → %q，期望 %q", in, got, want)
		}
	}
	long := make([]rune, 300)
	for i := range long {
		long[i] = '字'
	}
	if got := []rune(SanitizeName(string(long) + ".pdf")); len(got) > 255 {
		t.Errorf("文件名应截断到 255 字符: %d", len(got))
	}
}
