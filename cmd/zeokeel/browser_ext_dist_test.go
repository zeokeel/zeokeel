package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	browserext "github.com/zeokeel/zeokeel/browser-extension"
)

func extDistGet(t *testing.T, h http.Handler, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

// 企业统一部署（第 21.10.1 节，ADR-475）：配置签名私钥后提供 update.xml、签名 crx 与给管理端的 deploy.json。
func TestBrowserExtDistServesSignedPackage(t *testing.T) {
	key := filepath.Join(t.TempDir(), "ext.pem")
	pemBytes, err := browserext.GeneratePrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(key, pemBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	k, _ := browserext.ParsePrivateKey(pemBytes)
	id, _ := browserext.ExtensionID(&k.PublicKey)
	h := newBrowserExtDist(key, "https://paas.example.com/")

	rec := extDistGet(t, h, http.MethodGet, "/browser/ext/update.xml")
	body := rec.Body.String()
	crxURL := "https://paas.example.com/browser/ext/" + browserext.CRXFileName()
	if rec.Code != http.StatusOK || !strings.Contains(body, `appid="`+id+`"`) || !strings.Contains(body, `codebase="`+crxURL+`"`) ||
		!strings.Contains(rec.Header().Get("Content-Type"), "xml") {
		t.Fatalf("update.xml: %d %s %v", rec.Code, body, rec.Header())
	}
	rec = extDistGet(t, h, http.MethodGet, "/browser/ext/"+browserext.CRXFileName())
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Body.String(), "Cr24") || rec.Header().Get("Content-Type") != "application/x-chrome-extension" {
		t.Fatalf("crx: %d %v", rec.Code, rec.Header())
	}
	rec = extDistGet(t, h, http.MethodGet, "/browser/ext/deploy.json")
	var info map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	if info["available"] != true || info["extensionId"] != id || info["updateUrl"] != "https://paas.example.com/browser/ext/update.xml" ||
		info["crxUrl"] != crxURL || info["version"] != browserext.Version() || info["platformUrl"] != "https://paas.example.com" {
		t.Fatalf("deploy.json: %v", info)
	}
	if di := h.deployInfo(); !di.Available || di.ExtensionID != id || di.CRXURL != crxURL || di.PlatformURL != "https://paas.example.com" {
		t.Fatalf("deployInfo: %+v", di)
	}
	if rec := extDistGet(t, h, http.MethodPost, "/browser/ext/update.xml"); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST 应 405: %d", rec.Code)
	}
	if rec := extDistGet(t, h, http.MethodGet, "/browser/ext/other.crx"); rec.Code != http.StatusNotFound {
		t.Fatalf("未知文件应 404: %d", rec.Code)
	}
}

// 没有配置私钥或私钥不可用：update.xml / crx 404，deploy.json 说明原因（不泄露私钥路径）。
func TestBrowserExtDistUnavailable(t *testing.T) {
	bad := filepath.Join(t.TempDir(), "bad.pem")
	_ = os.WriteFile(bad, []byte("x"), 0o600)
	for name, h := range map[string]http.Handler{
		"未配置":  newBrowserExtDist("", "https://paas.example.com"),
		"不存在":  newBrowserExtDist(filepath.Join(t.TempDir(), "missing.pem"), "https://paas.example.com"),
		"格式错误": newBrowserExtDist(bad, "https://paas.example.com"),
		"无地址":  newBrowserExtDist("", ""),
	} {
		if rec := extDistGet(t, h, http.MethodGet, "/browser/ext/update.xml"); rec.Code != http.StatusNotFound {
			t.Fatalf("%s: update.xml 应 404: %d", name, rec.Code)
		}
		rec := extDistGet(t, h, http.MethodGet, "/browser/ext/deploy.json")
		var info map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &info)
		reason, _ := info["reason"].(string)
		if info["available"] != false || reason == "" || strings.Contains(reason, os.TempDir()) || info["version"] != browserext.Version() {
			t.Fatalf("%s: deploy.json %v", name, info)
		}
	}
}
