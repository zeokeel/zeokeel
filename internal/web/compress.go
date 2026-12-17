package web

import (
	"bytes"
	"compress/gzip"
	"strconv"
	"strings"
)

// 静态资源 gzip 压缩（规格第 12.2 节）：内嵌构建产物不可变，每个资源只压缩一次并缓存在内存中。
// 构建时 vite 插件（web/scripts/vite-precompress.ts）在资源旁生成同名 .gz，优先使用它，
// 启动与首次请求都不做压缩；缺少 .gz 时（如测试夹具、public/ 目录中的文件）在首次请求时压缩一次。
const (
	// minCompressSize 以下的资源不压缩：收益小于 gzip 头部与 CPU 开销。
	minCompressSize = 1024
	// precompressedExt 是构建时预压缩文件的扩展名（与 vite 插件一致）。
	precompressedExt = ".gz"
)

// compressibleType 报告 Content-Type 是否值得压缩；图片、字体（woff2）、压缩包等已压缩格式不压缩。
func compressibleType(ct string) bool {
	mt, _, _ := strings.Cut(ct, ";")
	mt = strings.TrimSpace(strings.ToLower(mt))
	if strings.HasPrefix(mt, "text/") {
		return true
	}
	switch mt {
	case "application/javascript", "application/json", "application/manifest+json", "application/xml",
		"image/svg+xml", "application/wasm", "font/ttf", "font/otf", "application/vnd.ms-fontobject":
		return true
	}
	return false
}

// gzipped 返回资源的 gzip 表示（只计算一次）；不值得压缩时返回 nil。
func (a *asset) gzipped() []byte {
	if !a.compressible {
		return nil
	}
	a.gzOnce.Do(func() {
		z := a.pre
		if z == nil {
			var buf bytes.Buffer
			zw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression) // 级别为常量，不会出错
			_, _ = zw.Write(a.data)                                  // 写入内存缓冲区不会出错
			if zw.Close() != nil {
				return
			}
			z = buf.Bytes()
		}
		// 压缩率不足 10% 时直接发原文
		if len(z) < len(a.data)*9/10 {
			a.gz = z
		}
	})
	return a.gz
}

// gzipETag 是 gzip 表示的强 ETag：与原文的 ETag 不同（两种表示的字节不同）。
func (a *asset) gzipETag() string { return strings.TrimSuffix(a.etag, `"`) + `-gz"` }

// acceptsGzip 解析 Accept-Encoding：gzip（或 x-gzip）的 q 值大于 0 时接受；未列出 gzip 时看 "*"。
func acceptsGzip(header string) bool {
	star := false
	for _, part := range strings.Split(header, ",") {
		name, params, _ := strings.Cut(part, ";")
		name = strings.ToLower(strings.TrimSpace(name))
		q := 1.0
		for _, p := range strings.Split(params, ";") {
			k, v, ok := strings.Cut(strings.TrimSpace(p), "=")
			if ok && strings.EqualFold(strings.TrimSpace(k), "q") {
				f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
				if err != nil {
					f = 0
				}
				q = f
			}
		}
		switch name {
		case "gzip", "x-gzip":
			return q > 0
		case "*":
			star = q > 0
		}
	}
	return star
}
