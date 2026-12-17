package store

import "strings"

// likeEscaper 转义 LIKE 模式中的 \ % _（默认转义符为反斜杠）。
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// EscapeLike 转义 LIKE/ILIKE 模式中的通配符与转义符（第 7.2 节查询与角色行级过滤、机器人会话检索共用）。
// 统一由本包提供，避免 data/query、expr/sqlgen、platform 各自维护一份转义实现（安全敏感：漏转义会改变匹配语义）。
func EscapeLike(s string) string { return likeEscaper.Replace(s) }
