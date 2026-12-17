package web

import (
	"io/fs"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
)

// pwaFS：桌面端与移动端产物 + 可安装应用所需的文件（第 12.14 节，ADR-433）。
func pwaFS() fstest.MapFS {
	fsys := mobileFS()
	fsys["manifest.webmanifest"] = &fstest.MapFile{Data: []byte(`{"name":"ZeoKeel","start_url":"/","scope":"/","display":"standalone"}`)}
	fsys["sw.js"] = &fstest.MapFile{Data: []byte(`// v1` + "\n" + `self.addEventListener("message",()=>{})`)}
	fsys["icons/icon-192.png"] = &fstest.MapFile{Data: []byte("\x89PNG\r\n\x1a\n0000")}
	fsys["m/manifest.webmanifest"] = &fstest.MapFile{Data: []byte(`{"name":"ZeoKeel","start_url":"/m/","scope":"/m/","display":"standalone"}`)}
	fsys["m/sw.js"] = &fstest.MapFile{Data: []byte(`// m1` + "\n" + `self.addEventListener("message",()=>{})`)}
	return fsys
}

// manifest 用 application/manifest+json（不依赖系统的 mime.types），每次重新验证（ETag），带主站安全响应头。
func TestManifestContentTypeAndCache(t *testing.T) {
	h := newTestHandler(t, Options{FS: pwaFS()})
	for _, target := range []string{"/manifest.webmanifest", "/m/manifest.webmanifest"} {
		rec := do(t, h, http.MethodGet, target, map[string]string{"User-Agent": iPhoneUA})
		if rec.Code != http.StatusOK {
			t.Fatalf("%s code = %d", target, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/manifest+json" {
			t.Errorf("%s Content-Type = %q", target, ct)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
			t.Errorf("%s Cache-Control = %q", target, cc)
		}
		if rec.Header().Get("ETag") == "" {
			t.Errorf("%s 缺少 ETag", target)
		}
		if rec.Header().Get("Content-Security-Policy") != wantCSP {
			t.Errorf("%s 缺少主站 CSP", target)
		}
		if !strings.Contains(rec.Body.String(), `"display":"standalone"`) {
			t.Errorf("%s body = %q", target, rec.Body.String())
		}
	}
}

// Service Worker 脚本：JavaScript 类型、每次重新验证，绝不能是 immutable（否则新版本发布后浏览器拿不到新的 sw.js）。
func TestServiceWorkerNeverImmutable(t *testing.T) {
	h := newTestHandler(t, Options{FS: pwaFS()})
	for _, target := range []string{"/sw.js", "/m/sw.js"} {
		rec := do(t, h, http.MethodGet, target, map[string]string{"Service-Worker": "script"})
		if rec.Code != http.StatusOK {
			t.Fatalf("%s code = %d", target, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "text/javascript; charset=utf-8" {
			t.Errorf("%s Content-Type = %q", target, ct)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
			t.Errorf("%s Cache-Control = %q", target, cc)
		}
		if rec.Header().Get("Content-Security-Policy") != wantCSP {
			t.Errorf("%s 缺少主站 CSP", target)
		}
	}
}

// 图标不带内容哈希：重新验证；缺失的 sw.js 返回 404，不回退到 index.html（否则注册会把 HTML 当脚本）。
func TestPWAIconsAndMissingWorker(t *testing.T) {
	h := newTestHandler(t, Options{FS: pwaFS()})
	rec := do(t, h, http.MethodGet, "/icons/icon-192.png", nil)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" || rec.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("icon code=%d type=%q cache=%q", rec.Code, rec.Header().Get("Content-Type"), rec.Header().Get("Cache-Control"))
	}
	h2 := newTestHandler(t, Options{FS: mobileFS()})
	for _, target := range []string{"/sw.js", "/m/sw.js", "/manifest.webmanifest"} {
		if rec := do(t, h2, http.MethodGet, target, nil); rec.Code != http.StatusNotFound {
			t.Errorf("%s code = %d，want 404", target, rec.Code)
		}
	}
}

// 内嵌的构建产物（已构建时）：两端的入口页都声明 manifest，manifest 与 Service Worker 脚本存在（第 12.14 节）。
func TestEmbeddedPWAFiles(t *testing.T) {
	d := Dist()
	if _, err := fs.Stat(d, indexFile); err != nil {
		t.Skip("前端未构建")
	}
	for page, files := range map[string][]string{
		indexFile:   {"manifest.webmanifest", "sw.js", "icons/icon-192.png", "icons/icon-512.png", "icons/maskable-512.png", "icons/apple-touch-icon.png"},
		mobileIndex: {"m/manifest.webmanifest", "m/sw.js"},
	} {
		b, err := fs.ReadFile(d, page)
		if err != nil {
			t.Fatalf("读取 %s: %v", page, err)
		}
		if !strings.Contains(string(b), `rel="manifest"`) {
			t.Errorf("%s 没有声明 manifest", page)
		}
		for _, f := range files {
			if _, err := fs.Stat(d, f); err != nil {
				t.Errorf("缺少 %s", f)
			}
		}
	}
}
