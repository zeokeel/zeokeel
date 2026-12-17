package web

import (
	"bytes"
	"compress/gzip"
	"io"
	"io/fs"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
)

// bigJS 是足够大、可压缩的脚本（小于压缩阈值的文件不压缩）。
var bigJS = []byte(strings.Repeat("export const x = 'hello world';\n", 200))

func gz(t *testing.T, b []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	_, _ = zw.Write(b)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func gunzip(t *testing.T, b []byte) []byte {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("响应不是 gzip: %v", err)
	}
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func compressFS(t *testing.T) fstest.MapFS {
	fsys := fixtureFS()
	fsys["assets/big-aaa.js"] = &fstest.MapFile{Data: bigJS}
	fsys["assets/pre-bbb.js"] = &fstest.MapFile{Data: bigJS}
	// 构建时预压缩的同名 .gz（vite 插件生成）：优先使用，不在启动时重新压缩
	fsys["assets/pre-bbb.js.gz"] = &fstest.MapFile{Data: gz(t, bigJS)}
	fsys["assets/logo-ccc.png"] = &fstest.MapFile{Data: bytes.Repeat([]byte{0x89, 'P', 'N', 'G'}, 1000)}
	fsys["index.html"] = &fstest.MapFile{Data: append([]byte(`<!doctype html><html><head></head><body><div id="root"></div>`), bytes.Repeat([]byte("<!-- pad -->"), 200)...)}
	return fsys
}

func TestGzipServedWhenAccepted(t *testing.T) {
	h := newTestHandler(t, Options{FS: compressFS(t)})
	for _, target := range []string{"/assets/big-aaa.js", "/assets/pre-bbb.js", "/", "/apps/crm"} {
		rec := do(t, h, http.MethodGet, target, map[string]string{"Accept-Encoding": "gzip, deflate, br"})
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: code = %d", target, rec.Code)
		}
		if ce := rec.Header().Get("Content-Encoding"); ce != "gzip" {
			t.Fatalf("%s: Content-Encoding = %q", target, ce)
		}
		if v := rec.Header().Values("Vary"); !containsToken(v, "Accept-Encoding") {
			t.Fatalf("%s: Vary = %q", target, v)
		}
		body := gunzip(t, rec.Body.Bytes())
		if target == "/assets/big-aaa.js" || target == "/assets/pre-bbb.js" {
			if !bytes.Equal(body, bigJS) {
				t.Fatalf("%s: 解压后内容不一致", target)
			}
			if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/javascript") {
				t.Fatalf("%s: Content-Type = %q", target, ct)
			}
			if cc := rec.Header().Get("Cache-Control"); cc != cacheImmutable {
				t.Fatalf("%s: Cache-Control = %q", target, cc)
			}
		}
		if cl := rec.Header().Get("Content-Length"); cl != "" && cl != strconv.Itoa(rec.Body.Len()) {
			t.Fatalf("%s: Content-Length = %s, body = %d", target, cl, rec.Body.Len())
		}
	}
}

func containsToken(values []string, tok string) bool {
	for _, v := range values {
		for _, p := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(p), tok) {
				return true
			}
		}
	}
	return false
}

func TestIdentityWhenGzipNotAccepted(t *testing.T) {
	h := newTestHandler(t, Options{FS: compressFS(t)})
	for _, ae := range []string{"", "identity", "br", "gzip;q=0", "deflate, gzip;q=0.0"} {
		rec := do(t, h, http.MethodGet, "/assets/big-aaa.js", map[string]string{"Accept-Encoding": ae})
		if ce := rec.Header().Get("Content-Encoding"); ce != "" {
			t.Fatalf("Accept-Encoding %q: Content-Encoding = %q", ae, ce)
		}
		if !bytes.Equal(rec.Body.Bytes(), bigJS) {
			t.Fatalf("Accept-Encoding %q: body 不是原文", ae)
		}
		// 可压缩资源无论是否压缩都声明 Vary，避免共享缓存把 gzip 版本发给不支持的客户端
		if v := rec.Header().Values("Vary"); !containsToken(v, "Accept-Encoding") {
			t.Fatalf("Accept-Encoding %q: Vary = %q", ae, v)
		}
	}
	for _, ae := range []string{"GZIP", "*", "gzip;q=0.5, identity"} {
		rec := do(t, h, http.MethodGet, "/assets/big-aaa.js", map[string]string{"Accept-Encoding": ae})
		if ce := rec.Header().Get("Content-Encoding"); ce != "gzip" {
			t.Fatalf("Accept-Encoding %q: Content-Encoding = %q", ae, ce)
		}
	}
}

func TestPrecompressedSiblingNotServedDirectly(t *testing.T) {
	h := newTestHandler(t, Options{FS: compressFS(t)})
	if rec := do(t, h, http.MethodGet, "/assets/pre-bbb.js.gz", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("code = %d, want 404", rec.Code)
	}
}

func TestIncompressibleAndSmallNotCompressed(t *testing.T) {
	h := newTestHandler(t, Options{FS: compressFS(t)})
	for _, target := range []string{"/assets/logo-ccc.png", "/assets/index-abc123.js"} {
		rec := do(t, h, http.MethodGet, target, map[string]string{"Accept-Encoding": "gzip"})
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: code = %d", target, rec.Code)
		}
		if ce := rec.Header().Get("Content-Encoding"); ce != "" {
			t.Fatalf("%s: Content-Encoding = %q", target, ce)
		}
	}
}

func TestGzipETagDiffersAndConditional(t *testing.T) {
	h := newTestHandler(t, Options{FS: compressFS(t)})
	plain := do(t, h, http.MethodGet, "/assets/big-aaa.js", nil).Header().Get("ETag")
	rec := do(t, h, http.MethodGet, "/assets/big-aaa.js", map[string]string{"Accept-Encoding": "gzip"})
	zipped := rec.Header().Get("ETag")
	if plain == "" || zipped == "" || plain == zipped {
		t.Fatalf("ETag 原文 %q，gzip %q：两种表示的强 ETag 必须不同", plain, zipped)
	}
	rec = do(t, h, http.MethodGet, "/assets/big-aaa.js", map[string]string{"Accept-Encoding": "gzip", "If-None-Match": zipped})
	if rec.Code != http.StatusNotModified {
		t.Fatalf("code = %d, want 304", rec.Code)
	}
	// 用 gzip 表示的 ETag 请求原文：不得 304
	rec = do(t, h, http.MethodGet, "/assets/big-aaa.js", map[string]string{"If-None-Match": zipped})
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200", rec.Code)
	}
}

func TestGzipHead(t *testing.T) {
	h := newTestHandler(t, Options{FS: compressFS(t)})
	rec := do(t, h, http.MethodHead, "/assets/big-aaa.js", map[string]string{"Accept-Encoding": "gzip"})
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Fatalf("code = %d, body = %d", rec.Code, rec.Body.Len())
	}
	if ce := rec.Header().Get("Content-Encoding"); ce != "gzip" {
		t.Fatalf("Content-Encoding = %q", ce)
	}
}

func TestMobileAssetsGzip(t *testing.T) {
	fsys := compressFS(t)
	fsys["m/index.html"] = &fstest.MapFile{Data: []byte(`<!doctype html><div data-app="mobile"></div>`)}
	fsys["m/assets/app-ddd.js"] = &fstest.MapFile{Data: bigJS}
	h := newTestHandler(t, Options{FS: fsys})
	rec := do(t, h, http.MethodGet, "/m/assets/app-ddd.js", map[string]string{"Accept-Encoding": "gzip"})
	if ce := rec.Header().Get("Content-Encoding"); ce != "gzip" {
		t.Fatalf("Content-Encoding = %q", ce)
	}
	if !bytes.Equal(gunzip(t, rec.Body.Bytes()), bigJS) {
		t.Fatal("解压后内容不一致")
	}
}

// 内嵌构建产物：入口脚本以 gzip 发送，且使用构建时预压缩的 .gz（启动时不压缩）。未构建前端时跳过。
func TestEmbeddedEntryServedGzip(t *testing.T) {
	idx, err := fs.ReadFile(Dist(), "index.html")
	if err != nil {
		t.Skip("前端未构建")
	}
	m := regexp.MustCompile(`src="/(assets/[^"]+\.js)"`).FindSubmatch(idx)
	if m == nil {
		t.Fatalf("index.html 中没有入口脚本")
	}
	h, err := New(Options{})
	if err != nil {
		t.Fatal(err)
	}
	a := h.assets[string(m[1])]
	if a == nil || a.pre == nil {
		t.Fatalf("%s 缺少构建时预压缩的 .gz（web/apps/console/build/precompress.ts）", m[1])
	}
	rec := do(t, h, http.MethodGet, "/"+string(m[1]), map[string]string{"Accept-Encoding": "gzip, br"})
	if rec.Header().Get("Content-Encoding") != "gzip" || !bytes.Equal(gunzip(t, rec.Body.Bytes()), a.data) {
		t.Fatalf("入口脚本未以 gzip 发送：Content-Encoding = %q", rec.Header().Get("Content-Encoding"))
	}
	t.Logf("%s：原始 %d 字节，gzip %d 字节", m[1], len(a.data), rec.Body.Len())
}
