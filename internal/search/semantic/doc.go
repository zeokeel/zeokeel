// Package semantic 是语义检索（规格第 13.3 节，P2，M5）：pgvector 可选扩展可用时，按 search_doc 的行生成向量，
// 与全文检索用 RRF 合并排序，并经过与全文检索相同的字段与行权限过滤（第 13.2.3 节第 1–3 步）。
// 扩展未安装、向量表未建或未配置嵌入接口时功能关闭，<app>.search 退回全文检索。
package semantic
