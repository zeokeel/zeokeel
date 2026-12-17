package httpx

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWriteJSON(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteJSON(rec, 201, map[string]any{"ok": true}, JSONOptions{Charset: true, CacheControl: "no-store"})
	if rec.Code != 201 {
		t.Fatalf("status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q", cc)
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got["ok"] != true {
		t.Fatalf("body = %q err=%v", rec.Body.String(), err)
	}
}

func TestWriteJSONNoCharsetNoCache(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteJSON(rec, 200, "x", JSONOptions{})
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type = %q", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "" {
		t.Fatalf("Cache-Control 应为空，got %q", cc)
	}
	if !strings.Contains(rec.Body.String(), `"x"`) {
		t.Fatalf("body = %q", rec.Body.String())
	}
}

func TestWriteJSONCacheMaxAge(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteJSON(rec, 200, map[string]any{}, JSONOptions{CacheControl: "max-age=300"})
	if cc := rec.Header().Get("Cache-Control"); cc != "max-age=300" {
		t.Fatalf("Cache-Control = %q", cc)
	}
}
