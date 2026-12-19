// Package httpx 提供 HTTP 适配层共享工具：按 trusted_proxies 解析客户端 IP（规格第 15.1.2 节）、
// 按 IP 的令牌桶限流（规格第 16.1 节）与按路由的请求体读超时、下载空闲写超时（ADR-474）。
// 只依赖标准库与 golang.org/x/time/rate。
package httpx
