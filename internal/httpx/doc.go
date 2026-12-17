// Package httpx 提供 HTTP 适配层共享工具：按 trusted_proxies 解析客户端 IP（规格第 15.1.2 节）
// 与按 IP 的令牌桶限流（规格第 16.1 节）。只依赖标准库与 golang.org/x/time/rate。
package httpx
