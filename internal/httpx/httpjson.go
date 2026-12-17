package httpx

import (
	"encoding/json"
	"net/http"
)

// JSONOptions 控制 JSON 响应头（统一各 HTTP 适配层的写出方式，第 15.1/16.2 节）。
type JSONOptions struct {
	// Charset 为 true 时 Content-Type 为 application/json; charset=utf-8，否则 application/json。
	Charset bool
	// CacheControl 非空时设置 Cache-Control（如 "no-store" / "max-age=300"）；空表示不设置。
	CacheControl string
}

// WriteJSON 写出 JSON 响应：设置 Content-Type/Cache-Control → WriteHeader(status) → JSON 编码。
// 统一 httpapi 之外各适配层（auth / oauth / botweb / files / mcpserver / cmd）重复的写头与编码；
// httpapi 因需要自定义序列化失败处理、428 顶层展开与 Retry-After，保留自己的封装。
func WriteJSON(w http.ResponseWriter, status int, v any, opts JSONOptions) {
	if opts.Charset {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
	} else {
		w.Header().Set("Content-Type", "application/json")
	}
	if opts.CacheControl != "" {
		w.Header().Set("Cache-Control", opts.CacheControl)
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
