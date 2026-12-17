// Package ilink 是微信 ClawBot（腾讯 iLink Bot API）的协议客户端（规格第 21.12.5 节，ADR-303）：
// 扫码绑定、长轮询收消息、发送文本与媒体解密。只用标准库，全部请求经 internal/outbound。
// 本包不记录、不在错误中输出 bot_token 与 context_token。
package ilink
