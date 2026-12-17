// Package federation（第 3 层）：第三方 MCP 联邦与 OpenAPI 转能力（规格第 10.14 节）。
//
// 外部服务登记、工具定义同步与锁定、每用户外部授权、生成 Source = federated 的平台能力、
// 流程 call: mcp 的调用入口。所有出站请求经 internal/outbound。
package federation
