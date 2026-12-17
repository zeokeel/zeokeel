// Package sqlfile 把嵌入的 .sql 文件按 "-- name: <名称>" 切分为命名语句。
//
// 统一规则：
//   - 节头接受 "-- name: x" 与 "-- name:x"（允许前导空白），名称两侧空白被去掉；
//   - 首个节头之前的内容忽略；段名为空的节（"-- name:"）被忽略，直到下一个节头；
//   - 重复节名以后一次出现为准；
//   - 段内文本默认原样保留（含整行 -- 注释、行内注释、末尾分号与 {{...}} 占位符），
//     需要规范化时用 ParseWith 指定 Options；
//   - 占位符（如 {{sys}}、{{cols}}）由调用方替换，本包不解释。
//
// 各调用方通过 Options 保持改造前发送给 PostgreSQL 的 SQL 文本不变：
//   - auth / oauth / workflow：Parse（保留注释与末尾分号）；
//   - platform：ParseWith(StripComments)（去整行注释，保留末尾分号）；
//   - authz / botchannel / federation：ParseWith(StripComments, TrimSemicolon)（去整行注释与末尾分号）。
package sqlfile

import (
	"fmt"
	"strings"
)

// Options 控制切分时的文本处理。
type Options struct {
	// StripComments 丢弃段内以 "--" 开头的整行注释（行内注释保留）。
	StripComments bool
	// TrimSemicolon 去掉每段末尾的一个 ";"。
	TrimSemicolon bool
}

// Set 是一组命名语句（名称 → SQL 文本）。
type Set map[string]string

// Parse 按默认规则切分 src：保留段内注释与末尾分号。
func Parse(src string) Set { return ParseWith(src, Options{}) }

// ParseWith 按 opts 切分 src。
func ParseWith(src string, opts Options) Set {
	out := Set{}
	var name string
	var b strings.Builder
	flush := func() {
		if name != "" {
			s := strings.TrimSpace(b.String())
			if opts.TrimSemicolon {
				s = strings.TrimSuffix(s, ";")
			}
			out[name] = s
		}
		b.Reset()
	}
	for line := range strings.SplitSeq(src, "\n") {
		t := strings.TrimSpace(line)
		if n, ok := strings.CutPrefix(t, "-- name:"); ok {
			flush()
			name = strings.TrimSpace(n)
			continue
		}
		if opts.StripComments && strings.HasPrefix(t, "--") {
			continue
		}
		if name != "" {
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}
	flush()
	return out
}

// Q 返回命名语句；名称不存在属于编程错误。
func (s Set) Q(name string) string {
	q, ok := s[name]
	if !ok {
		panic(fmt.Sprintf("未定义的查询 %s", name))
	}
	return q
}
