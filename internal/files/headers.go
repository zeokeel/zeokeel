package files

import (
	"net/http"
	"path"
	"strings"
	"unicode"
)

// previewMIME 是允许 inline 预览的类型（第 13.1.5 节）：PNG、JPEG、GIF、WebP（不含 SVG）与 PDF。
// bounded: 只读常量表，初始化后不再写入。
var previewMIME = map[string]bool{
	"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true, "application/pdf": true,
}

// Previewable 报告该 MIME 是否允许 Content-Disposition: inline。
func Previewable(mime string) bool {
	return previewMIME[baseMIME(mime)]
}

func baseMIME(m string) string {
	if i := strings.IndexByte(m, ';'); i >= 0 {
		m = m[:i]
	}
	return strings.ToLower(strings.TrimSpace(m))
}

// ContentDisposition 返回 attachment（或 inline）; filename*=UTF-8”<RFC 5987 编码的文件名>。
func ContentDisposition(inline bool, name string) string {
	kind := "attachment"
	if inline {
		kind = "inline"
	}
	if name == "" {
		name = "file"
	}
	var b strings.Builder
	b.WriteString(kind)
	b.WriteString("; filename*=UTF-8''")
	const hex = "0123456789ABCDEF"
	for _, c := range []byte(name) {
		if isAttrChar(c) {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&15])
	}
	return b.String()
}

// isAttrChar 是 RFC 5987 的 attr-char。
func isAttrChar(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		return true
	}
	return strings.IndexByte("!#$&+-.^_`|~", c) >= 0
}

// maxNameRunes 是清洗后文件名的最大字符数。
const maxNameRunes = 255

// SanitizeName 清洗原始文件名：去掉路径部分与控制字符，截断到 255 字符；为空时为 "file"。
func SanitizeName(name string) string {
	name = strings.ReplaceAll(name, `\`, "/")
	name = path.Base(name)
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == unicode.ReplacementChar {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." || name == "/" {
		return "file"
	}
	if r := []rune(name); len(r) > maxNameRunes {
		ext := []rune(path.Ext(name))
		if len(ext) > 16 {
			ext = nil
		}
		name = string(r[:maxNameRunes-len(ext)]) + string(ext)
	}
	return name
}

// setDownloadHeaders 设置下载响应头（第 13.1.5 节，两种部署方式相同）。
func setDownloadHeaders(h http.Header, inline bool, name, mime string) {
	h.Set("Content-Disposition", ContentDisposition(inline, name))
	h.Set("Content-Type", mime)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	h.Set("Cross-Origin-Resource-Policy", "same-site")
	h.Set("Cache-Control", "private, no-store")
}
